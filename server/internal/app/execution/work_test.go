package execution

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"
	"yobo/server/internal/secrets/secretstest"

	"yobo/server/internal/engine"
	"yobo/server/internal/secrets"
)

func workApp(t *testing.T) *Service {
	t.Helper()
	dir := t.TempDir()
	s, e := OpenStore(dir, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	a := &Service{store: s, dataDir: dir, ctx: ctx, active: map[string]context.CancelFunc{}, wake: make(chan struct{}, 1)}
	a.connectors = newConnectorService(a, &secrets.Vault{Store: secretstest.NewStore()})
	t.Cleanup(func() { cancel(); a.Wait(); s.Close() })
	return a
}
func activeRunCount(a *Service) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.active)
}
func waitWork(t *testing.T, a *Service, id, status string) WorkItem {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	return waitWorkContext(t, ctx, a, id, status)
}
func waitWorkContext(t *testing.T, ctx context.Context, a *Service, id, status string) WorkItem {
	t.Helper()
	for ctx.Err() == nil {
		st, _ := a.store.Snapshot()
		w := st.WorkItem(id)
		if w != nil && w.Status == status {
			return *w
		}
		time.Sleep(time.Millisecond)
	}
	st, _ := a.store.Snapshot()
	t.Fatalf("work %s did not reach %s: %+v", id, status, st.WorkItem(id))
	return WorkItem{}
}

