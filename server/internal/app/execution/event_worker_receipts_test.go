package execution

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"yobo/server/internal/app/eventtasks"
	"yobo/server/internal/eventsource"
	"yobo/server/internal/routines"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
)

func TestEventWorkerReceiptAsksInBotChat(t *testing.T) {
	a, _, _ := taskFixture(t)
	dir := t.TempDir()
	a.EventTasks.Workers = map[string]eventsource.Worker{"message-worker": {
		ID: "message-worker", Directory: dir, Routes: map[string]string{"inbox": "Inbox requests"},
	}}
	current, _ := a.store.Snapshot()
	b := current.Bots[0]
	at := time.Now().Add(-time.Minute)
	r := Routine{
		ID: "routine", BotID: b.ID, ConversationID: current.MainConversation(b.ID).ID, Enabled: true,
		Name: "Inbox", Workdir: t.TempDir(), Revision: 1, EventGeneration: 3, EventEnabledAt: stamp(at),
		EventTrigger: &routines.EventTrigger{Kind: "worker", Profile: "message-worker", Workflow: "inbox", DeviceID: current.Sync.EnvironmentID},
	}
	if err := a.store.Update("test.routine", "", "", func(st *state.State) error {
		st.Routines = append(st.Routines, r)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(dir, "receipts")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	binding := eventtasks.WorkerBinding(r)
	write := func(id string, binding eventsource.WorkerBinding) {
		t.Helper()
		receipt := eventsource.WorkerReceipt{
			WorkerBinding: binding, Version: 1, Route: "inbox", SourceID: "event-" + id, MessageID: id,
			CreatedAt: time.Now(), Summary: "The source requires sign-in.", Question: "How did you handle this request?",
		}
		row, err := json.Marshal(receipt)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, strings.Repeat(id, 64)+".json"), row, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("a", binding)
	old := binding
	old.Generation--
	write("b", old)
	for _, phase := range []string{"hold", "preparing", "active"} {
		if err := a.store.Update("test.availability", "", "", func(st *state.State) error {
			st.EnvironmentHold = ""
			if phase == "hold" {
				st.EnvironmentHold = "Check the previous execution."
			} else {
				owner := st.MigrationOwner(b.ID, r.ConversationID)
				owner.Phase = phase
				st.SetMigrationOwner(b.ID, owner)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		a.EventTasks.TickEventTasks()
		if phase != "active" {
			during, _ := a.store.Snapshot()
			_, err := os.Stat(filepath.Join(dir, strings.Repeat("a", 64)+".json"))
			if err != nil || len(during.Occurrences) != 0 || len(during.Runs) != 0 || len(during.Messages) != 0 {
				t.Fatalf("receipt should remain pending during %s: %v", phase, err)
			}
		}
	}
	write("a", binding)
	a.EventTasks.TickEventTasks()
	st, _ := a.store.Snapshot()
	if len(st.Occurrences) != 1 || len(st.WorkItems) != 1 || len(st.Messages) != 1 {
		t.Fatalf("expected one deduplicated receipt, work and card: %d %d %d", len(st.Occurrences), len(st.WorkItems), len(st.Messages))
	}
	w, m := st.WorkItems[0], st.Messages[0]
	if st.Occurrences[0].Event.MessageID != "a" || w.Status != "waiting_input" ||
		m.ConversationID != r.ConversationID || m.Question == nil || m.Question.WorkItemID != w.ID ||
		!strings.Contains(m.Text, "requires sign-in") || m.Question.Text != "How did you handle this request?" {
		t.Fatalf("did not bind the notice to its own work and chat: %+v %+v", w, m)
	}
	next, err := a.ContinueWork(w.ID, work.Input{RequestID: ID(), QuestionID: m.ID, Text: "Handled manually."}, false)
	if err != nil {
		t.Fatal(err)
	}
	a.runEventWork(t.Context(), next)
	st, _ = a.store.Snapshot()
	if st.WorkItem(w.ID).Status != "completed" || st.Messages[0].Question.Answer != "Handled manually." {
		t.Fatal("answer did not settle the same work")
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 {
		t.Fatalf("committed and stale receipt files were not acknowledged: %v %v", files, err)
	}
}
