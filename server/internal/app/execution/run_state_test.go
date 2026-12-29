package execution

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestStopConversationTracksWorkUntilExecutorExits(t *testing.T) {
	a := onboardingApp(t)
	st, _ := a.store.Snapshot()
	c := st.Conversations[0]
	add := func(id, status string) {
		t.Helper()
		if err := a.store.Update("fixture", c.ID, id, func(st *State) error {
			st.Runs = append(st.Runs, Run{ID: id, ConversationID: c.ID, BotID: c.BotID, Status: status})
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	stop := func(version string, status int) {
		t.Helper()
		response := onboardingPost(a, "/v1/conversations/"+c.ID+"/stop", `{"version":"`+version+`"}`)
		if response.Code != status {
			t.Fatalf("stop: %d: %s", response.Code, response.Body)
		}
	}
	add("running", "running")
	cancelled := 0
	a.active = map[string]context.CancelFunc{"running": func() { cancelled++ }}
	stale := a.snapshot().ConversationViews[c.ID].StopVersion
	add("queued", "queued")
	stop(stale, 409)
	if cancelled != 0 {
		t.Fatal("a stale stop reached the executor")
	}
	stop(a.snapshot().ConversationViews[c.ID].StopVersion, 200)
	view := a.snapshot().ConversationViews[c.ID]
	if !view.Stopping || view.Progress["running"].Status != "cancelling" || len(view.Progress) != 1 {
		t.Fatalf("must show stopping until the executor exits: %+v", view)
	}
	stop(view.StopVersion, 200)
	if cancelled != 1 {
		t.Fatalf("cancelled executor %d times", cancelled)
	}
	delete(a.active, "running")
	if err := a.status("running", "cancelled", "stopped", "", nil); err != nil {
		t.Fatal(err)
	}
	if v := a.snapshot().ConversationViews[c.ID]; v.Stopping || v.StopVersion != "" || v.ProgressRunID != "" {
		t.Fatalf("terminal work still visible: %+v", v)
	}
}

func TestReplyAndCompletionCommitTogether(t *testing.T) {
	for _, test := range []struct {
		name, phase string
		execute     func(*Service, context.Context, Run)
	}{
		{"router", "done", (*Service).process},
		{"dispatch", "dispatched", (*Service).process},
		{"summary", "done", (*Service).summarize},
	} {
		t.Run(test.name, func(t *testing.T) {
			a := workApp(t)
			st, _ := a.store.Snapshot()
			c := st.Conversations[0]
			r := Run{ID: ID(), RequestID: ID(), BotID: c.BotID, ConversationID: c.ID, Workdir: c.Workdir, Role: "router", Source: "user", Status: "queued", Phase: "router", StartState: "not_started"}
			if test.name == "summary" {
				r.Role, r.Phase = "router_summary", "summarizing"
			}
			if err := a.store.Update("fixture", c.ID, r.ID, func(st *State) error {
				st.Runs = append(st.Runs, r)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			var before int64
			a.execute = func(ctx context.Context, in engineInput) (string, error) {
				in.Native("native-session")
				if test.name == "dispatch" {
					if _, err := in.Call(ctx, "start_work", json.RawMessage(`{"goal":"write a report","input":"explicit input","expected":"report"}`)); err != nil {
						t.Fatal(err)
					}
				}
				_, before = a.store.Snapshot()
				return "confirmed reply", nil
			}
			test.execute(a, a.ctx, r)
			events, err := a.store.Events(before)
			if err != nil || len(events) != 1 {
				t.Fatalf("reply and terminal state generated separate commits: %+v, %v", events, err)
			}
			if err := a.store.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := OpenStore(a.dataDir, c.Workdir)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			st, _ = reopened.Snapshot()
			saved := st.Run(r.ID)
			if saved.Status != "completed" || saved.Phase != test.phase || saved.Result != "confirmed reply" || st.EnvironmentHold != "" {
				t.Fatalf("restart lost the completed reply: run=%+v, hold=%q", saved, st.EnvironmentHold)
			}
			if len(st.Messages) != 1 || st.Messages[0].Text != saved.Result || st.Messages[0].RunID != r.ID {
				t.Fatalf("restart lost or duplicated the reply: %+v", st.Messages)
			}
		})
	}
}

func TestRunWaitsUntilAllNativeApprovalsAreResolved(t *testing.T) {
	a := workApp(t)
	ctx, cancel := context.WithTimeout(a.ctx, 3*time.Second)
	defer cancel()
	st, _ := a.store.Snapshot()
	c := st.Conversations[0]
	r := Run{ID: ID(), ApprovalMode: "ask", Engine: "codex", BotID: c.BotID, ConversationID: c.ID, Role: "router", Status: "running", Phase: "router"}
	if err := a.store.Update("fixture", c.ID, r.ID, func(st *State) error {
		st.Runs = append(st.Runs, r)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	updates, unsub := a.store.Subscribe()
	defer unsub()
	request := func(name string) (<-chan error, Approval) {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- a.waitApproval(ctx, r, name, json.RawMessage(`{}`), "") }()
		for {
			st, _ := a.store.Snapshot()
			for _, p := range st.Approvals {
				if p.Tool == name {
					return done, p
				}
			}
			select {
			case <-updates:
			case <-ctx.Done():
				t.Fatal("approval was not created")
			}
		}
	}
	first, a1 := request("first")
	second, a2 := request("second")
	if err := a.Resolve(a2.ID, a2.Digest, "deferred"); err != nil {
		t.Fatal(err)
	}
	if err := a.Resolve(a1.ID, a1.Digest, "approved"); err != nil {
		t.Fatal(err)
	}
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	st, _ = a.store.Snapshot()
	if got := st.Run(r.ID); got.Status != "waiting_approval" || got.Phase != "router" {
		t.Fatalf("first decision released the still-deferred Run: %s/%s", got.Status, got.Phase)
	}
	if err := a.Resolve(a2.ID, a2.Digest, "rejected"); err != nil {
		t.Fatal(err)
	}
	if err := <-second; err == nil {
		t.Fatal("rejected operation was allowed")
	}
	st, _ = a.store.Snapshot()
	if got := st.Run(r.ID); got.Status != "running" || got.Phase != "router" {
		t.Fatalf("second decision did not restore the Router: %s/%s", got.Status, got.Phase)
	}
}

func TestFinishReplyPreservesStreamIdentityAndRespectsCancellation(t *testing.T) {
	for _, name := range []string{"completed", "cancelled"} {
		t.Run(name, func(t *testing.T) {
			a := workApp(t)
			st, _ := a.store.Snapshot()
			c := st.Conversations[0]
			r := Run{ID: ID(), BotID: c.BotID, ConversationID: c.ID, Role: "router", Status: "running", Phase: "router", DingTalkReceipt: "source-receipt"}
			a.progress(r.ID, "streamed")
			pos := a.replies.Position(r.ID)
			if err := a.store.Update("fixture", c.ID, r.ID, func(st *State) error {
				st.Runs = append(st.Runs, r)
				st.Messages = append(st.Messages,
					Message{ID: "prompt", ConversationID: c.ID, Role: "user", Created: stamp(instant(pos.Created).Add(-time.Second))},
					Message{ID: "next-message", ConversationID: c.ID, Role: "user", Created: stamp(instant(pos.Created).Add(time.Second))})
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if name == "cancelled" {
				ctx, cancel := context.WithCancel(a.ctx)
				defer cancel()
				a.active[r.ID] = cancel
				if err := a.Cancel(r.ID); err != nil || ctx.Err() == nil {
					t.Fatalf("cancellation was not sent: %v", err)
				}
			}
			a.finishReply(r, "done", "confirmed", nil)
			st, _ = a.store.Snapshot()
			saved := st.Run(r.ID)
			if saved.Status != name || saved.StartState != "ended" {
				t.Fatalf("unexpected terminal state: %+v", saved)
			}
			if name == "cancelled" {
				if len(st.Messages) != 2 || saved.DingTalkReplyMessage != "" {
					t.Fatalf("late response resurrected a cancelled run: %+v", st.Messages)
				}
				return
			}
			if len(st.Messages) != 3 || st.Messages[1].ID != pos.ID || st.Messages[1].Created != pos.Created || st.Messages[1].Text != "confirmed" || saved.DingTalkReplyMessage != pos.ID {
				t.Fatalf("stream response lost its position or DingTalk link: %+v, %q", st.Messages, saved.DingTalkReplyMessage)
			}
		})
	}
}

func (a *Service) message(conversation, runID, role, text string) error {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	position := a.replies.Position(runID)
	return a.store.Update("message.created", conversation, runID, func(st *State) error {
		r := st.Run(runID)
		if r != nil && (r.Status == "cancelled" || r.Status == "cancelling" || r.Status == "interrupted") {
			return nil
		}
		recordChatMessage(st, r, Message{ConversationID: conversation, RunID: runID, Role: role, Text: text}, position)
		return nil
	})
}
