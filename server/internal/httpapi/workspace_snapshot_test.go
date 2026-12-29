package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"yobo/server/internal/chat"
	"yobo/server/internal/connectors"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/engine"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
	"yobo/server/internal/workspace"
)

type workspaceCommands struct {
	store *state.Store
}

func (c *workspaceCommands) RuntimeInfos() []engine.RuntimeInfo { return nil }
func (c *workspaceCommands) CaptureStateView() (state.State, int64, map[string]string, map[string]chat.StreamPosition, []string, map[string][]chat.ProgressStep) {
	st, seq := c.store.ReadOnly()
	return st, seq, nil, nil, nil, nil
}

func (c *workspaceCommands) CaptureLiveView() (state.State, int64, map[string]string, map[string]chat.StreamPosition, []string, map[string][]chat.ProgressStep) {
	st, seq := c.store.LiveView()
	return st, seq, nil, nil, nil, nil
}

func TestWorkspaceHistoryClockAndGap(t *testing.T) {
	for _, n := range []int{100, 1000, 10000} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			const conv = "11aa22bb33cc44dd11aa22bb33cc44dd"
			initial := func() state.State {
				st := state.State{Conversations: []chat.Conversation{{ID: conv, BotID: "bot"}},
					Runs: []state.Run{{ID: "r", BotID: "bot", ConversationID: conv, Status: "running", AttemptEpoch: "epoch"}}}
				for i := 0; i < n; i++ {
					st.Messages = append(st.Messages, chat.Message{ID: fmt.Sprintf("%032d", i), ConversationID: conv, Role: "assistant", Text: strings.Repeat("x", 256), Created: state.Now(), Unread: true})
				}
				return st
			}
			store, err := state.Open(t.TempDir(), initial, func(*state.State) error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			api := snapshotHandler{execution: &workspaceCommands{store: store}}
			read := func(query, tag string) *httptest.ResponseRecorder {
				w := httptest.NewRecorder()
				r := httptest.NewRequest("GET", "/v1/state"+query, nil)
				r.Header.Set("If-None-Match", tag)
				api.serveSnapshot(w, r, "instance")
				return w
			}
			const path = "?view=workspace&conversation=" + conv
			page := func(query string) Snapshot {
				w := read(query, "")
				var s Snapshot
				if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil || w.Code != 200 || s.Page == nil || s.Page.Base == "" || s.Page.Conversation != conv {
					t.Fatalf("invalid page: %d %v", w.Code, err)
				}
				return s
			}
			s := page(path)
			if len(s.State.Messages) != 100 || s.State.Messages[0].ID != fmt.Sprintf("%032d", n-100) || len(s.Page.Unread) != 1 {
				t.Fatal("incorrect first page")
			}
			if n > 100 {
				older := page(path + "&from=" + s.Page.Before)
				if len(older.State.Messages) != 200 || older.State.Messages[100].ID != s.Page.Before {
					t.Fatal("history cursor lost the anchor")
				}
				target := page(path + "&target=" + fmt.Sprintf("%032d", 1))
				if len(target.State.Messages) != historyWindow || target.State.Messages[1].ID != fmt.Sprintf("%032d", 1) ||
					target.Page.Before != "" || target.Page.After != fmt.Sprintf("%032d", historyWindow-1) {
					t.Fatal("incorrect bounded target window")
				}
				newer := page(path + "&after=" + target.Page.After + "&base=" + target.Page.Base)
				if len(newer.State.Messages) != historyWindow || newer.Page.Before != fmt.Sprintf("%032d", pageSize) ||
					newer.State.Messages[historyWindow-pageSize-1].ID != target.Page.After {
					t.Fatal("incorrect forward overlap")
				}
				back := page(path + "&from=" + newer.Page.Before)
				if back.Page.After != target.Page.After || len(back.State.Messages) != historyWindow {
					t.Fatal("backward paging skipped messages")
				}
				if missing := page(path + "&target=deleted"); len(missing.State.Messages) != pageSize || missing.Page.After != "" {
					t.Fatal("missing target did not return the latest page")
				}
			}
			legacy := read("", "")
			tag := legacy.Header().Get("ETag")
			if w := read("", tag); w.Code != 304 || w.Body.Len() != 0 {
				t.Fatal("legacy validator ignored")
			}
			frameURL := path + "&base=" + s.Page.Base
			first := read(frameURL, "")
			start := time.Now()
			done, err := store.Tick("r", "epoch", 1000, time.Now(), 60000, func(*state.State) bool { return true })
			tick := time.Since(start)
			if err != nil || done {
				t.Fatalf("ordinary tick: %v %v", done, err)
			}
			start = time.Now()
			live := read(frameURL, first.Header().Get("ETag"))
			latency := time.Since(start)
			var frame LiveFrame
			if err := json.Unmarshal(live.Body.Bytes(), &frame); err != nil || live.Code != 200 || frame.Sequence != s.Sequence || frame.Base != s.Page.Base || frame.RunClocks["r"] != 1000 || live.Body.Len() > 512 {
				t.Fatalf("invalid delta: %v (%d bytes)", err, live.Body.Len())
			}
			if w := read(frameURL, live.Header().Get("ETag")); w.Code != 304 || w.Body.Len() != 0 {
				t.Fatal("unchanged frame was retransmitted")
			}
			full := read("", tag)
			var snapshot Snapshot
			if err := json.Unmarshal(full.Body.Bytes(), &snapshot); err != nil || full.Code != 200 || snapshot.Sequence != s.Sequence || len(snapshot.State.Messages) != n || snapshot.State.Runs[0].ActiveElapsedMS != 1000 {
				t.Fatal("legacy clock lost")
			}
			t.Logf("n=%d tick=%v live=%v bytes=%d legacy=%d", n, tick, latency, live.Body.Len(), full.Body.Len())
			for i := 0; i < 2; i++ {
				if err := store.MarkRead(conv, []string{fmt.Sprintf("%032d", n-1-i)}, nil); err != nil {
					t.Fatal(err)
				}
			}
			replacement := page(frameURL)
			if replacement.Sequence != s.Sequence+2 || replacement.Page.Base == s.Page.Base || replacement.State.Messages[99].Unread {
				t.Fatal("did not recover sequence gap")
			}
		})
	}
}

