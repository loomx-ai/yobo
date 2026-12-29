package execution

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestRouterHandlesMessagesAndSteersWhileWorkerRuns(t *testing.T) {
	a := workApp(t)
	st, _ := a.store.Snapshot()
	c := st.Conversations[0]
	workerStarted := make(chan engineInput, 1)
	secondStarted := make(chan struct{}, 1)
	steered := make(chan error, 1)
	a.execute = func(ctx context.Context, in engineInput) (string, error) {
		switch {
		case in.Prompt == "Start the original work":
			reply, err := in.Call(ctx, "start_work", json.RawMessage(`{"goal":"Original worker","input":"","expected":"result"}`))
			in.ChatCheckpoint.Save("router-thread", "first-turn", reply)
			return reply, err
		case strings.HasPrefix(in.Prompt, "Goal: Original worker"):
			in.PublicUpdate("interim", "The source records match.")
			workerStarted <- in
			<-ctx.Done()
			return "", ctx.Err()
		case in.Prompt == "Is it running?":
			if in.ChatCheckpoint == nil || in.ChatCheckpoint.ThreadID != "router-thread" {
				t.Error("the follow-up did not resume the original Router thread")
			}
			raw, err := in.Call(ctx, "list_active_work", json.RawMessage(`{}`))
			var items []struct{ Milestone string }
			if err != nil || json.Unmarshal([]byte(raw), &items) != nil || len(items) != 1 || items[0].Milestone != "The source records match." {
				t.Errorf("expected the active worker's milestone, got %s (%v)", raw, err)
			}
			return "The original work is running.", nil
		case in.Prompt == "Limit the original work to Markdown":
			raw, err := in.Call(ctx, "list_active_work", json.RawMessage(`{}`))
			if err == nil {
				var items []struct{ ID string }
				if err = json.Unmarshal([]byte(raw), &items); err == nil && len(items) == 1 {
					args, _ := json.Marshal(map[string]string{"work_id": items[0].ID, "instruction": "Limit the result to Markdown."})
					_, err = in.Call(ctx, "steer_work", args)
				} else if err == nil {
					t.Error("expected exactly one active WorkItem", raw)
				}
			}
			steered <- err
			return "I sent the change to the Worker.", err
		case in.Prompt == "Start a separate task":
			return in.Call(ctx, "start_work", json.RawMessage(`{"goal":"Separate worker","input":"","expected":"result"}`))
		case strings.HasPrefix(in.Prompt, "Goal: Separate worker"):
			secondStarted <- struct{}{}
			return "Independent result", nil
		default:
			t.Errorf("unexpected Router or Worker prompt: %q", in.Prompt)
			return "", nil
		}
	}
	send := func(text string) Run {
		t.Helper()
		run, err := a.SendMessage(c.ID, SendMessageInput{RequestID: ID(), Text: text})
		if err != nil {
			t.Fatal(err)
		}
		a.DispatchNext()
		return run
	}
	waitReply := func(run Run, expected string) {
		t.Helper()
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			st, _ := a.store.ReadOnly()
			a.mu.Lock()
			active := a.active[run.ID] != nil
			a.mu.Unlock()
			if got := st.Run(run.ID); !active && got.Status == "completed" && strings.Contains(got.Result, expected) {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("Router did not finish while the original Worker was blocked")
	}
	first := send("Start the original work")
	a.wg.Wait()
	waitReply(first, "Work accepted")
	a.DispatchNext()
	var worker engineInput
	select {
	case worker = <-workerStarted:
	case <-time.After(time.Second):
		t.Fatal("original Worker did not start")
	}
	waitReply(send("Is it running?"), "original work is running")
	select {
	case input := <-worker.Followups:
		t.Fatalf("ordinary question bypassed the Router: %q", input.Prompt)
	default:
	}
	waitReply(send("Limit the original work to Markdown"), "sent the change")
	if err := <-steered; err != nil {
		t.Fatal(err)
	}
	select {
	case input := <-worker.Followups:
		if !strings.Contains(input.Prompt, "Limit the result to Markdown.") {
			t.Fatalf("unexpected instruction: %q", input.Prompt)
		}
		input.Accepted(nil)
	case <-time.After(time.Second):
		t.Fatal("Router instruction did not reach the live Worker")
	}
	waitReply(send("Start a separate task"), "Work accepted")
	a.DispatchNext()
	select {
	case <-secondStarted:
	case <-time.After(time.Second):
		t.Fatal("separate Worker waited behind the original work")
	}
}

func TestLiveRouterCanRouteAnotherMessageAfterStartingWork(t *testing.T) {
	a := workApp(t)
	st, _ := a.store.Snapshot()
	c := st.Conversations[0]
	initialWorkCreated := make(chan struct{}, 1)
	workerStarted := make(chan engineInput, 1)
	forwarded := make(chan error, 1)
	a.execute = func(ctx context.Context, in engineInput) (string, error) {
		if strings.HasPrefix(in.Prompt, "Goal: First work") {
			workerStarted <- in
			<-ctx.Done()
			return "", ctx.Err()
		}
		if _, err := in.Call(ctx, "start_work", json.RawMessage(`{"goal":"First work","input":"","expected":"result"}`)); err != nil {
			return "", err
		}
		initialWorkCreated <- struct{}{}
		select {
		case next := <-in.Followups:
			if next.Prompt != "Return Markdown only" {
				t.Errorf("unexpected Router follow-up: %q", next.Prompt)
			}
			next.Accepted(nil)
		case <-ctx.Done():
			return "", ctx.Err()
		}
		st, _ := a.store.Snapshot()
		args, _ := json.Marshal(map[string]string{"work_id": st.WorkItems[0].ID, "instruction": "Return Markdown only"})
		_, err := in.Call(ctx, "steer_work", args)
		forwarded <- err
		return "Instruction acknowledged", err
	}
	router, err := a.SendMessage(c.ID, SendMessageInput{RequestID: ID(), Text: "Start the work"})
	if err != nil {
		t.Fatal(err)
	}
	a.DispatchNext()
	select {
	case <-initialWorkCreated:
	case <-time.After(time.Second):
		t.Fatal("Router did not create the first work")
	}
	a.DispatchNext()
	var worker engineInput
	select {
	case worker = <-workerStarted:
	case <-time.After(time.Second):
		t.Fatal("Worker waited for the Router to exit")
	}
	next, err := a.SendMessage(c.ID, SendMessageInput{RequestID: ID(), Text: "Return Markdown only"})
	if err != nil || next.ID != router.ID {
		t.Fatalf("the message did not join the live Router: %q, %v", next.ID, err)
	}
	select {
	case err := <-forwarded:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("the live Router did not forward the new message")
	}
	select {
	case input := <-worker.Followups:
		if !strings.Contains(input.Prompt, "Return Markdown only") {
			t.Fatalf("unexpected Worker follow-up: %q", input.Prompt)
		}
		input.Accepted(nil)
	case <-time.After(time.Second):
		t.Fatal("Worker did not receive the additional instruction")
	}
}
