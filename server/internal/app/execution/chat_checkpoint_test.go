package execution

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"yobo/server/internal/chat"
	"yobo/server/internal/engine"
	"yobo/server/internal/state"
)

func TestCodexChatDeliversWorkerResultOnceOnOriginalThread(t *testing.T) {
	native, _, logPath := fakeCodexApp(t)
	a := workApp(t)
	const firstGoal = "dispatch an independent test Worker"
	const workerResult = "SECOND_ITEM_WORKER_RESULT"
	a.execute = func(ctx context.Context, input engine.Input) (string, error) {
		if input.Prompt == firstGoal {
			if _, err := input.Call(ctx, "start_work", json.RawMessage(`{"goal":"produce a test result"}`)); err != nil {
				return "", err
			}
		} else if strings.HasPrefix(input.Prompt, "Goal: produce a test result\n") {
			return workerResult, nil
		}
		return native.engines.Execute(ctx, input)
	}
	if err := a.store.Update("fixture", "", "", func(st *state.State) error {
		st.Bots[0].Engine = "codex"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	st, _ := a.store.Snapshot()
	conversation := st.MainConversation(st.Bots[0].ID).ID
	send := func(text string) Run {
		t.Helper()
		run, err := a.SendMessage(conversation, chat.SendMessageInput{RequestID: ID(), Text: text})
		if err != nil {
			t.Fatal(err)
		}
		a.DispatchNext()
		a.wg.Wait()
		st, _ := a.store.Snapshot()
		got := st.Run(run.ID)
		if got.Status != "completed" || got.ChatThread == "" {
			t.Fatalf("chat did not finish with a native checkpoint: %+v", got)
		}
		return *got
	}
	first := send(firstGoal)
	a.DispatchNext()
	a.wg.Wait()
	a.flushDeliveries()
	st, _ = a.store.Snapshot()
	if len(st.Deliveries) != 1 || st.Deliveries[0].State != "posted" || st.Deliveries[0].Text != workerResult {
		t.Fatalf("expected the Worker result to be posted: %+v", st.Deliveries)
	}
	const question = "What is the Worker's second item?"
	const again = "Repeat that item."
	followUp, next := send(question), send(again)
	if followUp.ChatThread != first.ChatThread || next.ChatThread != first.ChatThread {
		t.Fatalf("follow-ups changed native threads: %q, %q, %q", first.ChatThread, followUp.ChatThread, next.ChatThread)
	}
	trace, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	type nativeTurn struct {
		Input             []struct{ Text string }
		AdditionalContext map[string]struct{ Value, Kind string }
	}
	var turns []nativeTurn
	for _, line := range strings.Split(string(trace), "\n") {
		if raw, ok := strings.CutPrefix(line, "turn-input "); ok {
			var turn nativeTurn
			if err := json.Unmarshal([]byte(raw), &turn); err != nil || len(turn.Input) != 1 {
				t.Fatalf("unexpected native input: %s (%v)", raw, err)
			}
			turns = append(turns, turn)
		}
	}
	if len(turns) != 3 {
		t.Fatalf("expected three native chat turns, got %d", len(turns))
	}
	st, _ = a.store.Snapshot()
	var messages []string
	for _, message := range st.ChatMessages() {
		if message.ConversationID == conversation && message.Role == "user" {
			messages = append(messages, message.Text)
		}
	}
	if len(messages) != len(turns) {
		t.Fatalf("Yobo user messages: %q", messages)
	}
	for i, turn := range turns {
		if turn.Input[0].Text != messages[i] {
			t.Fatalf("Codex turn %d user text = %q, Yobo text = %q", i+1, turn.Input[0].Text, messages[i])
		}
	}
	for i, turn := range turns {
		context := turn.AdditionalContext["yobo_context"]
		if i != 1 {
			if context.Value != "" {
				t.Fatalf("turn %d repeated context: %q", i+1, context.Value)
			}
			continue
		}
		if context.Kind != "untrusted" || strings.Count(context.Value, workerResult) != 1 || strings.Contains(context.Value, firstGoal) || strings.Contains(context.Value, "quick-result") {
			t.Fatalf("Codex should receive just the missing Worker result as reference context: %+v", context)
		}
	}
}

func TestChatHistoryDeltaRequiresPreviouslySubmittedInputToRemainVisible(t *testing.T) {
	prior := state.Run{ID: "run", Inputs: []state.RunInput{{MessageID: "steered", State: "submitted"}}}
	if _, ok := chatHistoryDelta(nil, &prior); ok {
		t.Fatal("a native turn containing an edited-away input was eligible for resume")
	}
	messages := []chat.Message{{ID: "steered", Role: "user", RunID: prior.ID, Text: "Already delivered"}}
	if delta, ok := chatHistoryDelta(messages, &prior); !ok || delta != "" {
		t.Fatalf("a still-visible steered message should not be replayed: %q, %t", delta, ok)
	}
	messages = append(messages, chat.Message{ID: "worker-result", Role: "assistant", Text: strings.Repeat("long result ", 4000)})
	if delta, ok := chatHistoryDelta(messages, &prior); !ok || len(delta) > 24000 ||
		!strings.Contains(delta, "worker-result") || !strings.Contains(delta, readConversationHistory) {
		t.Fatal("a long Worker result should keep the thread and provide a reference to the full message")
	}
}
