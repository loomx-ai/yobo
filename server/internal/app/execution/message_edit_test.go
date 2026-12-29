package execution

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func editFixture(t *testing.T) (*Service, string) {
	t.Helper()
	a := onboardingApp(t)
	st, _ := a.store.Snapshot()
	c := st.Conversations[0]
	err := a.store.Update("fixture", c.ID, "", func(st *State) error {
		st.Runs = []Run{{ID: "old-run", ConversationID: c.ID, BotID: c.BotID, Status: "completed"}}
		st.Messages = []Message{
			{ID: "earlier", ConversationID: c.ID, Role: "user", Text: "Keep this context"},
			{ID: "old", ConversationID: c.ID, Role: "user", Text: "Obsolete request", RunID: "old-run", Files: []string{"file"}},
			{ID: "other", ConversationID: "other-chat", Role: "assistant", Text: "Other chat"},
			{ID: "reply", ConversationID: c.ID, Role: "assistant", Text: "Obsolete reply", RunID: "old-run"},
		}
		st.Files = append(st.Files, StoredFile{File: File{ID: "file", ConversationID: c.ID, Name: "note.txt"}})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return a, "/v1/conversations/" + c.ID + "/messages"
}

func TestEditLastMessageRewindsAtomicallyAndRebuildsContext(t *testing.T) {
	a, path := editFixture(t)
	body := `{"requestId":"edit","editMessageId":"old","text":"Corrected request","files":["file"]}`
	first := onboardingPost(a, path, body)
	if first.Code != 200 {
		t.Fatal(first.Code, first.Body)
	}
	replay := onboardingPost(a, path, body)
	if replay.Code != 200 || replay.Body.String() != first.Body.String() {
		t.Fatal("edit replay changed", replay.Body)
	}
	var edited Run
	if err := json.Unmarshal(first.Body.Bytes(), &edited); err != nil {
		t.Fatal(err)
	}
	st, _ := a.store.Snapshot()
	if len(st.Messages) != 3 || st.Messages[0].ID != "earlier" || st.Messages[1].ID != "other" || st.Messages[2].Text != "Corrected request" {
		t.Fatal("incorrect history", st.Messages)
	}
	if len(st.Runs) != 2 || st.Runs[0].ID != "old-run" || !slices.Equal(edited.Files, []string{"file"}) || !slices.Equal(st.Messages[2].Files, []string{"file"}) {
		t.Fatal("execution evidence or attachment lost", st.Runs, st.Messages)
	}
	a.execute = func(_ context.Context, in engineInput) (string, error) {
		if in.Prompt != "Corrected request" {
			t.Errorf("edited Codex text = %q, want the corrected Yobo message verbatim", in.Prompt)
		}
		if !strings.Contains(in.Context, "Keep this context") || !strings.Contains(in.Context, `"file"`) || strings.Contains(in.Context, "Obsolete") || strings.Contains(in.Context, "Other chat") {
			t.Errorf("wrong execution context for edited message: %q", in.Context)
		}
		return "New reply", nil
	}
	a.process(context.Background(), edited)
	st, _ = a.store.Snapshot()
	if st.Messages[len(st.Messages)-1].Text != "New reply" {
		t.Fatal("new reply missing", st.Messages)
	}
	// Verify durable state independently of the in-memory snapshot.
	var raw []byte
	if err := testSQLite(t, a.dataDir).QueryRow(`SELECT json_set(body,'$.messages',json((SELECT json_group_array(json(body)) FROM (SELECT body FROM history_rows WHERE kind='message' ORDER BY ordinal)))) FROM state WHERE id=1`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var saved State
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(saved.Messages, st.Messages) {
		t.Fatal("edited history was not persisted")
	}
}

func TestEditRejectsStaleBusyAndInvalidRequestsWithoutLosingHistory(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		setup      func(*Service, *State)
	}{
		{name: "earlier", body: `{"editMessageId":"earlier","text":"changed"}`},
		{name: "assistant", body: `{"editMessageId":"reply","text":"changed"}`},
		{name: "missing", body: `{"editMessageId":"missing","text":"changed"}`},
		{name: "empty", body: `{"editMessageId":"old","text":"  "}`},
		{name: "attachment", body: `{"editMessageId":"old","text":"changed","files":["missing"]}`},
		{name: "mentions", body: `{"editMessageId":"old","text":"changed","targetBotIds":["missing"]}`},
		{name: "question", body: `{"editMessageId":"old","text":"changed","questionId":"reply"}`},
		{name: "running", setup: func(_ *Service, st *State) { st.Runs[0].Status = "running" }},
		{name: "queued", setup: func(_ *Service, st *State) { st.Runs[0].Status = "queued" }},
		{name: "stopping", setup: func(_ *Service, st *State) { st.Runs[0].Status = "cancelling" }},
		{name: "executor returning", setup: func(a *Service, _ *State) { a.active = map[string]context.CancelFunc{"old-run": func() {}} }},
		{name: "delegated", setup: func(_ *Service, st *State) {
			st.Runs = append(st.Runs, Run{ID: "child", ParentID: "old-run", ConversationID: "other-chat", Status: "running"})
		}},
		{name: "incoming exchange", setup: func(_ *Service, st *State) {
			st.Runs = append(st.Runs, Run{ID: "incoming", ConversationID: "other-chat", Status: "running"})
			st.Messages = append(st.Messages, Message{ID: "incoming-request", ConversationID: st.Conversations[0].ID, RunID: "incoming", Role: "bot", ExchangeKind: "request"})
		}},
		{name: "awaiting input", setup: func(_ *Service, st *State) {
			st.WorkItems = append(st.WorkItems, WorkItem{ConversationID: st.Conversations[0].ID, Status: "waiting_input"})
		}},
		{name: "delivery", setup: func(_ *Service, st *State) {
			st.Deliveries = append(st.Deliveries, Delivery{Destination: st.Conversations[0].ID, State: "pending"})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, path := editFixture(t)
			if tc.setup != nil {
				if err := a.store.Update("fixture", "", "", func(st *State) error { tc.setup(a, st); return nil }); err != nil {
					t.Fatal(err)
				}
			}
			before, _ := a.store.Snapshot()
			view := a.snapshot().ConversationViews[before.Conversations[0].ID]
			if view.EditMessageID != "old" || view.EditBlocked != (tc.setup != nil && tc.name != "executor returning") {
				t.Fatalf("incorrect edit controls: %+v", view)
			}
			body := tc.body
			if body == "" {
				body = `{"editMessageId":"old","text":"changed"}`
			}
			body = `{"requestId":"edit",` + body[1:]
			response := onboardingPost(a, path, body)
			if response.Code != 400 {
				t.Fatal(response.Code, response.Body)
			}
			after, _ := a.store.Snapshot()
			if !reflect.DeepEqual(before, after) {
				t.Fatal("rejected edit changed state")
			}
		})
	}
}

func TestEditPreservesMentionIdentitiesAndAppSelection(t *testing.T) {
	a, path := editFixture(t)
	if err := a.store.Update("fixture", "", "", func(st *State) error {
		st.Bots = append(st.Bots, Bot{ID: "peer", Name: "Helper", Engine: "codex"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	w := onboardingPost(a, path, `{"requestId":"edit","editMessageId":"old","text":"@Helper corrected","mentions":[{"botId":"peer","start":0,"end":7}],"targetBotIds":["peer"],"appRefs":[{"appId":"gmail"}],"files":["file"]}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	st, _ := a.store.Snapshot()
	m := st.Messages[len(st.Messages)-1]
	if len(m.Mentions) != 1 || m.Mentions[0].BotID != "peer" || len(m.AppRefs) != 1 || m.AppRefs[0].AppID != "gmail" {
		t.Fatal("edited metadata lost", m)
	}
}

func TestEditPreservesUnrelatedDeliveriesAndNotices(t *testing.T) {
	a, path := editFixture(t)
	if err := a.store.Update("fixture", "", "", func(st *State) error {
		c := st.Conversations[0].ID
		st.Runs = append(st.Runs,
			Run{ID: "old-child", ParentID: "old-run", ConversationID: c, Status: "completed"},
			Run{ID: "daily", Source: "routine", ConversationID: c, Status: "completed"},
			Run{ID: "event", Source: eventWorkSource, ConversationID: c, Status: "completed"})
		st.Messages = append(st.Messages,
			Message{ID: "daily-result", ConversationID: c, RunID: "daily", Role: "assistant", Text: "Daily report"},
			Message{ID: "child-result", ConversationID: c, RunID: "old-child", Role: "assistant", Text: "Old work"},
			Message{ID: "notice", ConversationID: c, Role: "assistant", Source: "routine_notice", Text: "Skipped"},
			Message{ID: "event-result", ConversationID: c, RunID: "event", Role: "assistant", Source: eventWorkSource, Text: "Event report"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	body := `{"requestId":"edit","editMessageId":"old","text":"Corrected request"}`
	for range 2 {
		if w := onboardingPost(a, path, body); w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
	}
	st, _ := a.store.Snapshot()
	var kept []string
	for _, m := range st.Messages {
		kept = append(kept, m.Text)
	}
	if !slices.Equal(kept, []string{"Keep this context", "Other chat", "Daily report", "Skipped", "Event report", "Corrected request"}) {
		t.Fatalf("edit changed an unrelated result or kept a superseded reply: %q", kept)
	}
}

func TestEditRemovesItsOwnExchangesAndKeepsIndependentExchangesPaired(t *testing.T) {
	a, path := editFixture(t)
	err := a.store.Update("fixture", "", "", func(st *State) error {
		c := st.Conversations[0].ID
		st.Runs = append(st.Runs, Run{ID: "child", ParentID: "old-run", ConversationID: c, Status: "completed"}, Run{ID: "independent", ConversationID: "other-chat", Status: "completed", Result: "Independent reply"})
		st.Messages = append([]Message{{ID: "independent-request", ConversationID: c, RunID: "independent", Role: "bot", ExchangeKind: "request"}}, st.Messages...)
		st.Messages = append(st.Messages,
			Message{ID: "child-request", ConversationID: c, RunID: "child", Role: "bot", ExchangeKind: "request"},
			Message{ID: "child-reply", ConversationID: c, RunID: "child", Role: "bot", ExchangeKind: "reply"},
			Message{ID: "independent-reply", ConversationID: c, RunID: "independent", Role: "bot", ExchangeKind: "reply", Text: "Independent reply"},
		)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	w := onboardingPost(a, path, `{"requestId":"edit","editMessageId":"old","text":"Corrected request"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if err := a.store.Update("sync", "", "", func(st *State) error { syncExchangeReplies(st); return nil }); err != nil {
		t.Fatal(err)
	}
	st, _ := a.store.Snapshot()
	var exchanges []string
	for _, m := range st.Messages {
		if m.ExchangeKind != "" {
			exchanges = append(exchanges, m.ID)
		}
	}
	if !slices.Equal(exchanges, []string{"independent-request", "independent-reply"}) {
		t.Fatal("exchange history was broken or resurrected", exchanges)
	}
}
