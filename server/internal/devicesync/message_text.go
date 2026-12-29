package devicesync

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"unicode/utf8"

	"yobo/server/internal/state"
)

func projectMessageText(rows []state.SyncObject, snapshot string, replay bool) error {
	const previewBytes = 2 << 10
	for i := range rows {
		row := &rows[i]
		if row.Kind != "message" || len(row.Value) <= 32<<10 {
			continue
		}
		var value map[string]json.RawMessage
		var text string
		if err := json.Unmarshal(row.Value, &value); err != nil {
			return err
		}
		if len(value["text"]) == 0 {
			continue
		}
		if err := json.Unmarshal(value["text"], &text); err != nil {
			return err
		}
		if len(text) <= previewBytes {
			continue
		}
		end := previewBytes
		for !utf8.RuneStart(text[end]) {
			end--
		}
		digest := sha256.Sum256([]byte(text))
		row.TextReference = &state.SyncMessageTextReference{
			Bytes: len(text), Checksum: hex.EncodeToString(digest[:]), Snapshot: snapshot, Replay: replay,
		}
		value["text"], _ = json.Marshal(text[:end])
		var err error
		row.Value, err = json.Marshal(value)
		if err != nil {
			return err
		}
	}
	return nil
}

func (h *Host) messageText(w http.ResponseWriter, request *http.Request, p principal, _ []byte) {
	query := request.URL.Query()
	id, message := request.PathValue("id"), request.PathValue("message")
	revision, revErr := strconv.ParseInt(query.Get("revision"), 10, 64)
	offset, offsetErr := strconv.Atoi(query.Get("offset"))
	authorization, authErr := strconv.ParseUint(query.Get("authorizationVersion"), 10, 64)
	epoch, snapshot := query.Get("dataEpoch"), query.Get("snapshot")
	replay := query.Get("replay")
	if revErr != nil || revision <= 0 || offsetErr != nil || offset < 0 || authErr != nil || epoch == "" ||
		message == "" || len(message) > 128 || !safeToken(message) || len(snapshot) > 128 || snapshot != "" && !safeToken(snapshot) ||
		replay != "" && (replay != "1" || snapshot == "") {
		writeError(w, 400, "invalid_request")
		return
	}
	var chunk state.SyncMessageTextChunk
	err := h.store.ReadSync(func(r state.SyncReader) error {
		d, ok := p.current(r.State)
		c, err := conversationAccess(r.State, d, id, state.SyncView)
		if !ok || err != nil || authorization != p.Version {
			return state.ErrSyncForbidden
		}
		if epoch != r.State.Sync.DataEpoch {
			return state.ErrSyncEpoch
		}
		var history state.SyncHistory
		if snapshot != "" {
			history, err = r.History(snapshot, d.ID, id)
			if err != nil {
				return err
			}
			if history.Files && !d.Has(c.BotID, state.SyncFiles) {
				return state.ErrSyncForbidden
			}
		}
		chunk, err = r.MessageText(id, message, revision, offset, history, replay == "1")
		if err != nil || history.ID == "" {
			return err
		}
		return r.RenewHistory(history)
	})
	switch {
	case errors.Is(err, state.ErrSyncMessageTextChanged):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, state.ErrSyncMessageTextOffset):
		writeError(w, http.StatusBadRequest, err.Error())
	case err != nil:
		historyError(w, err)
	default:
		writeJSON(w, http.StatusOK, chunk)
	}
}
