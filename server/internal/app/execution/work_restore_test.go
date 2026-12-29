package execution

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"yobo/server/internal/app/eventtasks"
	"yobo/server/internal/assistant"
	"yobo/server/internal/chat"
	"yobo/server/internal/connectors"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/engine"
	"yobo/server/internal/routines"
	"yobo/server/internal/secrets"
	"yobo/server/internal/secrets/secretstest"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
)

func TestRecoverLegacyCodexShutdown(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS upgrade from the previous desktop")
	}
	a := workApp(t)
	task := saveTestRoutine(t, a)
	out := controlTestRoutine(t, a, task, "run")
	a.execute = func(context.Context, engineInput) (string, error) {
		return "", errors.Join(context.Canceled, fmt.Errorf("%w: Codex interrupt confirmation timed out", engine.ErrExecutionUnknown))
	}
	a.DispatchNext()
	a.wg.Wait()
	st, _ := a.store.Snapshot()
	w := st.WorkItem(out.WorkItemID)
	run := st.Run(w.ActiveRunID)
	if st.EnvironmentHold == "" || run.Status != "interrupted" || routine(&st, task.ID).HoldReason != run.Error {
		t.Fatal("expected the legacy stop-confirmation failure")
	}
	for _, test := range []struct {
		name   string
		change func(*state.State)
	}{
		{"database restore", func(s *state.State) { s.EnvironmentHold = state.RestoreEnvironmentHold }},
		{"unresolved write", func(s *state.State) {
			s.ConnectorIntents = append(s.ConnectorIntents, connectors.ConnectorIntent{WorkItemID: w.ID, Status: "unknown"})
		}},
		{"unfinished command", func(s *state.State) {
			s.Tools = append(s.Tools, state.ToolRecord{ID: "tool", RunID: run.ID, Status: "running"})
		}},
		{"other failure", func(s *state.State) { s.Run(run.ID).Error = engine.ErrExecutionUnknown.Error() }},
	} {
		t.Run(test.name, func(t *testing.T) {
			before, _ := a.store.Snapshot()
			test.change(&before)
			Recover(&before, a.dataDir)
			if before.EnvironmentHold == "" || routine(&before, task.ID).HoldReason == "" {
				t.Fatal("startup discarded an unresolved hold")
			}
		})
	}
	// An old app-server could still have the data directory as its cwd.
	cmd := exec.Command("/bin/sleep", "30")
	cmd.Dir = a.dataDir
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	Recover(&st, a.dataDir)
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if st.EnvironmentHold == "" {
		t.Fatal("released the hold while the old process was still present")
	}
	if err := a.store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(a.dataDir, task.Workdir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	after, _ := reopened.Snapshot()
	r := routine(&after, task.ID)
	if after.EnvironmentHold != "" || r.HoldReason != "" || !r.Enabled || !instant(r.NextAt).After(time.Now()) {
		t.Fatalf("legacy hold survived the upgrade: %q, %q, next %q", after.EnvironmentHold, r.HoldReason, r.NextAt)
	}
	if len(after.Runs) != len(st.Runs) || after.Run(run.ID).Status != "interrupted" || after.WorkItem(w.ID).Status != "interrupted" {
		t.Fatal("recovery changed or replayed the interrupted work")
	}
}

