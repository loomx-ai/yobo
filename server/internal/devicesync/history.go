package devicesync

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"yobo/server/internal/state"
)

func (h *Host) createHistory(w http.ResponseWriter, r *http.Request, p principal, raw []byte) {
	var input struct {
		ExpectedDataEpoch            string  `json:"expectedDataEpoch"`
		ExpectedAuthorizationVersion *uint64 `json:"expectedAuthorizationVersion"`
		Files                        bool    `json:"files"`
	}
	if decode(raw, &input) != nil {
		writeError(w, 400, "invalid_request")
		return
	}
	if input.Files {
		if !h.beginFileTransfer(w) {
			return
		}
		defer h.endFileTransfer()
	}
	var history state.SyncHistory
	err := h.store.ReadSync(func(s state.SyncReader) error {
		d, ok := p.current(s.State)
		permission := state.SyncView
		if input.Files {
			permission = state.SyncFiles
		}
		if _, err := conversationAccess(s.State, d, r.PathValue("id"), permission); !ok || err != nil {
			return state.ErrSyncForbidden
		}
		if input.ExpectedAuthorizationVersion != nil && *input.ExpectedAuthorizationVersion != p.Version {
			return state.ErrSyncForbidden
		}
		if input.ExpectedDataEpoch != s.State.Sync.DataEpoch {
			return state.ErrSyncEpoch
		}
		var err error
		history, err = s.CreateHistory(d.ID, r.PathValue("id"), input.Files)
		return err
	})
	if err != nil {
		historyError(w, err)
		return
	}
	writeJSON(w, 201, history)
}

func (h *Host) readHistory(w http.ResponseWriter, r *http.Request, p principal, raw []byte) {
	var input struct {
		Epoch   string `json:"expectedDataEpoch"`
		Release bool   `json:"release,omitempty"`
	}
	if r.Method == "POST" && (decode(raw, &input) != nil || input.Epoch == "") {
		writeError(w, 400, "invalid_request")
		return
	}
	var hints map[string]int64
	if r.Method == "GET" && r.URL.Query().Has("known") {
		var err error
		hints, err = historyHints(r.URL.Query().Get("known"))
		if err != nil || r.URL.Query().Has("after") {
			writeError(w, 400, "invalid_request")
			return
		}
	}
	var out map[string]any
	err := h.store.ReadSync(func(s state.SyncReader) error {
		d, ok := p.current(s.State)
		id := r.PathValue("id")
		c, err := conversationAccess(s.State, d, id, state.SyncView)
		if !ok || err != nil {
			return state.ErrSyncForbidden
		}
		if r.Method == "POST" && input.Epoch != s.State.Sync.DataEpoch {
			return state.ErrSyncEpoch
		}
		history, err := s.History(r.PathValue("snapshot"), d.ID, id)
		if err != nil {
			return err
		}
		if history.View {
			return state.ErrSyncSnapshotExpired
		}
		if history.Files && !d.Has(c.BotID, state.SyncFiles) {
			return state.ErrSyncForbidden
		}
		if r.Method == "POST" {
			if input.Release {
				out = map[string]any{"released": true}
				return s.ReleaseHistory(history)
			}
			history, err = s.FinishHistory(history)
			out = map[string]any{"history": history, "cursor": cursor(s, id, p.Version)}
			if err == nil {
				c := cursor(s, id, p.Version)
				c.Sequence = history.Through
				out["cursor"] = c
			}
			return err
		}
		if raw := r.URL.Query().Get("after"); raw != "" {
			after, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				return err
			}
			rows, err := s.HistoryChanges(history, after, r.URL.Query().Get("key"))
			if err != nil {
				return err
			}
			if r.URL.Query().Get("text_refs") == "1" {
				if err := projectMessageText(rows, history.ID, true); err != nil {
					return err
				}
			}
			rows, more := page(rows)
			messageCommandIDs(s.State, d.ID)(rows)
			out = map[string]any{"items": rows, "more": more != ""}
			return s.RenewHistory(history)
		}
		position := r.URL.Query().Get("before")
		if strings.HasPrefix(position, "first:") {
			if position != state.HistoryFirstPageToken(history.ID) {
				return state.ErrSyncSnapshotExpired
			}
			position = ""
		}
		rows, err := s.HistoryPage(history.ID, position, 51)
		if err != nil {
			return err
		}
		if r.URL.Query().Get("text_refs") == "1" {
			if err := projectMessageText(rows, history.ID, false); err != nil {
				return err
			}
		}
		rows, before := page(rows)
		messageCommandIDs(s.State, d.ID)(rows)
		out = map[string]any{"items": historyItems(rows, hints), "before": before}
		return s.RenewHistory(history)
	})
	if err != nil {
		historyError(w, err)
		return
	}
	writeJSON(w, 200, out)
}

func historyError(w http.ResponseWriter, err error) {
	var quota state.SyncSnapshotQuotaError
	switch {
	case errors.Is(err, state.ErrSyncSnapshotExpired):
		writeError(w, 410, err.Error())
	case errors.As(err, &quota):
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": quota.Error(), "snapshotQuota": quota})
	default:
		commandError(w, err)
	}
}

// The request URI, including known, is covered by the device proof.
func historyHints(raw string) (map[string]int64, error) {
	var entries []struct {
		Kind     string `json:"kind"`
		ID       string `json:"id"`
		Revision int64  `json:"revision"`
	}
	invalid := errors.New("invalid_request")
	if len(raw) > 6144 || decode([]byte(raw), &entries) != nil || len(entries) > 50 {
		return nil, invalid
	}
	hints := make(map[string]int64, len(entries))
	for _, entry := range entries {
		if (entry.Kind != "message" && entry.Kind != "file") || entry.ID == "" || len(entry.ID) > 128 ||
			strings.Contains(entry.ID, "/") || entry.Revision <= 0 {
			return nil, invalid
		}
		key := entry.Kind + "/" + entry.ID
		if _, exists := hints[key]; exists {
			return nil, invalid
		}
		hints[key] = entry.Revision
	}
	return hints, nil
}

func historyItems(rows []state.SyncObject, hints map[string]int64) any {
	if len(hints) == 0 {
		return rows
	}
	type item struct {
		state.SyncObject
		Unchanged bool `json:"unchanged,omitempty"`
	}
	out := make([]item, len(rows))
	for i, row := range rows {
		unchanged := len(row.Value) > 0 && hints[row.Kind+"/"+row.ID] == row.Revision
		if unchanged {
			row.Value = nil
			row.TextReference = nil
		}
		out[i] = item{SyncObject: row, Unchanged: unchanged}
	}
	return out
}