func TestDispatchDoesNotQueueOtherBotsBehindRoutine(t *testing.T) {
	a := workApp(t)
	routine := saveTestRoutine(t, a)
	background := controlTestRoutine(t, a, routine, "run")
	st, _ := a.store.Snapshot()
	c := st.Conversations[0]
	started := make(chan string, 2)
	a.execute = func(ctx context.Context, in engineInput) (string, error) {
		started <- in.Prompt
		<-ctx.Done()
		return "", ctx.Err()
	}
	a.DispatchNext()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("routine did not start")
	}
	chat := Run{ID: ID(), BotID: "another-bot", ConversationID: "another-conversation", Workdir: c.Workdir, Status: "queued", Phase: "router", Goal: "independent chat"}
	if err := a.store.Update("fixture", "", "", func(st *State) error {
		st.Bots = append(st.Bots, Bot{ID: chat.BotID, Name: "Another bot"})
		st.Conversations = append(st.Conversations, Conversation{ID: chat.ConversationID, BotID: chat.BotID, Workdir: c.Workdir})
		st.Runs = append(st.Runs, chat)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	a.DispatchNext()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("another Bot's chat stayed queued while the routine was running")
	}
	st, _ = a.store.Snapshot()
	if st.WorkItem(background.WorkItemID).Status != "active" || st.Run(chat.ID).Status != "running" {
		t.Fatal("both Bots should be running independently")
	}
}
func TestDurableDispatchOutlivesRouterAndPostsOnce(t *testing.T) {
	a := workApp(t)
	st, _ := a.store.Snapshot()
	c := st.Conversations[0]
	parent := Run{ID: ID(), RequestID: ID(), BotID: c.BotID, ConversationID: c.ID, Workdir: c.Workdir, Status: "queued", Phase: "router", Source: "user", StartState: "not_started"}
	if e := a.store.Update("fixture", "", "", func(st *State) error { st.Runs = append(st.Runs, parent); return nil }); e != nil {
		t.Fatal(e)
	}
	var calls atomic.Int32
	a.execute = func(ctx context.Context, in engineInput) (string, error) {
		if calls.Add(1) == 1 {
			_, e := in.Call(ctx, "start_work", json.RawMessage(`{"goal":"independent work","input":"explicit input","expected":"result"}`))
			return "accepted", e
		}
		return "CONFIRMED_RESULT", nil
	}
	parentCtx, stopParent := context.WithCancel(a.ctx)
	a.process(parentCtx, parent)
	stopParent()
	st, _ = a.store.Snapshot()
	if len(st.WorkItems) != 1 || st.WorkItems[0].Status != "queued" || st.Run(parent.ID).Phase != "dispatched" {
		t.Fatal("dispatch remained synchronous", st.WorkItems)
	}
	w := st.WorkItems[0]
	a.DispatchNext()
	waitWork(t, a, w.ID, "completed")
	a.wg.Wait()
	a.flushDeliveries()
	a.flushDeliveries()
	st, _ = a.store.Snapshot()
	if calls.Load() != 2 || len(st.Deliveries) != 1 || st.Deliveries[0].State != "posted" {
		t.Fatal("execution/delivery duplicated", calls.Load(), st.Deliveries)
	}
	count := 0
	for _, m := range st.Messages {
		if m.Text == "CONFIRMED_RESULT" {
			count++
		}
	}
	if count != 1 {
		t.Fatal("result was not posted exactly once", count)
	}
}
func TestIndependentWorkerCancellationWaitsForExecutor(t *testing.T) {
	a := workApp(t)
	st, _ := a.store.Snapshot()
	c := st.Conversations[0]
	r := Run{ID: ID(), ParentID: "finished-router", BotID: c.BotID, ConversationID: c.ID, Workdir: c.Workdir, Status: "queued", Phase: "worker"}
	a.store.Update("fixture", "", "", func(st *State) error {
		attachWork(st, &r, "message", "request")
		st.Runs = append(st.Runs, r)
		return nil
	})
	started, release := make(chan struct{}), make(chan struct{})
	a.execute = func(ctx context.Context, in engineInput) (string, error) {
		close(started)
		<-ctx.Done()
		<-release
		return "late", ctx.Err()
	}
	a.DispatchNext()
	<-started
	if e := a.Cancel(r.ID); e != nil {
		t.Fatal(e)
	}
	waitWork(t, a, r.WorkItemID, "cancelling")
	if activeRunCount(a) != 1 {
		t.Fatal("released before executor acknowledged stop")
	}
	close(release)
	waitWork(t, a, r.WorkItemID, "cancelled")
	a.wg.Wait()
	if activeRunCount(a) != 0 {
		t.Fatal("slot leaked")
	}
	a.status(r.ID, "completed", "done", "late", nil)
	st, _ = a.store.Snapshot()
	if st.WorkItem(r.WorkItemID).Status != "cancelled" {
		t.Fatal("late result revived work")
	}
}
func TestRecoverySeparatesQueuedUnknownAndDelivery(t *testing.T) {
	dir := t.TempDir()
	s, e := OpenStore(dir, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	ids := map[string]string{}
	s.Update("fixture", "", "", func(st *State) error {
		for _, phase := range []string{"not_started", "intent_saved", "acknowledged", "ended"} {
			r := Run{ID: ID(), Status: "queued", Phase: "worker"}
			attachWork(st, &r, "message", phase)
			r.StartState = phase
			if phase != "not_started" {
				r.Status = "running"
			}
			if phase == "ended" {
				r.Status = "completed"
				r.Result = "saved"
				syncWork(st, &r)
			}
			st.Runs = append(st.Runs, r)
			ids[phase] = r.ID
		}
		return nil
	})
	s.Close()
	s, e = OpenStore(dir, dir)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	st, _ := s.Snapshot()
	if st.Run(ids["not_started"]).Status != "queued" {
		t.Fatal("safe queue lost")
	}
	for _, phase := range []string{"intent_saved", "acknowledged"} {
		if st.Run(ids[phase]).Status != "interrupted" {
			t.Fatal("unknown execution replayed")
		}
	}
	if st.EnvironmentHold == "" || st.Run(ids["ended"]).Status != "completed" {
		t.Fatal("recovery state incorrect")
	}
	if len(st.Deliveries) != 3 {
		t.Fatal("results not durably pending", st.Deliveries)
	}
}
func TestSameBotKeepsSlotUntilExecutorAcknowledgesCancellation(t *testing.T) {
	a := workApp(t)
	st, _ := a.store.Snapshot()
	c := st.Conversations[0]
	first := Run{ID: ID(), BotID: c.BotID, Status: "queued", Phase: "router", ConversationID: c.ID, Workdir: c.Workdir}
	second := first
	second.ID = ID()
	a.store.Update("fixture", "", "", func(st *State) error { st.Runs = append(st.Runs, first, second); return nil })
	started, stopping, release := make(chan struct{}), make(chan struct{}), make(chan struct{}, 1)
	t.Cleanup(func() { close(release) })
	var calls atomic.Int32
	a.execute = func(ctx context.Context, in engineInput) (string, error) {
		if calls.Add(1) == 1 {
			close(started)
			<-ctx.Done()
			close(stopping)
			<-release
		}
		return "", nil
	}
	a.DispatchNext()
	<-started
	a.DispatchNext()
	st, _ = a.store.Snapshot()
	if st.Run(second.ID).Status != "queued" || activeRunCount(a) != 1 {
		t.Fatal("same Bot ran two calls at once")
	}
	if err := a.Cancel(first.ID); err != nil {
		t.Fatal(err)
	}
	<-stopping
	a.DispatchNext()
	if calls.Load() != 1 {
		t.Fatal("same Bot started before cancellation was acknowledged")
	}
	release <- struct{}{}
	a.wg.Wait()
	a.DispatchNext()
	a.wg.Wait()
	st, _ = a.store.Snapshot()
	if calls.Load() != 2 || st.Run(second.ID).Status != "completed" {
		t.Fatal("same Bot's queued call did not resume")
	}
}

func TestUnknownNativeStopHoldsAllDispatch(t *testing.T) {
	a := workApp(t)
	r := saveTestRoutine(t, a)
	out := controlTestRoutine(t, a, r, "run")
	a.execute = func(ctx context.Context, in engineInput) (string, error) { return "", engine.ErrExecutionUnknown }
	a.DispatchNext()
	waitWork(t, a, out.WorkItemID, "interrupted")
	a.wg.Wait()
	st, _ := a.store.Snapshot()
	if st.EnvironmentHold == "" || routine(&st, r.ID).HoldReason == "" {
		t.Fatal("unknown native stop released the environment")
	}
	if e := a.ClearEnvironmentHold(false, ""); e == nil {
		t.Fatal("unchecked environment resumed")
	}
	if e := a.ClearEnvironmentHold(true, ""); e != nil {
		t.Fatal(e)
	}
	st, _ = a.store.Snapshot()
	if !routine(&st, r.ID).Enabled {
		t.Fatal("system hold changed user-enabled state")
	}
}
func TestLegacyWriterCannotDiscardNewState(t *testing.T) {
	a := workApp(t)
	saveTestRoutine(t, a)
	if _, e := testSQLite(t, a.dataDir).Exec(`UPDATE state SET body='{"bots":[],"runs":[]}' WHERE id=1`); e == nil {
		t.Fatal("old service could discard Routine state")
	}
	st, _ := a.store.Snapshot()
	if len(st.Routines) != 1 {
		t.Fatal("state lost")
	}
}
func TestQuestionQueueExpirationAndDeadlineDoesNotReset(t *testing.T) {
	a := workApp(t)
	r := saveTestRoutine(t, a)
	first := controlTestRoutine(t, a, r, "run")
	r2 := saveTestRoutine(t, a)
	second := controlTestRoutine(t, a, r2, "run")
	a.execute = func(ctx context.Context, in engineInput) (string, error) {
		_, e := in.Call(ctx, "report_work", json.RawMessage(`{"outcome":"needs_input","summary":"Ready","question":"Choose","artifactIds":[],"evidenceRefs":[]}`))
		return "", e
	}
	a.DispatchNext()
	one := waitWork(t, a, first.WorkItemID, "waiting_input")
	a.wg.Wait()
	a.DispatchNext()
	two := waitWork(t, a, second.WorkItemID, "waiting_input")
	a.wg.Wait()
	st, _ := a.store.Snapshot()
	presented := 0
	for _, m := range st.Messages {
		if m.Question != nil && m.Question.Answer == "" && m.Question.PresentedAt != "" {
			presented++
		}
	}
	if presented != 1 {
		t.Fatal("multiple answer targets", presented)
	}
	if e := a.SelectQuestion(two.ID, two.QuestionID); e != nil {
		t.Fatal(e)
	}
	st, _ = a.store.Snapshot()
	deadline := st.WorkItem(two.ID).InputDeadline
	a.SelectQuestion(one.ID, one.QuestionID)
	a.SelectQuestion(two.ID, two.QuestionID)
	st, _ = a.store.Snapshot()
	if st.WorkItem(two.ID).InputDeadline != deadline {
		t.Fatal("selection reset input deadline")
	}
	a.SuperviseWork(instant(deadline).Add(time.Second))
	st, _ = a.store.Snapshot()
	if st.WorkItem(two.ID).Status != "failed" {
		t.Fatal("input did not expire")
	}
}
func TestQueueExpiryWorksWhileEnvironmentHeld(t *testing.T) {
	a := workApp(t)
	r := saveTestRoutine(t, a)
	out := controlTestRoutine(t, a, r, "run")
	a.store.Update("fixture", "", "", func(st *State) error { st.EnvironmentHold = "check"; return nil })
	a.SuperviseWork(time.Now().Add(13 * time.Hour))
	st, _ := a.store.Snapshot()
	if st.WorkItem(out.WorkItemID).Status != "missed" {
		t.Fatal("held queue did not expire")
	}
}

func TestApprovalExpiryStopsTheActualAttemptBeforeReleasingSlot(t *testing.T) {
	a := workApp(t)
	if err := a.store.Update("test.approval", "", "", func(st *State) error {
		st.Bots[0].ApprovalMode = "ask"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	r := saveTestRoutine(t, a)
	out := controlTestRoutine(t, a, r, "run")
	stopped, release := make(chan struct{}), make(chan struct{})
	a.execute = func(ctx context.Context, in engineInput) (string, error) {
		_ = in.Approve(ctx, "native:test", json.RawMessage(`{}`))
		<-ctx.Done()
		close(stopped)
		<-release
		return "late success", nil
	}
	a.DispatchNext()
	waitWork(t, a, out.WorkItemID, "waiting_approval")
	var p Approval
	a.store.Update("test.expire", "", "", func(st *State) error {
		st.Approvals[0].Expires = stamp(time.Now().Add(-time.Second))
		p = st.Approvals[0]
		return nil
	})
	if e := a.Resolve(p.ID, p.Digest, "approved"); e == nil {
		t.Fatal("expired approval accepted")
	}
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("expired attempt was not stopped")
	}
	if activeRunCount(a) != 1 {
		t.Fatal("released slot before native stop acknowledgement")
	}
	close(release)
	waitWork(t, a, out.WorkItemID, "failed")
	a.wg.Wait()
	if activeRunCount(a) != 0 {
		t.Fatal("slot not released after stop")
	}
}
func TestInvalidFinalReportCannotReuseEarlierQuietReport(t *testing.T) {
	a := workApp(t)
	r := saveTestRoutine(t, a)
	a.store.Update("test.policy", "", "", func(st *State) error { routine(st, r.ID).DeliveryPolicy = "on_change"; return nil })
	out := controlTestRoutine(t, a, r, "run")
	a.execute = func(ctx context.Context, in engineInput) (string, error) {
		_, e := in.Call(ctx, "report_work", json.RawMessage(`{"outcome":"no_change","summary":"No change","artifactIds":[],"evidenceRefs":[],"question":""}`))
		if e != nil {
			return "", e
		}
		_, e = in.Call(ctx, "report_work", json.RawMessage(`{"outcome":"invalid"}`))
		if e == nil {
			t.Error("invalid report accepted")
		}
		return "Partial output retained", nil
	}
	a.DispatchNext()
	waitWork(t, a, out.WorkItemID, "failed")
	a.wg.Wait()
	a.flushDeliveries()
	st, _ := a.store.Snapshot()
	if st.Deliveries[0].State != "posted" || st.WorkItem(out.WorkItemID).Result != "Partial output retained" {
		t.Fatal("invalid report hidden or output lost")
	}
}
