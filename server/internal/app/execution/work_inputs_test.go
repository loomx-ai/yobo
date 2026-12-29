package execution

import (
	"context"
	"errors"
	"strings"
	"testing"

	"yobo/server/internal/state"
)

func TestNewAttemptRequiresLiveBotAndLocalHistory(t *testing.T) {
	for _, mode := range []string{"deleted worker", "deleted sender", "migrated history", "live delegation"} {
		t.Run(mode, func(t *testing.T) {
			a := workApp(t)
			sender, worker := ID(), ID()
			r := Run{ID: ID(), BotID: worker, ConversationID: ID(), Engine: "codex", ApprovalMode: "full",
				Workdir: t.TempDir(), Status: "running", Phase: "worker", Created: now()}
			if err := a.store.Update("fixture", "", "", func(st *State) error {
				st.Bots = append(st.Bots, Bot{ID: sender}, Bot{ID: worker})
				st.Conversations = append(st.Conversations, Conversation{ID: r.ConversationID, BotID: sender, Workdir: r.Workdir})
				attachWork(st, &r, "message", ID())
				st.Runs = append(st.Runs, r)
				setRunState(st, st.Run(r.ID), "failed", "worker", "partial", errors.New("failed"))
				if mode == "migrated history" {
					st.SetMigrationOwner(sender, state.MigrationOwner{Phase: "active"})
					st.Run(r.ID).Historical = true
					st.WorkItem(r.WorkItemID).Historical = true
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if id := map[string]string{"deleted worker": worker, "deleted sender": sender}[mode]; id != "" {
				if err := a.BotCommands().DeleteBot(id); err != nil {
					t.Fatal(err)
				}
			}
			_, before := a.store.Snapshot()
			summaryErr := a.Summarize(r.ID)
			_, retryErr := a.ContinueWork(r.WorkItemID, WorkInput{RequestID: ID(), Text: "finish"}, true)
			st, after := a.store.Snapshot()
			if mode == "live delegation" {
				if retryErr != nil || summaryErr != nil || len(st.Runs) != 3 {
					t.Fatalf("valid delegation blocked: summary=%v retry=%v", summaryErr, retryErr)
				}
			} else if summaryErr == nil || retryErr == nil || before != after || len(st.Runs) != 1 {
				t.Fatalf("stale execution accepted: summary=%v retry=%v runs=%d", summaryErr, retryErr, len(st.Runs))
			}
		})
	}
}

func TestDeliveryKeepsResultWhenWorkIsRetriedBeforePosting(t *testing.T) {
	a := workApp(t)
	definition := saveTestRoutine(t, a)
	created := controlTestRoutine(t, a, definition, "run")
	st, _ := a.store.Snapshot()
	w := st.WorkItem(created.WorkItemID)
	firstID := w.ActiveRunID
	a.status(firstID, "failed", "worker", "PARTIAL_RESULT", errors.New("ORIGINAL_FAILURE"))
	next, err := a.ContinueWork(w.ID, WorkInput{RequestID: ID(), Text: "Continue after checking the files."}, true)
	if err != nil {
		t.Fatal(err)
	}
	a.status(next.ID, "completed", "done", "RETRY_RESULT", nil)
	a.flushDeliveries()
	a.flushDeliveries()
	st, _ = a.store.Snapshot()
	if len(st.Deliveries) != 2 {
		t.Fatal("result versions lost", st.Deliveries)
	}
	for i, d := range st.Deliveries {
		if d.State != "posted" {
			t.Fatal("delivery not posted", d)
		}
		found := false
		for _, m := range st.Messages {
			if m.ID == d.MessageID {
				found = true
				if i == 0 && (m.RunID != firstID || !strings.Contains(m.Text, "ORIGINAL_FAILURE") || strings.Contains(m.Text, "RETRY_RESULT")) {
					t.Fatal("earlier outcome overwritten", m)
				}
				if i == 1 && (m.RunID != next.ID || !strings.Contains(m.Text, "RETRY_RESULT")) {
					t.Fatal("retry result missing", m)
				}
			}
		}
		if !found {
			t.Fatal("result message missing")
		}
	}
}

func TestWorkInstructionsWaitForEndAndSurviveRestart(t *testing.T) {
	a := workApp(t)
	definition := saveTestRoutine(t, a)
	created := controlTestRoutine(t, a, definition, "run")
	st, _ := a.store.Snapshot()
	w := st.WorkItem(created.WorkItemID)
	firstID := w.ActiveRunID
	// Mirrored requests must wait for the whole work, including continuations.
	a.store.Update("fixture", "", "", func(st *State) error {
		for _, c := range []string{w.ConversationID, "peer-conversation"} {
			st.Messages = append(st.Messages, Message{ID: ID(), ConversationID: c, RunID: firstID, Role: "bot", ExchangeKind: "request"})
		}
		return nil
	})
	started, release := make(chan struct{}), make(chan struct{})
	a.execute = func(ctx context.Context, in engineInput) (string, error) {
		close(started)
		select {
		case <-release:
			return "INITIAL_RESULT", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	a.DispatchNext()
	<-started
	p := WorkInput{RequestID: ID(), Text: "EXTRA_INSTRUCTION"}
	if _, e := a.ContinueWork(w.ID, p, false); e != nil {
		t.Fatal(e)
	}
	if _, e := a.ContinueWork(w.ID, p, false); e != nil {
		t.Fatal(e)
	}
	conflict := p
	conflict.Text = "different"
	if _, e := a.ContinueWork(w.ID, conflict, false); e == nil {
		t.Fatal("request conflict accepted")
	}
	st, _ = a.store.Snapshot()
	if len(st.Runs) != 1 || len(st.WorkItem(w.ID).Inputs) != 1 || len(st.Deliveries) != 0 {
		t.Fatal("instruction executed early or duplicated")
	}
	close(release)
	a.wg.Wait()
	st, _ = a.store.Snapshot()
	w = st.WorkItem(w.ID)
	if w.Status != "queued" || len(w.RunIDs) != 2 || len(st.Deliveries) != 0 || w.Inputs[0].State != "included" {
		t.Fatal("continuation not transactionally queued", w)
	}
	for _, m := range st.Messages {
		if m.ExchangeKind == "reply" {
			t.Fatal("premature exchange reply")
		}
	}
	secondID := w.ActiveRunID
	queued := *st.Run(secondID)
	if queued.StartState != "not_started" || queued.AttemptEpoch != "" || len(queued.NativeIDs) != 0 || !strings.Contains(queued.Input, "INITIAL_RESULT") || !strings.Contains(queued.Input, p.Text) {
		t.Fatal("continuation lost context or reused execution", queued)
	}
	a.store.Close()
	restored, err := OpenStore(a.dataDir, definition.Workdir)
	if err != nil {
		t.Fatal(err)
	}
	a.store = restored
	defer restored.Close()
	st, _ = a.store.Snapshot()
	if st.WorkItem(w.ID).ActiveRunID != secondID || st.Run(secondID).Status != "queued" {
		t.Fatal("safe continuation lost on restart")
	}
	if _, e := a.ContinueWork(w.ID, p, false); e != nil {
		t.Fatal("retransmission after restart", e)
	}
	a.execute = func(ctx context.Context, in engineInput) (string, error) {
		if !strings.Contains(in.Prompt, p.Text) {
			t.Error("additional instruction not supplied")
		}
		return "FINAL_RESULT", nil
	}
	a.DispatchNext()
	a.wg.Wait()
	a.flushDeliveries()
	a.flushDeliveries()
	st, _ = a.store.Snapshot()
	if st.WorkItem(w.ID).Status != "completed" || len(st.Runs) != 2 || len(st.Deliveries) != 1 || st.Deliveries[0].State != "posted" {
		t.Fatal("final delivery incorrect", st.Deliveries)
	}
	replies := 0
	for _, m := range st.Messages {
		if m.ExchangeKind == "reply" {
			replies++
			if m.RunID != secondID || m.Text != "FINAL_RESULT" {
				t.Fatal("wrong final reply", m)
			}
		}
	}
	if replies != 2 {
		t.Fatal("mirrored final replies missing or duplicated", replies)
	}
	for _, m := range st.Messages {
		if m.Role == "assistant" && m.Text == "FINAL_RESULT" {
			t.Fatal("delivery duplicated mirrored result")
		}
	}
}

func TestPendingInstructionsDoNotAnswerQuestionsOrReviveStoppedWork(t *testing.T) {
	for _, result := range []string{"needs_input", "failed", "cancelled", "interrupted"} {
		t.Run(result, func(t *testing.T) {
			a := workApp(t)
			definition := saveTestRoutine(t, a)
			created := controlTestRoutine(t, a, definition, "run")
			st, _ := a.store.Snapshot()
			w := st.WorkItem(created.WorkItemID)
			firstID := w.ActiveRunID
			a.status(firstID, "running", "worker", "", nil)
			if _, e := a.ContinueWork(w.ID, WorkInput{RequestID: ID(), Text: "PENDING_DETAIL"}, false); e != nil {
				t.Fatal(e)
			}
			if result == "needs_input" {
				a.store.Update("fixture", "", "", func(st *State) error {
					st.Run(firstID).Report = &WorkReport{Outcome: "needs_input", Summary: "Ready", Question: "Which branch?"}
					st.Messages = append(st.Messages, Message{ID: "prior-reply", ConversationID: w.ConversationID, Role: "assistant", Text: "Default branch is main"})
					return nil
				})
				a.status(firstID, "completed", "done", "", nil)
				st, _ = a.store.Snapshot()
				w = st.WorkItem(w.ID)
				if w.Status != "waiting_input" || len(st.Runs) != 1 || w.Inputs[0].State != "pending" {
					t.Fatal("instruction answered an unasked question", w)
				}
				quote := &MessageQuote{MessageID: "prior-reply", Text: "Default branch is main"}
				next, e := a.ContinueWork(w.ID, WorkInput{RequestID: ID(), QuestionID: w.QuestionID, Text: "main", Quote: quote}, false)
				if e != nil || !strings.Contains(next.Input, "PENDING_DETAIL") || !strings.Contains(next.Input, quote.Text) {
					t.Fatal("explicit answer lost pending instruction or quote", e)
				}
				st, _ = a.store.Snapshot()
				if m := st.Messages[len(st.Messages)-1]; m.Text != "main" || m.Quote == nil || *m.Quote != *quote {
					t.Fatal("work input lost its separate quote", m)
				}
				return
			}
			a.status(firstID, result, "stopped", "partial", nil)
			a.status(firstID, "completed", "late", "late", nil)
			st, _ = a.store.Snapshot()
			w = st.WorkItem(w.ID)
			if w.Status != result || len(st.Runs) != 1 || w.Inputs[0].State != "not_applied" {
				t.Fatal("stopped work revived", w)
			}
		})
	}
}