func TestWorkspaceKeepsVisibleDependenciesAndActions(t *testing.T) {
	st := state.State{Messages: []chat.Message{
		{ID: "source", ConversationID: "c", Role: "user"},
		{ID: "visible", ConversationID: "c", Role: "assistant", Quote: &chat.MessageQuote{MessageID: "source"}, Files: []string{"attached"}},
		{ID: "foreign", ConversationID: "other", Role: "assistant", Quote: &chat.MessageQuote{MessageID: "source"}, QuoteSourceRole: "user"},
	}}
	for i := 0; i < 1000; i++ {
		id := fmt.Sprint(i)
		st.WorkItems = append(st.WorkItems, work.WorkItem{ID: id, Status: "completed", Result: strings.Repeat("r", 1024)})
		st.Deliveries = append(st.Deliveries, work.Delivery{ID: id, WorkItemID: id, State: "posted", MessageID: "hidden" + id})
		st.Files = append(st.Files, state.StoredFile{File: workspace.File{ID: id, Kind: "artifact", ConversationID: "c"}})
		st.Approvals = append(st.Approvals, state.Approval{ID: id, RunID: id, Status: "approved"})
	}
	st.Files = append(st.Files, state.StoredFile{File: workspace.File{ID: "attached"}})
	st.Deliveries[0].MessageID = "visible"
	st.WorkItems[1].Status = "waiting_input"
	st.WorkItems[2].RecoveryReviewID = "review"
	st.Deliveries[3].State = "pending"
	st.Approvals[5].Status = "deferred"
	legacy := ProjectState(st)
	if legacy.Messages[1].QuoteSourceRole != "user" || legacy.Messages[2].QuoteSourceRole != "" || st.Messages[1].QuoteSourceRole != "" {
		t.Fatal("wrong quote author, scope or snapshot mutation")
	}
	page := legacy
	page.Messages = page.Messages[1:2]
	limitPageHistory(&page, map[string]bool{"4": true}, "", nil)
	if len(page.WorkItems) != 4 || len(page.Deliveries) != 2 || len(page.Files) != 1 || len(page.Approvals) != 2 || page.Files[0].ID != "attached" {
		t.Fatalf("unexpected page: %d works, %d deliveries, %d files, %d approvals", len(page.WorkItems), len(page.Deliveries), len(page.Files), len(page.Approvals))
	}
	if len(legacy.WorkItems) != 1000 || len(legacy.Deliveries) != 1000 || legacy.Deliveries[1].ID != "1" || legacy.Files[0].ID != "0" {
		t.Fatal("legacy snapshot modified")
	}
	limitPageHistory(&legacy, nil, "c", nil)
	if len(legacy.Files) != 1001 {
		t.Fatal("files panel lost historical artifacts")
	}
}

func TestWorkspacePreservesActionableCardsAndUnsentFiles(t *testing.T) {
	page := PublicState{
		WorkItems:         []work.WorkItem{{ID: "old", Status: "completed"}, {ID: "acting", Status: "failed"}},
		ConnectorIntents:  []connectors.ConnectorIntent{{ID: "old", WorkItemID: "old", Status: "succeeded"}, {ID: "review", WorkItemID: "acting", Status: "unknown"}},
		ConnectorReceipts: []connectors.ConnectorReceipt{{IntentID: "review"}, {IntentID: "old"}},
		Approvals:         []state.Approval{{IntentID: "old", Status: "approved"}, {IntentID: "review", Status: "approved"}},
		Files:             []workspace.File{{ID: "posted"}, {ID: "resend"}},
	}
	limitPageHistory(&page, nil, "", []dingtalk.Delivery{{State: "sent", FileID: "posted"}, {State: "failed", FileID: "resend"}})
	if len(page.WorkItems) != 1 || len(page.ConnectorIntents) != 1 || len(page.ConnectorReceipts) != 1 || len(page.Approvals) != 1 ||
		page.WorkItems[0].ID != "acting" || page.ConnectorReceipts[0].IntentID != "review" || len(page.Files) != 1 || page.Files[0].ID != "resend" {
		t.Fatal("lost an independent action or included unrelated completed history")
	}
}
