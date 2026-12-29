//go:build integration

package execution

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"yobo/server/internal/workspace"
)

func TestRealRoutineMarkdown(t *testing.T) {
	t.Run("scheduled", func(t *testing.T) { testRoutineMarkdown(t, false) })
	t.Run("from chat", func(t *testing.T) { testRoutineMarkdown(t, true) })
}

func testRoutineMarkdown(t *testing.T, fromChat bool) {
	name := os.Getenv("YOBO_TEST_ENGINE")
	if name == "" {
		t.Skip("select a real runtime")
	}
	a := realApp(t, name)
	st, _ := a.store.Snapshot()
	c := st.Conversations[0]
	err := a.store.Update("test.model", "", "", func(st *State) error {
		st.Bot(c.BotID).Model = os.Getenv("YOBO_TEST_" + strings.ToUpper(name) + "_MODEL")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(time.Hour)
	out, err := a.SaveRoutine(SaveRoutineInput{RequestID: ID(), BotID: c.BotID, Name: "Fixture ranking",
		Instructions: "Return a Markdown table with columns Project and Stars and both rows: alder-demo has 42 stars, birch-demo has 17 stars. All input is here. No tools needed.",
		Workdir:      c.Workdir, Schedule: RoutineSchedule{Kind: "once", TimeZone: "UTC", OnceAt: stamp(at)}, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	var routerID string
	if fromChat {
		router, err := a.SendMessage(c.ID, SendMessageInput{RequestID: ID(), Text: testChinese["run today again"]})
		if err != nil {
			t.Fatal(err)
		}
		routerID = router.ID
	} else {
		a.TickRoutines(instant(out.Routine.NextAt))
	}
	for deadline := time.Now().Add(90 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		st, _ = a.store.Snapshot()
		if fromChat {
			router := st.Run(routerID)
			if !terminal(router.Status) {
				continue
			}
			if router.Status != "completed" || len(st.Occurrences) != 1 || st.Occurrences[0].Source != "manual" || st.Occurrences[0].RoutineID != out.Routine.ID || len(st.WorkItems) != 1 || st.Routines[0].NextAt != out.Routine.NextAt {
				t.Fatalf("chat replay: router=%s error=%s occurrences=%d work=%d", router.Status, router.Error, len(st.Occurrences), len(st.WorkItems))
			}
		}
		for _, d := range st.Deliveries {
			if d.State != "posted" {
				continue
			}
			rows := 0
			for _, line := range strings.Split(d.Text, "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "|") && (strings.Contains(line, "alder-demo") || strings.Contains(line, "birch-demo")) {
					rows++
				}
			}
			if d.WorkStatus != "completed" || rows != 2 {
				t.Fatalf("incomplete table delivery: %s %s", d.WorkStatus, d.WorkError)
			}
			for _, m := range st.Messages {
				if m.ID == d.MessageID && strings.Contains(m.Text, d.Text) {
					return
				}
			}
			t.Fatal("posted message lost table")
		}
	}
	t.Fatal("timed out waiting for Markdown delivery")
}

// This check uses installed authenticated runtimes, a real Router tool call,
// a real independent Worker, and an actual approved write in a temporary folder.
func TestRealRoutine(t *testing.T) {
	name := os.Getenv("YOBO_TEST_ENGINE")
	if name == "" {
		t.Skip("select YOBO_TEST_ENGINE for real Routine acceptance")
	}
	a := realApp(t, name)
	st, _ := a.store.Snapshot()
	c := st.Conversations[0]
	a.store.Update("test.model", "", "", func(st *State) error {
		b := st.Bot(c.BotID)
		b.Model = os.Getenv("YOBO_TEST_" + strings.ToUpper(name) + "_MODEL")
		return nil
	})
	workerGoal := "If the context contains an explicit additional instruction YOBO_MAILBOX_FINISH, the file from the first attempt is already complete: do not write or publish it again; call report_work with outcome=result, summary=YOBO_ROUTINE_MAILBOX_OK, and empty artifactIds/evidenceRefs/question, then finish. Otherwise use Yobo write_file to create routine-proof.txt containing exactly YOBO_ROUTINE_REAL_OK. Wait for the approval. Then use publish_file and report_work with outcome=result, summary=YOBO_ROUTINE_REAL_OK, and the returned artifact ID. Do not use native shell or other tools."
	prompt := fmt.Sprintf(testChinese["create a one-time routine"], stamp(time.Now().Add(24*time.Hour)), c.Workdir, workerGoal)
	data, _ := json.Marshal(SendMessageInput{RequestID: ID(), Text: prompt, Workdir: c.Workdir})
	resp := onboardingPost(a, "/v1/conversations/"+c.ID+"/messages", string(data))
	if resp.Code != 200 {
		t.Fatal(resp.Body)
	}
	var router Run
	json.Unmarshal(resp.Body.Bytes(), &router)
	deadline := time.Now().Add(150 * time.Second)
	for time.Now().Before(deadline) {
		st, _ = a.store.Snapshot()
		if terminal(st.Run(router.ID).Status) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	st, _ = a.store.Snapshot()
	if len(st.Routines) != 1 || !st.Routines[0].Enabled {
		t.Fatalf("real Router did not save the requested routine: status=%s error=%s", st.Run(router.ID).Status, st.Run(router.ID).Error)
	}
	r := st.Routines[0]
	canonical, _ := workspace.Directory(c.Workdir)
	if len(r.InputRefs) != 0 || r.Workdir != canonical || r.Schedule.Kind != "once" || r.Schedule.TimeZone != "UTC" {
		t.Fatal("wrong persisted inputs", r)
	}
	t.Log(name, "natural-language routine_save persisted a real definition")
	// Verify natural-language pause through the same privileged Router scope.
	data, _ = json.Marshal(SendMessageInput{RequestID: ID(), Text: testChinese["pause a routine"], Workdir: c.Workdir})
	resp = onboardingPost(a, "/v1/conversations/"+c.ID+"/messages", string(data))
	if resp.Code != 200 {
		t.Fatal(resp.Body)
	}
	json.Unmarshal(resp.Body.Bytes(), &router)
	deadline = time.Now().Add(120 * time.Second)
	for time.Now().Before(deadline) {
		st, _ = a.store.Snapshot()
		if terminal(st.Run(router.ID).Status) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	st, _ = a.store.Snapshot()
	r = *routine(&st, r.ID)
	if r.Enabled {
		t.Fatal("real Router did not pause the routine")
	}
	out, e := a.ControlRoutine(r.ID, RoutineControlInput{RequestID: ID(), ExpectedVersion: r.StateVersion, Action: "run"})
	if e != nil {
		t.Fatal(e)
	}
	approved := false
	deadline = time.Now().Add(180 * time.Second)
	for time.Now().Before(deadline) {
		st, _ = a.store.Snapshot()
		w := st.WorkItem(out.WorkItemID)
		for _, p := range st.Approvals {
			if p.Status == "pending" {
				args := decode(p.Arguments)
				if p.RunID != w.ActiveRunID || p.Tool != "write_file" || str(args, "path") != "routine-proof.txt" {
					a.Resolve(p.ID, p.Digest, "rejected")
					t.Fatal("unexpected approval in isolated test", p.Tool)
				}
				if _, e := os.Stat(filepath.Join(c.Workdir, "routine-proof.txt")); !os.IsNotExist(e) {
					t.Fatal("file existed before approval")
				}
				if _, e := a.ContinueWork(w.ID, WorkInput{RequestID: ID(), Text: "YOBO_MAILBOX_FINISH"}, false); e != nil {
					t.Fatal("could not save instruction during approval", e)
				}
				if e := a.Resolve(p.ID, p.Digest, "approved"); e != nil {
					t.Fatal(e)
				}
				approved = true
			}
		}
		if terminal(w.Status) {
			if w.Status != "completed" {
				t.Fatal("real work failed", w.Status, w.Error)
			}
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	st, _ = a.store.Snapshot()
	w := st.WorkItem(out.WorkItemID)
	if w.Status != "completed" {
		a.CancelWork(w.ID)
		t.Fatal("real Worker timed out", w.Status)
	}
	if len(w.RunIDs) != 2 || len(w.Inputs) != 1 || w.Inputs[0].State != "included" || !strings.Contains(w.Result, "YOBO_ROUTINE_MAILBOX_OK") {
		t.Fatal("real instruction continuation failed", w.Status, w.Result)
	}
	content, e := os.ReadFile(filepath.Join(c.Workdir, "routine-proof.txt"))
	if e != nil || !strings.Contains(string(content), "YOBO_ROUTINE_REAL_OK") || !approved {
		t.Fatal("actual approved artifact missing", e)
	}
	a.flushDeliveries()
	a.flushDeliveries()
	st, _ = a.store.Snapshot()
	if len(st.Deliveries) != 1 || st.Deliveries[0].State != "posted" {
		t.Fatal("result delivery missing", st.Deliveries)
	}
	native := st.Run(w.ActiveRunID).NativeIDs
	if len(native) == 0 {
		t.Fatal("native session not recorded")
	}
	t.Log(name, "natural save + pause → paused manual run → real approval + saved instruction → file → fresh continuation → one delivery verified")
	// A real scheduled occurrence asks a question, releases its execution, then
	// continues in a fresh native session and produces a quiet no-change delivery.
	st, _ = a.store.Snapshot()
	definition := *routine(&st, r.ID)
	scheduled, e := a.SaveRoutine(SaveRoutineInput{RequestID: ID(), ID: r.ID, BotID: r.BotID, ExpectedVersion: definition.StateVersion, Name: r.Name, Instructions: "On the first attempt, call report_work with outcome needs_input, summary Ready for branch selection, question Which branch?, and empty artifactIds and evidenceRefs. Then finish. If the necessary context contains an explicit user continuation answer CONFIRM_BRANCH_MAIN, do not ask again: call report_work with outcome no_change, summary YOBO_ROUTINE_FOLLOWUP_OK, question empty, and empty arrays. Do not use any other tools.", Workdir: r.Workdir, Schedule: RoutineSchedule{Kind: "once", TimeZone: "UTC", OnceAt: stamp(time.Now().Add(2 * time.Second))}, Enabled: true, DeliveryPolicy: "on_change"})
	if e != nil {
		t.Fatal(e)
	}
	var questionWork WorkItem
	deadline = time.Now().Add(120 * time.Second)
	for time.Now().Before(deadline) {
		st, _ = a.store.Snapshot()
		for _, work := range st.WorkItems {
			if work.RoutineID == r.ID && work.ID != w.ID {
				questionWork = work
			}
		}
		if questionWork.Status == "waiting_input" {
			break
		}
		if terminal(questionWork.Status) {
			t.Fatal("scheduled work did not ask", questionWork.Status, questionWork.Error)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if questionWork.Status != "waiting_input" {
		t.Fatal("scheduled question timeout")
	}
	continuation, e := a.ContinueWork(questionWork.ID, WorkInput{RequestID: ID(), QuestionID: questionWork.QuestionID, Text: "CONFIRM_BRANCH_MAIN"}, false)
	if e != nil {
		t.Fatal(e)
	}
	deadline = time.Now().Add(120 * time.Second)
	for time.Now().Before(deadline) {
		st, _ = a.store.Snapshot()
		questionWork = *st.WorkItem(questionWork.ID)
		if terminal(questionWork.Status) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if questionWork.Status != "completed" || !strings.Contains(questionWork.Result, "YOBO_ROUTINE_FOLLOWUP_OK") {
		t.Fatal("real continuation failed", questionWork.Status, questionWork.Error)
	}
	a.flushDeliveries()
	st, _ = a.store.Snapshot()
	if len(st.Deliveries) != 2 || st.Deliveries[1].State != "quiet" {
		t.Fatal("no-change delivery failed", st.Deliveries)
	}
	if routine(&st, scheduled.Routine.ID).NextAt != "" {
		t.Fatal("once time was not consumed")
	}
	if len(st.Run(continuation.ID).NativeIDs) == 0 || st.Run(questionWork.RunIDs[0]).NativeIDs[0] == st.Run(continuation.ID).NativeIDs[0] {
		t.Fatal("continuation reused a native session")
	}
	t.Log(name, "real clock → Worker question → explicit answer → fresh continuation → quiet delivery verified")
}

func TestRealRoutineNativeCancel(t *testing.T) {
	name := os.Getenv("YOBO_TEST_ENGINE")
	if name == "" {
		t.Skip("select a real authenticated runtime")
	}
	a := realApp(t, name)
	st, _ := a.store.Snapshot()
	c := st.Conversations[0]
	a.store.Update("test.model", "", "", func(st *State) error {
		st.Bot(c.BotID).Model = os.Getenv("YOBO_TEST_" + strings.ToUpper(name) + "_MODEL")
		return nil
	})
	command := "sleep 12; printf UNEXPECTED > cancelled-proof.txt"
	out, e := a.SaveRoutine(SaveRoutineInput{RequestID: ID(), BotID: c.BotID, Name: "Native cancellation check", Instructions: "Use your native shell tool, NOT Yobo run_command, to run exactly this harmless test command in the working directory: " + command + " . The test will cancel it while sleeping. Do not modify or retry the command. After it finishes report the outcome.", Workdir: c.Workdir, Schedule: RoutineSchedule{Kind: "once", TimeZone: "UTC", OnceAt: stamp(time.Now().Add(time.Hour))}, Enabled: false})
	if e != nil {
		t.Fatal(e)
	}
	manual, e := a.ControlRoutine(out.Routine.ID, RoutineControlInput{RequestID: ID(), ExpectedVersion: out.Routine.StateVersion, Action: "run"})
	if e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(90 * time.Second)
	observed := false
	for time.Now().Before(deadline) {
		st, _ = a.store.Snapshot()
		w := st.WorkItem(manual.WorkItemID)
		for _, p := range st.Approvals {
			if p.Status == "pending" {
				if !strings.Contains(string(p.Arguments), "sleep 12") {
					a.Resolve(p.ID, p.Digest, "rejected")
					t.Fatal("unexpected native operation", p.Tool)
				}
				if e := a.Resolve(p.ID, p.Digest, "approved"); e != nil {
					t.Fatal(e)
				}
			}
		}
		for _, tool := range st.Tools {
			if tool.RunID == w.ActiveRunID && strings.HasPrefix(tool.Name, "native.") && tool.Status == "running" && strings.Contains(tool.Input, "sleep 12") {
				observed = true
			}
		}
		if observed {
			break
		}
		if terminal(w.Status) {
			t.Fatal("native work ended before cancellation test", w.Status, w.Error)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !observed {
		a.CancelWork(manual.WorkItemID)
		t.Fatal("no native command start was observed")
	}
	time.Sleep(time.Second)
	if e := a.CancelWork(manual.WorkItemID); e != nil {
		t.Fatal(e)
	}
	deadline = time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		st, _ = a.store.Snapshot()
		if terminal(st.WorkItem(manual.WorkItemID).Status) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	st, _ = a.store.Snapshot()
	w := st.WorkItem(manual.WorkItemID)
	if w.Status != "cancelled" {
		t.Fatal("native cancellation was not confirmed", w.Status, w.Error)
	}
	time.Sleep(13 * time.Second)
	if _, e := os.Stat(filepath.Join(c.Workdir, "cancelled-proof.txt")); !os.IsNotExist(e) {
		t.Fatal("native command continued side effects after confirmed cancellation")
	}
	t.Log(name, "real native shell cancelled; delayed file write did not occur; logs retained")
}
