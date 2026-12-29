package execution

import (
	"context"
	"fmt"
	"testing"
	"time"

	"yobo/server/internal/chat"
	dingevents "yobo/server/internal/eventapps/dingtalk"
	"yobo/server/internal/eventsource"
	"yobo/server/internal/routines"
)

func TestEventBacklogPreservesInteractiveCapacity(t *testing.T) {
	a, source, _ := taskFixture(t)
	a.EventTasks.Adapters[routines.EventDingTalkKind] = source
	if err := a.store.Update("test.tasks", "", "", func(st *State) error {
		st.SetInstalled(dingevents.AppID, true)
		c := st.Conversations[0]
		st.Bots = append(st.Bots, Bot{ID: "b", Name: "Another Bot", Engine: "codex"})
		st.Conversations = append(st.Conversations, Conversation{ID: "c", BotID: "b", Workdir: c.Workdir})
		st.Routines = append(st.Routines, routines.Routine{
			ID: "first", BotID: c.BotID, ConversationID: c.ID, Enabled: true, Revision: 1, StateVersion: 1, EventGeneration: 1,
			Name: "first", Instructions: "Handle this event", Workdir: c.Workdir,
			EventTrigger: &routines.EventTrigger{Kind: routines.EventDingTalkKind, Workflow: routines.EventAgentWorkflow,
				Profile: "org:me", Scope: "local", DeviceID: st.Sync.EnvironmentID,
				Filter: &dingevents.Filter{Types: []string{dingevents.Direct}, SenderIDs: []string{"sender"}, ConversationIDs: []string{}, ContainsAny: []string{}}},
		})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	listener := startTaskSource(t, a, source)
	started := make(chan struct{}, 2)
	a.execute = func(ctx context.Context, _ engineInput) (string, error) {
		select {
		case started <- struct{}{}:
		case <-ctx.Done():
		}
		<-ctx.Done()
		return "", ctx.Err()
	}
	waitStarted := func() {
		t.Helper()
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("execution did not start")
		}
	}
	for i := 0; i < 50; i++ {
		id := fmt.Sprintf("m%d", i)
		if err := listener.emit(eventsource.Event{ID: id, Type: dingevents.Direct, CreatedAt: time.Now(), ConversationID: "chat", MessageID: id,
			SenderID: "sender", Payload: []byte(marshal(object{"message_id": id}))}); err != nil {
			t.Fatal(err)
		}
		a.DispatchNext()
		if i == 0 {
			waitStarted()
		}
	}
	st, _ := a.store.ReadOnly()
	if len(st.WorkItems) != 50 || activeRunCount(a) != 1 {
		t.Fatalf("expected one active event and a backlog, got %d work items and %d running", len(st.WorkItems), activeRunCount(a))
	}
	if _, err := a.SendMessage("c", chat.SendMessageInput{RequestID: ID(), Text: "hi"}); err != nil {
		t.Fatal(err)
	}
	a.DispatchNext()
	waitStarted()
	if activeRunCount(a) != 2 {
		t.Fatal("the unrelated conversation did not run independently")
	}
}

func TestFullInteractiveQueueAcceptsExistingRunInputOnly(t *testing.T) {
	a := workApp(t)
	st, _ := a.store.ReadOnly()
	conversation := st.Conversations[0].ID
	first, err := a.SendMessage(conversation, chat.SendMessageInput{RequestID: ID(), Text: "first turn"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.store.Update("fixture", "", "", func(st *State) error {
		for i := 1; i < 50; i++ {
			st.Runs = append(st.Runs, Run{ID: ID(), ConversationID: conversation, BotID: first.BotID, Workdir: first.Workdir,
				Role: "worker", Phase: "worker", Source: "user", Status: "queued"})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	run, err := a.SendMessage(conversation, chat.SendMessageInput{RequestID: ID(), Text: "add to existing turn"})
	if err != nil || run.ID != first.ID || len(run.Inputs) != 1 {
		t.Fatalf("append failed: %v", err)
	}
	if err := a.store.Update("fixture", "", "", func(st *State) error {
		for i := range st.Runs {
			st.Runs[i].Status = "running"
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SendMessage(conversation, chat.SendMessageInput{RequestID: ID(), Text: "new turn"}); err == nil || err.Error() != "Too many messages are waiting. Finish existing work first." {
		t.Fatalf("expected full interactive queue, got %v", err)
	}
}
