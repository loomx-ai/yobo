package execution

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"yobo/server/internal/app/dingtalkchannel"
)

func (a *Service) SaveRoutine(p SaveRoutineInput) (RoutineCommandResult, error) {
	return a.saveRoutine(p, "")
}

func saveTestRoutine(t *testing.T, a *Service) Routine {
	t.Helper()
	st, _ := a.store.Snapshot()
	c := st.Conversations[0]
	out, e := a.SaveRoutine(SaveRoutineInput{RequestID: ID(), BotID: c.BotID, Name: "Repository check", Instructions: "Review TODOs", Schedule: RoutineSchedule{Kind: "interval", TimeZone: "Asia/Shanghai", AnchorAt: stamp(time.Now().Add(time.Hour)), EveryMinutes: 60}, Workdir: c.Workdir, Enabled: true})
	if e != nil {
		t.Fatal(e)
	}
	return out.Routine
}
func controlTestRoutine(t *testing.T, a *Service, r Routine, action string) RoutineCommandResult {
	t.Helper()
	out, e := a.ControlRoutine(r.ID, RoutineControlInput{RequestID: ID(), ExpectedVersion: r.StateVersion, Action: action})
	if e != nil {
		t.Fatal(e)
	}
	return out
}
func TestRoutineOutputFailureOnlyAffectsThisOccurrence(t *testing.T) {
	a := workApp(t)
	r := saveTestRoutine(t, a)
	a.TickRoutines(instant(r.NextAt))
	st, _ := a.store.Snapshot()
	workID := st.WorkItems[0].ID
	a.execute = func(context.Context, engineInput) (string, error) { return "", nil }
	a.DispatchNext()
	a.Wait()
	st, _ = a.store.Snapshot()
	next := routine(&st, r.ID).NextAt
	if st.WorkItem(workID).Status != "failed" || routine(&st, r.ID).HoldReason != "" || st.Deliveries[0].NextAt != next {
		t.Fatal("empty reply blocked subsequent executions")
	}
	const table = "| Project | Stars |\n|---|---|\n| demo | 42 |"
	a.TickRoutines(instant(next))
	a.execute = func(context.Context, engineInput) (string, error) { return table, nil }
	a.DispatchNext()
	a.Wait()
	a.flushDeliveries()
	st, _ = a.store.Snapshot()
	if len(st.WorkItems) != 2 || st.WorkItems[1].Status != "completed" || st.Deliveries[1].Text != table {
		t.Fatal("next occurrence did not deliver its full result")
	}
}

func TestRepeatedRoutineFailureAndQuietRecovery(t *testing.T) {
	a := workApp(t)
	r := saveTestRoutine(t, a)
	st, _ := a.store.Snapshot()
	w := WorkItem{ID: "w", Source: "routine", RoutineID: r.ID, Status: "failed", Error: "no output", DeliveryPolicy: "on_change", ActiveRunID: "run"}
	st.WorkItems = append(st.WorkItems, w)
	first := newWorkDelivery(&st, &w)
	st.Deliveries = append(st.Deliveries, first)
	repeat := newWorkDelivery(&st, &w)
	if first.Quiet || !repeat.Quiet {
		t.Fatal("did not notify once per failure")
	}
	st.Deliveries = append(st.Deliveries, repeat)
	w.Status, w.Error = "completed", ""
	st.Runs = append(st.Runs, Run{ID: "run", Report: &WorkReport{Outcome: "no_change", Summary: "No changes"}})
	recovered := newWorkDelivery(&st, &w)
	st.Deliveries = append(st.Deliveries, recovered)
	if recovered.Quiet || !recovered.Recovered || !newWorkDelivery(&st, &w).Quiet {
		t.Fatal("expected just one recovery notification")
	}
}

