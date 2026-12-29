package execution

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"yobo/server/internal/chat"
	"yobo/server/internal/state"
)

func TestIdleSchedulerAllocationsIndependentOfToolHistory(t *testing.T) {
	a := workApp(t)
	tick := func() {
		now := time.Now()
		a.TickRoutines(now)
		a.SuperviseWork(now)
		a.connectors.Tick()
		a.DispatchNext()
	}
	empty := testing.AllocsPerRun(10, tick)
	if err := a.store.Update("test.history", "", "", func(st *State) error {
		for i := 0; i < 128; i++ {
			st.Tools = append(st.Tools, state.ToolRecord{ID: ID(), Output: strings.Repeat("x", 4096)})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if loaded := testing.AllocsPerRun(10, tick); loaded > empty+2 {
		t.Fatalf("idle tick allocations grew with tool history: %.0f to %.0f", empty, loaded)
	}
}

// Opt-in because the test executor sleeps once per model output. Run this same
// fixture against both checkouts to compare the service contracts they expose.
func TestExecutionEfficiency(t *testing.T) {
	if os.Getenv("YOBO_TEST_EFFICIENCY") != "1" {
		t.Skip("set YOBO_TEST_EFFICIENCY=1 to measure the scripted executor")
	}
	engine := os.Getenv("YOBO_TEST_EFFICIENCY_ENGINE")
	if engine == "" {
		engine = "codex"
	} else if !supportedEngine(engine) {
		t.Fatalf("unknown engine %q", engine)
	}
	for _, task := range []struct {
		name, goal, want string
		writes           int
	}{
		{"direct", "What is two plus two?", "4", 0},
		{"single", "Write ready to result.txt.", "ready", 1},
		{"multi", "Join left.txt and right.txt into result.txt.", "north/south", 1},
		{"routine", "Check that left.txt still contains north. Stay quiet if unchanged.", "north", 0},
	} {
		t.Run(task.name, func(t *testing.T) {
			a := workApp(t)
			ctx, cancel := context.WithTimeout(a.ctx, 5*time.Second)
			defer cancel()
			a.ctx = ctx
			st, _ := a.store.Snapshot()
			c := st.Conversations[0]
			if err := a.store.Update("fixture", "", "", func(st *State) error {
				st.Bot(c.BotID).ApprovalMode = "ask"
				st.Bot(c.BotID).Engine = engine
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(a.dataDir, "files"), 0700); err != nil {
				t.Fatal(err)
			}
			for name, value := range map[string]string{"left.txt": "north", "right.txt": "south"} {
				if err := os.WriteFile(filepath.Join(c.Workdir, name), []byte(value), 0600); err != nil {
					t.Fatal(err)
				}
			}
			model := &efficiencyExecutor{task: task.name, goal: task.goal}
			a.execute = model.execute
			msg := chat.SendMessageInput{RequestID: ID(), Text: task.goal}
			enqueue := func() {
				if _, err := a.SendMessage(c.ID, msg); err != nil {
					t.Fatal(err)
				}
			}
			if task.name == "routine" {
				plan, err := a.SaveRoutine(SaveRoutineInput{
					RequestID: ID(), BotID: c.BotID, Name: "Read left", Instructions: task.goal,
					Workdir: c.Workdir, Enabled: true, DeliveryPolicy: "on_change",
					Schedule: RoutineSchedule{Kind: "once", TimeZone: "UTC", OnceAt: stamp(time.Now().Add(time.Minute))},
				})
				if err != nil {
					t.Fatal(err)
				}
				enqueue = func() { a.TickRoutines(instant(plan.Routine.NextAt)) }
			}

			start := time.Now()
			enqueue()
			a.DispatchNext()
			a.Wait()
			if task.name == "single" || task.name == "multi" {
				a.DispatchNext()
				p := pendingApproval(t, a)
				args := decode(p.Arguments)
				if p.Tool != "write_file" || str(args, "path") != "result.txt" || str(args, "content") != task.want {
					t.Fatalf("unexpected proposed write: %s %s", p.Tool, p.Arguments)
				}
				if err := a.Resolve(p.ID, p.Digest, "approved"); err != nil {
					t.Fatal(err)
				}
				a.Wait()
			}
			a.flushDeliveries()
			elapsed := time.Since(start)

			enqueue()
			a.DispatchNext()
			a.Wait()
			a.flushDeliveries()
			st, _ = a.store.Snapshot()
			wantRuns, wantWork := 2, 1
			switch task.name {
			case "direct":
				wantRuns, wantWork = 1, 0
			case "routine":
				wantRuns = 1
				if len(st.Occurrences) != 1 {
					t.Fatal("scheduled occurrence count", len(st.Occurrences))
				}
			}
			if len(st.Runs) != wantRuns || len(st.WorkItems) != wantWork || len(st.Deliveries) != wantWork {
				t.Fatalf("runs=%d work=%d deliveries=%d", len(st.Runs), len(st.WorkItems), len(st.Deliveries))
			}
			for _, r := range st.Runs {
				if r.Status != "completed" {
					t.Fatalf("%s run %s: %s", r.Role, r.Status, r.Error)
				}
			}
			posted := task.want
			wantMessages := 1
			if wantWork == 1 {
				w, d := st.WorkItems[0], st.Deliveries[0]
				wantDelivery := "posted"
				if task.name == "routine" {
					posted = "Read left · completed\n\n" + task.want
					wantDelivery, wantMessages = "quiet", 0
					if d.MessageID != "" {
						t.Fatalf("quiet delivery posted a message: %s", d.MessageID)
					}
				}
				if w.Result != task.want || w.ResultVersion != 1 || d.State != wantDelivery || d.MessageText() != posted {
					t.Fatalf("work result=%q version=%d delivery=%+v", w.Result, w.ResultVersion, d)
				}
			}
			results := 0
			for _, m := range st.Messages {
				if m.Role == "assistant" && m.Text == posted {
					results++
				}
			}
			writes := 0
			reads := map[string]int{}
			for _, tool := range st.Tools {
				if tool.Status != "completed" {
					t.Fatalf("%s: %s", tool.Name, tool.Output)
				}
				if tool.Name == "write_file" {
					writes++
				}
				if tool.Name == "read_file" {
					reads[str(decode([]byte(tool.Input)), "path")]++
				}
			}
			if task.name == "multi" && (len(reads) != 2 || reads["left.txt"] != 1 || reads["right.txt"] != 1) ||
				task.name == "routine" && (len(reads) != 1 || reads["left.txt"] != 1) {
				t.Fatal("unexpected read counts", reads)
			}
			if results != wantMessages || writes != task.writes || len(st.Files) != task.writes || len(st.Approvals) != task.writes {
				t.Fatalf("matching messages=%d writes=%d artifacts=%d approvals=%d", results, writes, len(st.Files), len(st.Approvals))
			}
			if writes == 1 {
				for _, path := range []string{filepath.Join(c.Workdir, "result.txt"), st.Files[0].LocalPath} {
					got, err := os.ReadFile(path)
					if err != nil || string(got) != task.want {
						t.Fatalf("file contains %q, err=%v", got, err)
					}
				}
			}
			t.Logf("task=%s rounds=%d elapsed_us=%d model_us=%d writes=%d", task.name, model.rounds,
				elapsed.Microseconds(), model.waited.Microseconds(), writes)
		})
	}
}

type efficiencyExecutor struct {
	task, goal string
	rounds     int
	waited     time.Duration
}

func (m *efficiencyExecutor) output() {
	start := time.Now()
	time.Sleep(25 * time.Millisecond)
	m.waited += time.Since(start)
	m.rounds++
}

func (m *efficiencyExecutor) execute(ctx context.Context, in engineInput) (string, error) {
	if !strings.Contains(in.Prompt, m.goal) {
		return "", fmt.Errorf("missing goal %q", m.goal)
	}
	tools := map[string]bool{}
	for _, spec := range in.Tools {
		tools[spec.Name] = true
	}
	call := func(tool string, args any) (string, error) {
		if !tools[tool] {
			return "", fmt.Errorf("tool unavailable: %s", tool)
		}
		m.output()
		return in.Call(ctx, tool, json.RawMessage(marshal(args)))
	}
	dispatch := object{"goal": m.goal, "input": "", "expected": "Result"}
	if tools["start_work"] {
		if m.task == "direct" {
			m.output()
			return "4", nil
		}
		if _, err := call("start_work", dispatch); err != nil {
			return "", err
		}
		m.output()
		return "Work accepted.", nil
	}

	result := "ready"
	if m.task == "multi" && tools["read_batch"] {
		out, err := call("read_batch", object{"calls": []object{
			{"tool": "read_file", "path": "left.txt"},
			{"tool": "read_file", "path": "right.txt"},
		}})
		if err != nil {
			return "", err
		}
		var items []struct{ Output, Error string }
		if err := json.Unmarshal([]byte(out), &items); err != nil || len(items) != 2 || items[0].Error != "" || items[1].Error != "" {
			return "", fmt.Errorf("read batch returned %q", out)
		}
		result = items[0].Output + "/" + items[1].Output
	} else if m.task == "multi" || m.task == "routine" {
		left, err := call("read_file", object{"path": "left.txt"})
		if err != nil {
			return "", err
		}
		result = left
		if m.task == "multi" {
			right, err := call("read_file", object{"path": "right.txt"})
			if err != nil {
				return "", err
			}
			result += "/" + right
		}
	}
	if m.task != "routine" {
		if _, err := call("write_file", object{"path": "result.txt", "content": result}); err != nil {
			return "", err
		}
	}
	report := object{"outcome": "result", "artifactIds": []string{}, "evidenceRefs": []string{}, "question": ""}
	if m.task == "routine" && result == "north" {
		report["outcome"] = "no_change"
	}
	if strings.Contains(in.Instructions, "Return your work result as the final answer") {
		m.output()
		if m.task != "routine" {
			return marshal(object{"reply": result, "result": nil}), nil
		}
		report["dingTalkAt"] = nil
		return marshal(object{"reply": result, "result": report}), nil
	}
	if m.task == "routine" || !strings.Contains(in.Instructions, "Return the user-facing result as your final answer") {
		report["summary"] = result
		if _, err := call("report_work", report); err != nil {
			return "", err
		}
	}
	m.output()
	return result, nil
}