func TestEnvironmentCheckSkipsMigratedRoutines(t *testing.T) {
	a := workApp(t)
	local := saveTestRoutine(t, a)
	moved := local
	moved.ID, moved.BotID, moved.ConversationID = state.ID(), state.ID(), state.ID()
	if err := a.store.Update("fixture.restored", "", "", func(st *state.State) error {
		st.Bots = append(st.Bots, Bot{ID: moved.BotID})
		st.Conversations = append(st.Conversations, Conversation{ID: moved.ConversationID, BotID: moved.BotID})
		st.Routines = append(st.Routines, moved)
		st.BeginSyncRecovery("recovery")
		st.SetMigrationOwner(moved.BotID, state.MigrationOwner{
			Identity: st.Sync.EnvironmentID + "/" + moved.ConversationID, Version: 1, Phase: "recovery",
			Address: state.MigrationAddress{Environment: "peer", Bot: "target", Conversation: "target-conversation"},
		})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	before, _ := a.store.Snapshot()
	if err := a.ClearEnvironmentHold(true, before.Sync.RecoveryID); err != nil {
		t.Fatal(err)
	}
	after, _ := a.store.Snapshot()
	if after.EnvironmentHold != "" || routine(&after, local.ID).HoldReason != "" {
		t.Fatal("the local routine is still paused after confirmation")
	}
	if !after.MigrationLocked(moved.BotID) || !reflect.DeepEqual(routine(&before, moved.ID), routine(&after, moved.ID)) {
		t.Fatal("environment confirmation changed the migrated routine or unlocked its old owner")
	}
}

func TestRestoreDispatchesOnlyVerifiedOriginalWork(t *testing.T) {
	dir, workdir := t.TempDir(), t.TempDir()
	open := func() *state.Store {
		t.Helper()
		s, err := OpenStore(dir, workdir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	store := open()
	ids := map[string]string{}
	workIDs := map[string]string{}
	var questionID, legacyQuestionID, connectionRequestID, conversationID, questionDeliveryID string
	routineID, heldRoutineID, pausedRoutineID := state.ID(), state.ID(), state.ID()
	reminderID, reminderItemID := state.ID(), state.ID()
	past := stamp(time.Now().Add(-75 * time.Minute))
	if err := store.Update("fixture.queue", "", "", func(st *state.State) error {
		bot, conversation := st.Bots[0], st.Conversations[0]
		conversationID = conversation.ID
		for _, goal := range []string{"queued locally", "started since backup", "sent from a device", "edited since backup"} {
			r := state.Run{ID: state.ID(), RequestID: state.ID(), Goal: goal, BotID: bot.ID, Engine: bot.Engine,
				ConversationID: conversation.ID, Workdir: workdir, Status: "queued", Phase: "worker", Created: state.Now(), Updated: state.Now()}
			attachWork(st, &r, "message", r.RequestID)
			st.Runs = append(st.Runs, r)
			ids[goal], workIDs[goal] = r.ID, r.WorkItemID
			if goal == "sent from a device" {
				st.Sync.Receipts = map[string]state.SyncReceipt{"remote": {CommandID: state.ID(), BotID: bot.ID, RunID: r.ID, WorkID: r.WorkItemID}}
			}
		}
		for _, goal := range []string{"waiting for a question", "waiting for a connection"} {
			r := state.Run{ID: state.ID(), RequestID: state.ID(), Goal: goal, BotID: bot.ID, Engine: bot.Engine,
				ConversationID: conversationID, Workdir: workdir, Status: "running", Phase: "worker", Created: state.Now(), Updated: state.Now()}
			attachWork(st, &r, "message", r.RequestID)
			w := st.WorkItem(r.WorkItemID)
			ids[goal], workIDs[goal] = r.ID, w.ID
			if goal == "waiting for a question" {
				r.Report = &work.WorkReport{Outcome: "needs_input", Question: "Which file?"}
				setRunState(st, &r, "completed", "worker", "", nil)
				questionID = w.QuestionID
			} else {
				connectionRequestID = state.ID()
				w.ConnectorPending = connectionRequestID
				st.ConnectionRequests = append(st.ConnectionRequests, connectors.ConnectionRequest{
					ID: connectionRequestID, WorkItemID: w.ID, OriginRunID: r.ID, BotID: bot.ID, Status: "pending",
				})
				setRunState(st, &r, "completed", "connector_handoff", "", nil)
			}
			st.Runs = append(st.Runs, r)
		}
		legacyQuestionID = state.ID()
		st.Messages = append(st.Messages, chat.Message{ID: legacyQuestionID, ConversationID: conversationID, Role: "assistant",
			Created: state.Now(), Question: &chat.Question{Text: "Which path?", Expires: stamp(time.Now().Add(time.Hour))}})
		questionDeliveryID = "delivery:" + questionID + ":question"
		st.DingTalkOutbox = append(st.DingTalkOutbox, dingtalk.Delivery{ID: questionDeliveryID, State: "pending"})
		plan := routines.Routine{ID: routineID, BotID: bot.ID, ConversationID: conversationID, Enabled: true,
			Schedule: routines.RoutineSchedule{Kind: "interval", TimeZone: "UTC", AnchorAt: past, EveryMinutes: 60}, NextAt: past}
		held := plan
		held.ID, held.HoldReason = heldRoutineID, "Review the previous action."
		paused := plan
		paused.ID, paused.Enabled, paused.NextAt = pausedRoutineID, false, ""
		st.Routines = append(st.Routines, plan, held, paused)
		evidenceMessageID := state.ID()
		st.Messages = append(st.Messages, chat.Message{ID: evidenceMessageID, ConversationID: conversationID, Role: "user", Text: "Remind me to finish the file", Created: state.Now()})
		st.Assistant.Items = append(st.Assistant.Items, assistant.FollowUp{
			Item:    assistant.Item{ID: reminderItemID, NoticeID: reminderID, Status: assistant.Notified, ExpiresAt: time.Now().Add(time.Hour)},
			Version: 1, EvidenceMessageID: evidenceMessageID, WorkID: workIDs["waiting for a question"],
		})
		st.Assistant.Notices = append(st.Assistant.Notices, assistant.Notice{ID: reminderID, ItemID: reminderItemID, Version: 1, System: "pending"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, backupSequence := store.Snapshot()
	backup := filepath.Join(t.TempDir(), "backup.sqlite")
	db, err := sql.Open("sqlite", filepath.Join(dir, "yobo.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec("VACUUM INTO ?", backup)
	if closeErr := db.Close(); err != nil || closeErr != nil {
		t.Fatalf("backup: %v, close: %v", err, closeErr)
	}
	if err := store.Update("fixture.progressed", "", "", func(st *state.State) error {
		r := st.Run(ids["started since backup"])
		setRunState(st, r, "running", "worker", "", nil)
		r.StartState, r.AttemptEpoch, r.StartedAt = "intent_saved", state.ID(), state.Now()
		st.Run(ids["edited since backup"]).Goal = "different goal after backup"
		waiting := st.WorkItem(workIDs["waiting for a question"])
		for i := range st.Messages {
			if st.Messages[i].ID == questionID || st.Messages[i].ID == legacyQuestionID {
				st.Messages[i].Question.Answer = "Already answered before restore"
			}
		}
		previous := *st.Run(waiting.ActiveRunID)
		continued := continueWorkState(st, waiting, previous, state.ID(), "", "Use the chosen file")
		setRunState(st, st.Run(continued.ID), "completed", "worker", "File changed", nil)
		for i := range st.ConnectionRequests {
			if st.ConnectionRequests[i].ID == connectionRequestID {
				st.ConnectionRequests[i].Status = "selected"
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Update("fixture.later_event", "", "", func(st *state.State) error {
		st.Sync.Name = "updated before restore"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, verifiedThrough := store.Snapshot()
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := state.RestoreDatabase(dir, backup); err != nil {
		t.Fatal(err)
	}
	// Simulate the watermark written by a failed first startup transaction.
	watermarkPath := filepath.Join(dir, "host-watermark")
	body, err := os.ReadFile(watermarkPath)
	if err != nil {
		t.Fatal(err)
	}
	var watermark map[string]any
	if err := json.Unmarshal(body, &watermark); err != nil {
		t.Fatal(err)
	}
	watermark["Sequence"] = backupSequence + 1
	body, err = json.Marshal(watermark)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(watermarkPath, body, 0600); err != nil {
		t.Fatal(err)
	}
	store = open()
	before, _ := store.Snapshot()
	if before.Sync.RecoveryID == "" || before.RestoredQueueCount() != 1 || before.EnvironmentHold == "" {
		t.Fatalf("restore did not isolate the verified queue: recovery=%q queue=%d hold=%q", before.Sync.RecoveryID, before.RestoredQueueCount(), before.EnvironmentHold)
	}
	verified := before.Run(ids["queued locally"])
	if proof := verified.RecoveryDispatch; proof == nil || proof.DataEpoch != before.Sync.DataEpoch || proof.VerifiedThrough != verifiedThrough {
		t.Fatalf("original Run has no proof for the new epoch: %+v", verified)
	}
	for _, goal := range []string{"started since backup", "sent from a device", "edited since backup"} {
		r := before.Run(ids[goal])
		if r.Status != "interrupted" || !strings.Contains(r.Error, "Result needs review") || r.RecoveryDispatch != nil || before.WorkItem(workIDs[goal]).Status != "interrupted" {
			t.Fatalf("unverified work can still dispatch: %+v", r)
		}
	}
	for _, goal := range []string{"waiting for a question", "waiting for a connection"} {
		r, w := before.Run(ids[goal]), before.WorkItem(workIDs[goal])
		if r.Status != "completed" || w.Status != "interrupted" || w.RecoveryReviewID != before.Sync.RecoveryID || w.ConnectorPending != "" {
			t.Fatalf("restored continuation was not quarantined: run=%+v work=%+v", r, w)
		}
	}
	for _, id := range []string{questionID, legacyQuestionID} {
		found := false
		for _, m := range before.Messages {
			if m.ID == id && m.Question != nil {
				found = true
				if m.Question.Answer == "" || m.Question.Resolution != chat.QuestionRecovery {
					t.Fatalf("restored question can still be answered: %+v", m.Question)
				}
			}
		}
		if !found {
			t.Fatalf("restored question is missing: %s", id)
		}
	}
	if len(before.ConnectionRequests) != 1 || before.ConnectionRequests[0].Status != "expired" ||
		len(before.DingTalkOutbox) != 1 || before.DingTalkOutbox[0].ID != questionDeliveryID || before.DingTalkOutbox[0].State != "unknown" ||
		len(before.Deliveries) != 0 {
		t.Fatalf("restore reopened an outbound operation: requests=%+v outbox=%+v deliveries=%+v", before.ConnectionRequests, before.DingTalkOutbox, before.Deliveries)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store = open()
	ctx, cancel := context.WithCancel(t.Context())
	a := New(ctx, dir, store, nil, nil, eventtasks.Sources{})
	t.Cleanup(func() { cancel(); a.wg.Wait() })
	a.connectors = newConnectorService(a, &secrets.Vault{Store: secretstest.NewStore()})
	var calls atomic.Int32
	a.execute = func(_ context.Context, in engine.Input) (string, error) {
		calls.Add(1)
		if !strings.Contains(in.Prompt, "queued locally") {
			t.Errorf("unexpected Run dispatched: %q", in.Prompt)
		}
		return "restored result", nil
	}
	a.DispatchNext()
	if activeRunCount(a) != 0 || calls.Load() != 0 {
		t.Fatal("dispatch started before environment confirmation")
	}
	for _, recoveryID := range []string{"", "stale"} {
		if err := a.ClearEnvironmentHold(true, recoveryID); err == nil {
			t.Fatal("confirmation without current recovery identity cleared the hold")
		}
	}
	a.TickRoutines(time.Now())
	duringHold, _ := store.Snapshot()
	if len(duringHold.Occurrences) != 0 || routine(&duringHold, routineID).NextAt != past {
		t.Fatalf("the scheduler consumed a restored occurrence before confirmation: %+v", duringHold.Occurrences)
	}
	confirmedAt := time.Now()
	if err := a.ClearEnvironmentHold(true, before.Sync.RecoveryID); err != nil {
		t.Fatal(err)
	}
	a.TickRoutines(time.Now())
	resumed, _ := store.Snapshot()
	plan, held, paused := routine(&resumed, routineID), routine(&resumed, heldRoutineID), routine(&resumed, pausedRoutineID)
	if len(resumed.Occurrences) != 0 || !instant(plan.NextAt).After(confirmedAt) || plan.HoldReason != "" ||
		held.HoldReason != "Review the previous action." || !instant(held.NextAt).After(confirmedAt) || paused.Enabled || paused.NextAt != "" {
		t.Fatalf("recovery did not reconcile future Routine scheduling: plan=%+v held=%+v paused=%+v occurrences=%+v", plan, held, paused, resumed.Occurrences)
	}
	if !resumed.AssistantNoticeCurrent(reminderID, time.Now()) || resumed.Assistant.Notice(reminderID).System != "unknown" {
		t.Fatal("reminder should be readable and its old delivery should remain quarantined")
	}
	if _, err := a.SendMessage(conversationID, chat.SendMessageInput{RequestID: state.ID(), Text: "Continue old work", Workdir: workdir, ReminderID: reminderID}); err == nil || err.Error() != work.RecoveryReviewMessage {
		t.Fatalf("continued restored Work through an old reminder: %v", err)
	}
	if err := a.SelectPendingQuestion(questionID); err == nil {
		t.Fatal("selected a restored Work question")
	}
	if _, err := a.SendMessage(conversationID, chat.SendMessageInput{RequestID: state.ID(), Text: "Answer the old question", Workdir: workdir, QuestionID: legacyQuestionID}); err == nil {
		t.Fatal("answered a restored standalone question")
	}
	for _, attempt := range []struct {
		goal       string
		questionID string
		retry      bool
	}{
		{goal: "waiting for a question", questionID: questionID},
		{goal: "waiting for a connection", retry: true},
		{goal: "started since backup", retry: true},
	} {
		if _, err := a.ContinueWork(workIDs[attempt.goal], work.Input{RequestID: state.ID(), QuestionID: attempt.questionID, Text: "Continue"}, attempt.retry); err == nil || !strings.Contains(err.Error(), "Result needs review") {
			t.Fatalf("restored Work was eligible for another attempt: %s, %v", attempt.goal, err)
		}
	}
	a.DispatchNext()
	w := waitWork(t, a, workIDs["queued locally"], "completed")
	a.wg.Wait()
	a.DispatchNext()
	a.wg.Wait()
	after, _ := store.Snapshot()
	r := after.Run(verified.ID)
	if calls.Load() != 1 || w.ActiveRunID != verified.ID || len(w.RunIDs) != 1 || r.RequestID != verified.RequestID ||
		r.AttemptEpoch == "" || r.RecoveryDispatch == nil || after.RestoredQueueCount() != 0 || len(after.Runs) != len(resumed.Runs) {
		t.Fatalf("dispatch did not preserve the original IDs and run once: calls=%d work=%+v run=%+v", calls.Load(), w, r)
	}
}