func TestOnChangeRoutineDeliveries(t *testing.T) {
	a := workApp(t)
	r := saveTestRoutine(t, a)
	if err := a.store.Update("fixture", "", "", func(st *State) error {
		routine(st, r.ID).DeliveryPolicy = "on_change"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		outcome, summary, reply, want string
	}{
		{"no_change", "Nothing new", "", "quiet"},
		{"result", "Nothing new", "Nothing new", "quiet"},
		{"", "", "Nothing new", "quiet"},
		{"result", "Current value", "Value: 1", "posted"},
		{"result", "Current value", "Value: 2", "posted"},
		{"", "", "  Value: 2\n", "quiet"},
		{"", "", "Value: 1", "posted"},
	} {
		st, _ := a.store.Snapshot()
		a.TickRoutines(instant(routine(&st, r.ID).NextAt))
		a.execute = func(ctx context.Context, in engineInput) (string, error) {
			if !strings.Contains(in.Instructions, "outcome=no_change") {
				t.Error("worker missing on_change reporting instructions")
			}
			if step.outcome == "" {
				return step.reply, nil
			}
			raw, err := json.Marshal(WorkReport{Outcome: step.outcome, Summary: step.summary})
			if err != nil {
				return "", err
			}
			_, err = in.Call(ctx, "report_work", raw)
			return step.reply, err
		}
		a.DispatchNext()
		a.Wait()
		a.flushDeliveries()
		next, _ := a.store.Snapshot()
		if len(next.Deliveries) != len(st.Deliveries)+1 {
			t.Fatal("missing delivery")
		}
		d := next.Deliveries[len(st.Deliveries)]
		posted := step.want == "posted"
		if d.State != step.want || d.Quiet == posted || (d.MessageID != "") != posted || (len(next.Messages) > len(st.Messages)) != posted {
			t.Errorf("outcome=%q reply=%q: want %s, got %+v", step.outcome, step.reply, step.want, d)
		}
		next.Run(d.RunID).DingTalkNotify = "test-destination"
		dingtalkchannel.CollectReplies(&next, time.Now())
		if (len(next.DingTalkOutbox) == 1) != posted {
			t.Errorf("expected DingTalk to follow %s, got %+v", step.want, next.DingTalkOutbox)
		}
	}
}

func TestOnChangeRoutineDeliveryScope(t *testing.T) {
	w := WorkItem{ID: "current", Source: "routine", RoutineID: "watch", Revision: 2, DeliveryPolicy: "on_change",
		ConversationID: "conversation", ActiveRunID: "run", RunIDs: []string{"run"}, Status: "completed", Result: "Stable"}
	prev := w
	prev.ID, prev.Result = "previous", "Changed after the delivery was saved"
	other := WorkItem{ID: "other", Source: "routine", RoutineID: "another-watch"}
	for _, tc := range []struct {
		name  string
		edit  func(*State, *WorkItem)
		quiet bool
	}{
		{"interleaved task", nil, true},
		{"shutdown between observations", func(st *State, _ *WorkItem) {
			stopped := prev
			stopped.ID, stopped.Status = "stopped", "cancelled"
			st.WorkItems = append(st.WorkItems, stopped)
			st.Deliveries = append(st.Deliveries, Delivery{WorkItemID: stopped.ID, Destination: w.ConversationID,
				State: "quiet", WorkStatus: "cancelled", Quiet: true})
		}, true},
		{"pending delivery", func(st *State, _ *WorkItem) { st.Deliveries[0].State = "pending" }, true},
		{"different task", func(st *State, _ *WorkItem) { st.WorkItems[0].RoutineID = "other" }, false},
		{"different conversation", func(_ *State, w *WorkItem) { w.ConversationID = "other" }, false},
		{"line endings", func(st *State, w *WorkItem) {
			st.Deliveries[0].Text, w.Result = "Status\r\nStable", "Status\nStable"
		}, true},
		{"new definition", func(_ *State, w *WorkItem) { w.Revision++ }, false},
		{"always", func(_ *State, w *WorkItem) { w.DeliveryPolicy = "always" }, false},
		{"delivery failed", func(st *State, _ *WorkItem) { st.Deliveries[0].State = "failed" }, false},
		{"execution failed", func(st *State, _ *WorkItem) { st.Deliveries[0].WorkStatus = "failed" }, false},
		{"new artifact", func(st *State, _ *WorkItem) {
			st.Files = []StoredFile{{File: File{ID: "new", Kind: "artifact", RunID: "run"}}}
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := State{WorkItems: []WorkItem{prev, other}, Deliveries: []Delivery{
				{WorkItemID: prev.ID, Destination: w.ConversationID, State: "posted", WorkStatus: "completed", Text: "Stable"},
				{WorkItemID: other.ID, Destination: w.ConversationID, State: "posted", WorkStatus: "completed", Text: "Other"},
			}}
			current := w
			if tc.edit != nil {
				tc.edit(&st, &current)
			}
			if d := newWorkDelivery(&st, &current); d.Quiet != tc.quiet {
				t.Fatalf("want quiet=%v, got %+v", tc.quiet, d)
			}
		})
	}
}

func TestRecoverConfirmedLegacyOutputHold(t *testing.T) {
	a := workApp(t)
	r := saveTestRoutine(t, a)
	cmd := controlTestRoutine(t, a, r, "run")
	st, _ := a.store.Snapshot()
	w := st.WorkItem(cmd.WorkItemID)
	run := st.Run(w.ActiveRunID)
	const reason = "Codex did not return the requested structured final answer."
	w.Status, w.Error = "failed", reason
	run.Status, run.StartState, run.Phase, run.Engine, run.Error = "failed", "ended", "worker", "codex", reason
	rr := routine(&st, r.ID)
	rr.HoldReason = "The last execution requires attention. " + reason
	now := instant(rr.NextAt).Add(24 * time.Hour)
	rr.Enabled = false
	recoverOutputHolds(&st, "", now)
	if rr.HoldReason == "" {
		t.Fatal("released a manual pause")
	}
	rr.Enabled = true
	run.StartState = "acknowledged"
	recoverOutputHolds(&st, "", now)
	if rr.HoldReason == "" {
		t.Fatal("released an unconfirmed run")
	}
	run.StartState = "ended"
	recoverOutputHolds(&st, "", now)
	if rr.HoldReason != "" || !instant(rr.NextAt).After(now) || run.Status != "failed" {
		t.Fatal("legacy output hold did not resume from the next future occurrence")
	}
}

func TestRoutineTransactionalCoalesceOverlapAndReplay(t *testing.T) {
	a := workApp(t)
	r := saveTestRoutine(t, a)
	at := instant(r.NextAt).Add(8*time.Hour + time.Minute)
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); a.TickRoutines(at) }()
	}
	wg.Wait()
	st, _ := a.store.Snapshot()
	if len(st.WorkItems) != 1 || len(st.Occurrences) != 1 {
		t.Fatal("duplicate tick", st.Occurrences)
	}
	o := st.Occurrences[0]
	if o.CoalescedFrom != r.NextAt || o.ScheduledFor != stamp(instant(r.NextAt).Add(8*time.Hour)) {
		t.Fatal("wrong coalesced range", o)
	}
	rr := *routine(&st, r.ID)
	next := rr.NextAt
	a.TickRoutines(instant(next))
	st, _ = a.store.Snapshot()
	if len(st.WorkItems) != 1 || st.Occurrences[1].Reason != "overlap" {
		t.Fatal("overlapping work accepted")
	}
	p := RoutineControlInput{RequestID: "manual-key", ExpectedVersion: routine(&st, r.ID).StateVersion, Action: "run"}
	one, e := a.ControlRoutine(r.ID, p)
	if e != nil {
		t.Fatal(e)
	}
	two, e := a.ControlRoutine(r.ID, p)
	if e != nil || one.WorkItemID != two.WorkItemID || one.Routine.StateVersion != two.Routine.StateVersion {
		t.Fatal("receipt replay changed", e)
	}
	p.Action = "pause"
	if _, e = a.ControlRoutine(r.ID, p); e == nil {
		t.Fatal("request ID conflict accepted")
	}
	if _, e = a.ControlRoutine(r.ID, RoutineControlInput{RequestID: ID(), ExpectedVersion: 0, Action: "pause"}); e == nil {
		t.Fatal("stale write accepted")
	} else {
		var conflict *VersionConflict
		if !errors.As(e, &conflict) {
			t.Fatal(e)
		}
	}
}
func TestRoutineSnapshotsPrivacyVersionsAndPause(t *testing.T) {
	a := workApp(t)
	r := saveTestRoutine(t, a)
	a.store.Update("fixture", "", "", func(st *State) error {
		st.Messages = append(st.Messages, Message{ID: ID(), ConversationID: r.ConversationID, Role: "user", Text: "SECRET_PRIVATE_CHAT", Files: []string{"private-history-file"}})
		return nil
	})
	manual := controlTestRoutine(t, a, r, "run")
	st, _ := a.store.Snapshot()
	w := st.WorkItem(manual.WorkItemID)
	run1 := *st.Run(w.ActiveRunID)
	if len(run1.Files) != 0 || contains(run1.Input, "SECRET_PRIVATE_CHAT") || run1.Source != "routine" || run1.NativeIDs == nil {
		t.Fatal("routine inherited private history", run1)
	}
	p := SaveRoutineInput{RequestID: ID(), ID: r.ID, BotID: r.BotID, ExpectedVersion: manual.Routine.StateVersion, Name: "Renamed", Instructions: r.Instructions, Schedule: r.Schedule, Workdir: r.Workdir, Enabled: true, InputRefs: []string{}, DeliveryPolicy: "always"}
	out, e := a.SaveRoutine(p)
	if e != nil {
		t.Fatal(e)
	}
	if out.Routine.Revision != r.Revision || out.Routine.ScheduleRevision != r.ScheduleRevision || out.Routine.NextAt != r.NextAt {
		t.Fatal("rename changed schedule", out)
	}
	st, _ = a.store.Snapshot()
	if st.WorkItem(w.ID).RoutineName != r.Name || st.WorkItem(w.ID).Status != "queued" {
		t.Fatal("rename changed old snapshot")
	}
	paused := controlTestRoutine(t, a, out.Routine, "pause")
	st, _ = a.store.Snapshot()
	if st.WorkItem(w.ID).Status != "cancelled" || paused.Routine.NextAt != "" {
		t.Fatal("pause did not retire queue")
	}
	if cancelled := st.Run(run1.ID); cancelled.Status != "cancelled" ||
		cancelled.StartState != "ended" || cancelled.FinishedAt == "" || cancelled.FinishedAt != cancelled.Updated {
		t.Fatalf("pause did not finish queued Run: %+v", cancelled)
	}
	manual = controlTestRoutine(t, a, paused.Routine, "run")
	if manual.Routine.Enabled || manual.Routine.NextAt != "" {
		t.Fatal("manual run enabled paused plan")
	}
}
func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
func TestRoutineMissingInputHoldAndMissedOnce(t *testing.T) {
	a := workApp(t)
	r := saveTestRoutine(t, a)
	os.Remove(r.Workdir)
	a.TickRoutines(instant(r.NextAt))
	st, _ := a.store.Snapshot()
	if len(st.WorkItems) != 0 || routine(&st, r.ID).HoldReason == "" || st.Occurrences[0].Disposition != "skipped" {
		t.Fatal("missing directory did not hold")
	}
	if err := os.MkdirAll(r.Workdir, 0700); err != nil {
		t.Fatal(err)
	}
	a.TickRoutines(instant(routine(&st, r.ID).NextAt))
	st2, _ := a.store.Snapshot()
	if routine(&st2, r.ID).HoldReason != "" || len(st2.WorkItems) != 1 {
		t.Fatal("restored directory did not release its dependency hold")
	}
	c := st2.Conversations[0]
	c.Workdir = t.TempDir()
	out, e := a.SaveRoutine(SaveRoutineInput{RequestID: ID(), BotID: c.BotID, Name: "Once", Instructions: "Check", Workdir: c.Workdir, Schedule: RoutineSchedule{Kind: "once", TimeZone: "UTC", OnceAt: stamp(time.Now().Add(time.Hour))}, Enabled: true})
	if e != nil {
		t.Fatal(e)
	}
	a.TickRoutines(instant(out.Routine.NextAt).Add(13 * time.Hour))
	st, _ = a.store.Snapshot()
	last := st.Occurrences[len(st.Occurrences)-1]
	if last.Disposition != "missed" || routine(&st, out.Routine.ID).NextAt != "" {
		t.Fatal("expired once was executed", last)
	}
}
func TestRoutineReportsQuestionsAndExplicitContinuation(t *testing.T) {
	a := workApp(t)
	r := saveTestRoutine(t, a)
	out := controlTestRoutine(t, a, r, "run")
	var calls atomic.Int32
	a.execute = func(ctx context.Context, in engineInput) (string, error) {
		if calls.Add(1) == 1 {
			_, e := in.Call(ctx, "report_work", json.RawMessage(`{"outcome":"needs_input","summary":"Read the repository","artifactIds":[],"evidenceRefs":[],"question":"Which branch?"}`))
			return "waiting", e
		}
		return "done", nil
	}
	a.DispatchNext()
	w := waitWork(t, a, out.WorkItemID, "waiting_input")
	a.wg.Wait()
	if w.QuestionID == "" {
		t.Fatal("question missing")
	}
	reply := onboardingPost(a, "/v1/conversations/"+r.ConversationID+"/messages", `{"requestId":"ordinary-chat","text":"hello"}`)
	if reply.Code != 200 {
		t.Fatal(reply.Body)
	}
	st, _ := a.store.Snapshot()
	if st.WorkItem(w.ID).Status != "waiting_input" {
		t.Fatal("ordinary chat answered background question")
	}
	p := WorkInput{RequestID: "answer-work", QuestionID: w.QuestionID, Text: "main"}
	next, e := a.ContinueWork(w.ID, p, false)
	if e != nil {
		t.Fatal(e)
	}
	again, e := a.ContinueWork(w.ID, p, false)
	if e != nil || again.ID != next.ID {
		t.Fatal("duplicate continuation", e)
	}
	if next.RetryOf != w.ActiveRunID || next.WorkItemID != w.ID || next.StartState != "not_started" {
		t.Fatal("continuation lost identity")
	}
	st, _ = a.store.Snapshot()
	for _, v := range st.Runs {
		if v.RequestID == "ordinary-chat" {
			a.Cancel(v.ID)
		}
	}
	a.DispatchNext()
	waitWork(t, a, w.ID, "completed")
	a.wg.Wait()
	a.flushDeliveries()
	st, _ = a.store.Snapshot()
	if len(st.Deliveries) != 1 || st.Deliveries[0].State != "posted" {
		t.Fatal(st.Deliveries)
	}
}
func TestNoChangeCannotHideExecutorFailure(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "failure"}[fail], func(t *testing.T) {
			a := workApp(t)
			r := saveTestRoutine(t, a)
			a.store.Update("fixture", "", "", func(st *State) error { routine(st, r.ID).DeliveryPolicy = "on_change"; return nil })
			out := controlTestRoutine(t, a, r, "run")
			a.execute = func(ctx context.Context, in engineInput) (string, error) {
				_, e := in.Call(ctx, "report_work", json.RawMessage(`{"outcome":"no_change","summary":"No changes","artifactIds":[],"evidenceRefs":[],"question":""}`))
				if e != nil {
					return "", e
				}
				if fail {
					return "", errors.New("executor failed after report")
				}
				return "no changes", nil
			}
			a.DispatchNext()
			status := "completed"
			delivery := "quiet"
			if fail {
				status, delivery = "failed", "posted"
			}
			waitWork(t, a, out.WorkItemID, status)
			a.wg.Wait()
			a.flushDeliveries()
			st, _ := a.store.Snapshot()
			if st.Deliveries[0].State != delivery {
				t.Fatal("wrong delivery", st.Deliveries)
			}
		})
	}
}
func TestNaturalLanguageRoutineToolCallsRealCommands(t *testing.T) {
	a := workApp(t)
	st, _ := a.store.Snapshot()
	c := st.Conversations[0]
	r := Run{ID: ID(), RequestID: ID(), BotID: c.BotID, ConversationID: c.ID, Workdir: c.Workdir, Role: "router", Source: "user", Status: "queued", StartState: "not_started", Goal: "Create a daily repository check at 9 Shanghai time."}
	a.store.Update("fixture", "", "", func(st *State) error {
		st.Runs = append(st.Runs, r)
		st.Messages = append(st.Messages, Message{ID: ID(), ConversationID: c.ID, RunID: r.ID, Role: "user", Text: r.Goal})
		return nil
	})
	a.execute = func(ctx context.Context, in engineInput) (string, error) {
		found := false
		for _, spec := range in.Tools {
			if spec.Name == "routine_save" {
				found = true
			}
		}
		if !found {
			t.Error("routine management not exposed")
		}
		data, _ := json.Marshal(SaveRoutineInput{RequestID: "save-one", Name: "Daily", Instructions: "Check TODOs", Workdir: c.Workdir, Enabled: true, Schedule: RoutineSchedule{Kind: "calendar", TimeZone: "Asia/Shanghai", Time: "09:00", Weekdays: []int{1, 2, 3, 4, 5}}})
		return in.Call(ctx, "routine_save", data)
	}
	a.process(a.ctx, r)
	st, _ = a.store.Snapshot()
	if len(st.Routines) != 1 || !st.Routines[0].Enabled || len(st.RoutineReceipts) != 1 {
		t.Fatal("tool did not persist real plan")
	}
	if _, e := a.routineTool(Run{ID: r.ID, Role: "worker", Source: "routine"}, "routine_list", json.RawMessage(`{}`)); e == nil {
		t.Fatal("untrusted management source accepted")
	}
}

