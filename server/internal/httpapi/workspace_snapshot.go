package httpapi

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"yobo/server/internal/chat"
	"yobo/server/internal/state"
)

// A base binds the page and the authorization/runtime context, not just a
// sequence number. A missing or stale base always yields a replacement page.
type WorkspacePage struct {
	Instance     string   `json:"instance"`
	Base         string   `json:"base"`
	Conversation string   `json:"conversation"`
	Before       string   `json:"before,omitempty"`
	After        string   `json:"after,omitempty"`
	Unread       []string `json:"unread,omitempty"`
}

type LiveFrame struct {
	Base               string                         `json:"base"`
	Sequence           int64                          `json:"sequence"`
	Streams            map[string]string              `json:"streams"`
	StreamPositions    map[string]chat.StreamPosition `json:"streamPositions,omitempty"`
	ViewingImageRunIDs []string                       `json:"viewingImageRunIds,omitempty"`
	RunProgress        map[string][]chat.ProgressStep `json:"runProgress,omitempty"`
	RunClocks          map[string]int64               `json:"runClocks"`
	WorkClocks         map[string]int64               `json:"workClocks"`
}

const pageSize = 100
const historyWindow = 3 * pageSize

// Use distances from the tail, counting only messages in the requested scope.
// Keep overlap in both directions without re-sending the entire conversation.
func historyBounds(total, anchor int, newer bool) (int, int) {
	if anchor < 0 {
		return 0, min(total, pageSize)
	}
	if newer {
		skip := max(0, anchor-pageSize)
		return skip, min(total, skip+historyWindow)
	}
	end := min(total, anchor+1+pageSize)
	return max(0, end-historyWindow), end
}

func (a snapshotHandler) serveWorkspace(w http.ResponseWriter, r *http.Request, st state.State, snap Snapshot, instance string, now time.Time, key []byte) {
	q := r.URL.Query()
	scope, cursor, artifacts := q.Get("conversation"), q.Get("target"), q.Get("artifacts")
	if cursor == "" {
		cursor = q.Get("from")
	}
	newer := cursor == "" && q.Get("after") != ""
	if newer {
		cursor = q.Get("after")
	}
	args, _ := json.Marshal([]any{scope, cursor, newer, artifacts})
	base := fmt.Sprintf("%x", sha256.Sum256(append(key, args...)))
	w.Header().Set("Cache-Control", "no-store")
	if q.Get("base") != "" && base != q.Get("base") {
		// The lightweight read cannot be used as a full page. Recapture the
		// latest committed state and live replies under the normal read barrier.
		full := r.Clone(r.Context())
		q.Del("base")
		full.URL.RawQuery = q.Encode()
		a.serveSnapshot(w, full, instance)
		return
	}
	if base == q.Get("base") {
		frame := LiveFrame{Base: base, Sequence: snap.Sequence, Streams: snap.Streams, StreamPositions: snap.StreamPositions, ViewingImageRunIDs: snap.ViewingImageRunIDs, RunProgress: snap.RunProgress, RunClocks: map[string]int64{}, WorkClocks: map[string]int64{}}
		for i := range st.Runs {
			run := &st.Runs[i]
			if state.IsTerminal(run.Status) {
				continue
			}
			frame.RunClocks[run.ID] = run.ActiveElapsedMS
			if item := st.WorkItem(run.WorkItemID); item != nil {
				frame.WorkClocks[item.ID] = item.ActiveElapsedMS
			}
		}
		// The client already holds the projected page and resolves the insertion
		// point there. No history lookup is necessary on this path.
		data, _ := json.Marshal(frame)
		tag := fmt.Sprintf("\"%x\"", sha256.Sum256(data))
		w.Header().Set("ETag", tag)
		if r.Header.Get("If-None-Match") == tag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		jsonResponse(w, http.StatusOK, frame)
		return
	}
	page := &WorkspacePage{Instance: instance, Base: base, Conversation: scope}
	snap.Page = page
	snap.ConversationViews = st.ConversationViews()
	// Resolve receipt visibility before slicing. Preserve sidebar previews in
	// source order and project details only for messages that will be sent.
	messages := st.ChatMessages()
	keep := map[int]bool{}
	unread, preview := map[string]bool{}, map[string]bool{}
	selected := 0
	anchor := -1
	for i := len(messages) - 1; i >= 0; i-- {
		m := &messages[i]
		if m.Unread && !unread[m.ConversationID] {
			unread[m.ConversationID] = true
			page.Unread = append(page.Unread, m.ConversationID)
			if m.ConversationID != scope {
				keep[i] = true
			}
		}
		if m.ConversationID != scope {
			if !preview[m.ConversationID] && (m.ExchangeKind == "" || m.ExchangeKind == "reply") {
				preview[m.ConversationID] = true
				keep[i] = true
			}
			continue
		}
		if cursor != "" && m.ID == cursor {
			anchor = selected
		}
		selected++
	}
	skip, end := historyBounds(selected, anchor, newer)
	left := selected
	for i := range messages {
		m := &messages[i]
		if m.ConversationID != scope {
			continue
		}
		if left <= end && left > skip {
			keep[i] = true
			if left == end && end < selected {
				page.Before = m.ID
			}
			if left == skip+1 && skip > 0 {
				page.After = m.ID
			}
		}
		left--
	}
	visible := make([]chat.Message, 0, len(keep))
	runs := map[string]bool{}
	for i, m := range messages {
		if keep[i] {
			visible = append(visible, m)
			runs[m.RunID] = true
		}
	}
	for _, p := range st.Approvals {
		if p.Status == "pending" || p.Status == "deferred" {
			runs[p.RunID] = true
		}
	}
	for _, item := range st.WorkItems {
		if !state.IsTerminal(item.Status) {
			runs[item.ActiveRunID] = true
		}
	}
	delete(runs, "")
	snap.State = projectPage(st, now, messages, visible, runs)
	limitPageHistory(&snap.State, runs, artifacts, st.DingTalkOutbox)
	insertPositions(&snap)
	jsonResponse(w, http.StatusOK, snap)
}
