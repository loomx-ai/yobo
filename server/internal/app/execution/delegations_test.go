package execution

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"yobo/server/internal/chat"
)

func delegationApp(t *testing.T) (*Service, string) {
	a, _, log := fakeCodexApp(t)
	a.store = onboardingApp(t).store
	a.active = map[string]context.CancelFunc{}
	return a, log
}

func TestMultiBotDelegationAndExchange(t *testing.T) {
	a, log := delegationApp(t)
	st, _ := a.store.Snapshot()
	c := st.Conversations[0]
	a.store.Update("fixture", "", "", func(st *State) error {
		st.Bots = append(st.Bots, Bot{ID: "one", Name: "test", Engine: "codex", Instructions: "FIRST_BOT"}, Bot{ID: "bad", Name: "unavailable", Engine: "qoder"}, Bot{ID: "two", Name: "test", Engine: "codex", Instructions: "SECOND_BOT"})
		for _, id := range []string{"one", "two"} {
			target := st.EnsureBotConversation(id)
			st.Messages = append(st.Messages, Message{ID: ID(), ConversationID: target.ID, Role: "user", Text: "PRIVATE_HISTORY", Created: now()})
		}
		st.Messages = append(st.Messages, Message{ID: ID(), ConversationID: c.ID, Role: "user", Text: "OLD_PRIVATE_INPUT", Files: []string{"old-file"}, Created: now()})
		return nil
	})
	body := `{"requestId":"multi","text":"@test @unavailable @test please introduce yourselves","targetBotIds":["one","bad","two","one"]}`
	w := onboardingPost(a, "/v1/conversations/"+c.ID+"/messages", body)
	var r Run
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &r) != nil {
		t.Fatal(w.Body)
	}
	if len(r.TargetBotIDs) != 3 || len(r.Files) != 0 {
		t.Fatal("dedup or explicit attachments", r)
	}
	a.process(codexTestContext(t), r)
	st, _ = a.store.Snapshot()
	if parent := st.Run(r.ID); parent.Status != "completed" || parent.Phase != "dispatched" ||
		parent.StartState != "ended" || parent.FinishedAt == "" {
		t.Fatal("Router did not finish dispatch", parent)
	}
	for _, child := range st.Runs {
		if child.ParentID == r.ID && !terminal(child.Status) {
			a.work(codexTestContext(t), child)
		}
	}
	a.flushDeliveries()
	st, _ = a.store.Snapshot()
	children := []Run{}
	for _, child := range st.Runs {
		if child.ParentID == r.ID {
			children = append(children, child)
		}
	}
	if len(children) != 3 || children[0].Status != "completed" || children[1].Status != "failed" || children[2].Status != "completed" {
		t.Fatal("must continue after failed recipient", children)
	}
	for _, child := range children {
		counts := map[string]int{}
		for _, m := range st.Messages {
			if m.RunID != child.ID {
				continue
			}
			counts[m.ExchangeKind]++
			if m.FromBotID == "" || m.ToBotID == "" {
				t.Fatal("missing identity", m)
			}
			if strings.Contains(m.Text, "PRIVATE") {
				t.Fatal("private history leaked", m)
			}
		}
		if counts["request"] != 2 || counts["reply"] != 2 {
			t.Fatal("missing mirrored exchange", counts)
		}
		a.status(child.ID, "completed", "done", "LATE_RESULT", nil)
	}
	after, _ := a.store.Snapshot()
	if len(after.Messages) != len(st.Messages) {
		t.Fatal("terminal update duplicated replies")
	}
	replay := onboardingPost(a, "/v1/conversations/"+c.ID+"/messages", body)
	if replay.Code != 200 {
		t.Fatal(replay.Body)
	}
	after, _ = a.store.Snapshot()
	if len(after.Runs) != len(st.Runs) {
		t.Fatal("replay dispatched work again")
	}
	b, _ := os.ReadFile(log)
	if strings.Contains(string(b), "PRIVATE_HISTORY") || strings.Contains(string(b), "OLD_PRIVATE_INPUT") {
		t.Fatal("private context passed to engine")
	}
	if !strings.Contains(string(b), "FIRST_BOT") || !strings.Contains(string(b), "SECOND_BOT") {
		t.Fatal("target instructions lost")
	}
}

func TestDelegationCancellationMirrorsBothSides(t *testing.T) {
	a, _ := delegationApp(t)
	st, _ := a.store.Snapshot()
	c := st.Conversations[0]
	parent := Run{ID: ID(), BotID: c.BotID, ConversationID: c.ID, Status: "running", Engine: "codex", Created: now()}
	child := Run{ID: ID(), ParentID: parent.ID, BotID: "target", ConversationID: c.ID, Status: "queued", Goal: "hello", Created: now()}
	a.store.Update("fixture", "", "", func(st *State) error {
		st.Bots = append(st.Bots, Bot{ID: "target", Name: "Target", Engine: "codex"})
		st.Runs = append(st.Runs, parent, child)
		recordExchangeRequest(st, parent, child)
		return nil
	})
	if err := a.Cancel(child.ID); err != nil {
		t.Fatal(err)
	}
	st, _ = a.store.Snapshot()
	if st.Run(parent.ID).Status != "cancelled" || st.Run(child.ID).Status != "cancelled" {
		t.Fatal("parent-child cancellation failed")
	}
	if len(st.Messages) != 4 {
		t.Fatal("both sides must see cancellation", st.Messages)
	}
	a.status(child.ID, "completed", "done", "late success", nil)
	st, _ = a.store.Snapshot()
	if len(st.Messages) != 4 || strings.Contains(st.Messages[3].Text, "late") {
		t.Fatal("late result revived cancelled exchange")
	}
}