func TestChatManagesCurrentRoutineDefinitions(t *testing.T) {
	a := workApp(t)
	st, _ := a.store.Snapshot()
	c := st.Conversations[0]
	call := func(goal, tool string, args any) string {
		t.Helper()
		r := Run{ID: ID(), RequestID: ID(), BotID: c.BotID, ConversationID: c.ID, Role: "router", Source: "user", Status: "running"}
		if e := a.store.Update("fixture", "", "", func(st *State) error {
			st.Runs = append(st.Runs, r)
			st.Messages = append(st.Messages, Message{ID: ID(), ConversationID: c.ID, RunID: r.ID, Role: "user", Text: goal})
			return nil
		}); e != nil {
			t.Fatal(e)
		}
		raw, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		reply, err := a.routineTool(r, tool, raw)
		if err != nil {
			t.Fatal(err)
		}
		return reply
	}
	list := func() []Routine {
		var out struct{ Routines []Routine }
		if err := json.Unmarshal([]byte(call("List my routines", "routine_list", object{})), &out); err != nil {
			t.Fatal(err)
		}
		return out.Routines
	}
	r := saveTestRoutine(t, a)
	call("Rename my repository check to Morning review", "routine_save", SaveRoutineInput{
		ID: r.ID, ExpectedVersion: r.StateVersion, RequestID: ID(), Name: "Morning review",
		Instructions: r.Instructions, Workdir: r.Workdir, Schedule: r.Schedule, Enabled: true,
	})
	current := list()
	if len(current) != 1 || current[0].Name != "Morning review" || current[0].ID != r.ID {
		t.Fatal("chat edit did not update the existing definition", current)
	}
	if err := a.store.Update("fixture", "", "", func(st *State) error {
		st.Settings.Language = "zh-TW"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ack := call("Run Morning review now", "routine_control", object{"id": r.ID, "requestId": ID(), "expectedVersion": current[0].StateVersion, "action": "run"})
	st, _ = a.store.Snapshot()
	if len(st.WorkItems) != 1 {
		t.Fatal("manual run did not create exactly one work item")
	}
	id := st.WorkItems[0].ID
	receipt := st.RoutineReceipts[len(st.RoutineReceipts)-1]
	if receipt.WorkItemID != id || strings.Contains(receipt.Text, id) || strings.Contains(ack, id) {
		t.Fatalf("internal ID must be recorded and absent from both receipts: %q", ack)
	}
	var reply RoutineCommandResult
	if err := json.Unmarshal([]byte(ack), &reply); err != nil ||
		reply.Receipt != "Morning review · "+testChinese["run accepted traditional"] ||
		reply.WorkItemID != "" || reply.Routine.NextAt != current[0].NextAt {
		t.Fatalf("unexpected manual run reply: %s (%v)", ack, err)
	}
	call("Delete Morning review", "routine_control", object{"id": r.ID, "requestId": ID(), "expectedVersion": reply.Routine.StateVersion, "action": "delete"})
	if got := list(); len(got) != 0 {
		t.Fatal("deleted routine listed", got)
	}
}

func TestRoutineToolCannotSaveAttachmentsFromUnrelatedTurns(t *testing.T) {
	a := workApp(t)
	st, _ := a.store.Snapshot()
	c := st.Conversations[0]
	r := Run{ID: "save-turn", RequestID: "save-turn", BotID: c.BotID, ConversationID: c.ID, Role: "router", Source: "user", Status: "running", Files: []string{"current"}}
	if err := a.store.Update("fixture", c.ID, "", func(st *State) error {
		st.Runs = append(st.Runs, r)
		st.Files = append(st.Files,
			StoredFile{File: File{ID: "historic", Name: "old.png", ConversationID: c.ID}},
			StoredFile{File: File{ID: "current", Name: "current.png", ConversationID: c.ID}})
		st.Messages = append(st.Messages,
			Message{ID: "old", ConversationID: c.ID, Role: "user", Text: "Inspect the screenshot", Files: []string{"historic"}},
			Message{ID: "new", ConversationID: c.ID, RunID: r.ID, Role: "user", Text: "Create a daily repository check", Files: r.Files})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	p := SaveRoutineInput{RequestID: "save", Name: "Daily", Instructions: "Check TODOs", Workdir: c.Workdir,
		Schedule: RoutineSchedule{Kind: "calendar", TimeZone: "Asia/Shanghai", Time: "09:00", Weekdays: []int{1}}, InputRefs: []string{"historic"}}
	save := func() (RoutineCommandResult, error) {
		raw, _ := json.Marshal(p)
		reply, err := a.routineTool(r, "routine_save", raw)
		var out RoutineCommandResult
		if err == nil {
			err = json.Unmarshal([]byte(reply), &out)
		}
		return out, err
	}
	if _, err := save(); err == nil {
		t.Fatal("the model saved an attachment from an unrelated turn")
	}
	p.InputRefs = []string{"current"}
	out, err := save()
	if err != nil || len(out.Routine.InputRefs) != 1 || out.Routine.InputRefs[0] != "current" {
		t.Fatal("the routine lost its selected attachment", err, out.Routine.InputRefs)
	}
	// A schedule edit can keep an attachment already saved on this routine.
	if err := a.store.Update("fixture", c.ID, "", func(st *State) error {
		st.Run(r.ID).Files = nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	p.RequestID, p.ID, p.ExpectedVersion = "edit", out.Routine.ID, out.Routine.StateVersion
	p.Schedule.Time = "10:00"
	if _, err := save(); err != nil {
		t.Fatal("a schedule edit could not preserve an existing attachment", err)
	}
}

func TestPauseStopIsDurableBeforeExecutorAcknowledges(t *testing.T) {
	a := workApp(t)
	r := saveTestRoutine(t, a)
	out := controlTestRoutine(t, a, r, "run")
	started, release := make(chan struct{}), make(chan struct{})
	a.execute = func(ctx context.Context, in engineInput) (string, error) {
		close(started)
		<-ctx.Done()
		<-release
		return "late", ctx.Err()
	}
	a.DispatchNext()
	<-started
	stopped := controlTestRoutine(t, a, out.Routine, "pause_stop")
	st, _ := a.store.Snapshot()
	if stopped.Routine.Enabled || st.WorkItem(out.WorkItemID).Status != "cancelling" {
		t.Fatal("stop intent not committed")
	}
	if activeRunCount(a) != 1 {
		t.Fatal("released native slot early")
	}
	a.TickRoutines(instant(r.NextAt).Add(time.Hour))
	st, _ = a.store.Snapshot()
	if len(st.WorkItems) != 1 {
		t.Fatal("paused routine dispatched")
	}
	close(release)
	waitWork(t, a, out.WorkItemID, "cancelled")
	a.wg.Wait()
}

func TestPausePreservesContinuationAndRenamePreservesManualQueue(t *testing.T) {
	a := workApp(t)
	r := saveTestRoutine(t, a)
	out := controlTestRoutine(t, a, r, "run")
	a.store.Update("fixture", "", "", func(st *State) error {
		w := st.WorkItem(out.WorkItemID)
		w.RunIDs = append([]string{"previous-ended-attempt"}, w.RunIDs...)
		return nil
	})
	paused := controlTestRoutine(t, a, out.Routine, "pause")
	st, _ := a.store.Snapshot()
	if st.WorkItem(out.WorkItemID).Status != "queued" {
		t.Fatal("pausing future work cancelled a started work's continuation")
	}
	a.CancelWork(out.WorkItemID)
	manual := controlTestRoutine(t, a, paused.Routine, "run")
	p := SaveRoutineInput{RequestID: ID(), ID: r.ID, BotID: r.BotID, ExpectedVersion: manual.Routine.StateVersion, Name: "Renamed paused plan", Instructions: r.Instructions, Schedule: r.Schedule, Workdir: r.Workdir, InputRefs: []string{}, DeliveryPolicy: r.DeliveryPolicy, Enabled: false}
	if _, e := a.SaveRoutine(p); e != nil {
		t.Fatal(e)
	}
	st, _ = a.store.Snapshot()
	if st.WorkItem(manual.WorkItemID).Status != "queued" {
		t.Fatal("rename cancelled a manual run")
	}
}