func TestDelegationDeliversFinalReplyInsteadOfWorkSummary(t *testing.T) {
	a, _ := delegationApp(t)
	state, _ := a.store.Snapshot()
	c := state.Conversations[0]
	parent := Run{ID: ID(), ConversationID: c.ID, BotID: c.BotID}
	child := Run{ID: ID(), ParentID: parent.ID, ConversationID: c.ID, BotID: "test", Status: "running", Goal: "@test say hi"}
	const summary, reply = "Greeted the user.", "Hi！👋"
	if err := a.store.Update("fixture", "", "", func(st *State) error {
		st.Bots = append(st.Bots, Bot{ID: "test", Name: "test"})
		attachWork(st, &child, "message", parent.ID)
		child.Report = &WorkReport{Outcome: "result", Summary: summary}
		st.Runs = append(st.Runs, parent, child)
		recordExchangeRequest(st, parent, child)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.status(child.ID, "completed", "done", reply, nil); err != nil {
		t.Fatal(err)
	}
	a.flushDeliveries()
	state, _ = a.store.Snapshot()
	if got := state.WorkItem(child.WorkItemID).Result; got != reply {
		t.Fatalf("work result = %q", got)
	}
	replies := map[string]int{}
	for _, m := range state.Messages {
		if m.RunID == child.ID && m.ExchangeKind == "reply" {
			if m.Text != reply || m.FromBotID != "test" {
				t.Fatalf("reply from %q = %q, want %q", m.FromBotID, m.Text, reply)
			}
			replies[m.ConversationID]++
		}
	}
	if len(replies) != 2 || replies[c.ID] != 1 || replies[state.EnsureBotConversation("test").ID] != 1 {
		t.Fatalf("replies by conversation = %v", replies)
	}
}

func TestExplicitEmptyMentionsNeverDispatchPastedNames(t *testing.T) {
	got, err := chat.ResolveMentions("@test", []string{}, "self", []Bot{{ID: "other", Name: "test"}})
	if err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
}

func TestExchangeRestartMarksInterruptedWithoutDuplicateReply(t *testing.T) {
	dir, work := t.TempDir(), t.TempDir()
	st, err := OpenStore(dir, work)
	if err != nil {
		t.Fatal(err)
	}
	state, _ := st.Snapshot()
	c := state.Conversations[0]
	parent := Run{ID: ID(), BotID: c.BotID, ConversationID: c.ID, Status: "waiting_dependency", Created: now()}
	child := Run{ID: ID(), ParentID: parent.ID, BotID: "target", ConversationID: c.ID, Status: "running", Goal: "request", Created: now()}
	if err := st.Update("fixture", "", "", func(s *State) error {
		s.Bots = append(s.Bots, Bot{ID: "target", Name: "Target"})
		s.Runs = append(s.Runs, parent, child)
		recordExchangeRequest(s, parent, child)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	st.Close()
	for i := 0; i < 2; i++ {
		st, err = OpenStore(dir, work)
		if err != nil {
			t.Fatal(err)
		}
		state, _ = st.Snapshot()
		if len(state.Messages) != 4 || state.Run(child.ID).Status != "interrupted" {
			t.Fatal("restart lost or duplicated exchange", state.Messages)
		}
		if !strings.Contains(state.Messages[3].Text, "restarted") {
			t.Fatal("interruption reason missing")
		}
		st.Close()
	}
}

func TestLegacySyncedDelegationCannotCreateChildren(t *testing.T) {
	a := onboardingApp(t)
	st, _ := a.store.ReadOnly()
	c := st.Conversations[0]
	run := Run{ID: "old-sync", ConversationID: c.ID, BotID: c.BotID, Status: "queued", Phase: "router", Role: "router", SyncedInput: true, TargetBotIDs: []string{"other"}}
	if err := a.store.Update("fixture", c.ID, run.ID, func(st *State) error {
		st.Bots = append(st.Bots, Bot{ID: "other", Name: "Other"})
		st.Runs = append(st.Runs, run)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	a.process(t.Context(), run)
	st, _ = a.store.ReadOnly()
	if st.Run(run.ID).Status != "failed" {
		t.Fatal("stale implicit delegation was not stopped")
	}
	for _, child := range st.Runs {
		if child.ParentID == run.ID {
			t.Fatal("unexpected delegated child")
		}
	}
	if strings.Contains(a.yoboChatContext(run, false), "Other") {
		t.Fatal("synced context advertised an unrelated Bot")
	}
}
