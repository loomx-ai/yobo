package execution

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"yobo/server/internal/chat"
	"yobo/server/internal/engine"
)

func TestRunProgressSnapshot(t *testing.T) {
	a := workApp(t)
	run := Run{ID: "progress", Status: "running", Engine: "codex", Role: "worker", Source: "user"}
	if err := a.store.Update("fixture", "", run.ID, func(st *State) error {
		st.Runs = append(st.Runs, run)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	steps := func() []chat.ProgressStep {
		_, _, _, _, _, all := a.CaptureState()
		return all[run.ID]
	}
	a.execute = func(ctx context.Context, in engineInput) (string, error) {
		in.PublicUpdate("reasoning", "private thought")
		in.PublicUpdate("interim", "Checking the sources.")
		in.NativeEvent("item/started", json.RawMessage(`{"item":{"id":"eye","type":"imageView","path":"/private/secret.png"}}`))
		got := steps()
		if len(got) != 2 || got[0].Target != "Checking the sources." || got[1].Kind != "image" || got[1].Target != "" {
			t.Fatalf("unexpected public progress: %+v", got)
		}
		in.NativeEvent("item/completed", json.RawMessage(`{"item":{"id":"eye","type":"imageView"}}`))
		if steps()[1].Status != "completed" || got[1].Status != "running" {
			t.Fatal("snapshot changed after tool completion")
		}
		_, err := in.Call(ctx, "app_gmail_read_message", json.RawMessage(`{"input":{"body":"private mail"}}`))
		got = steps()
		if len(got) != 3 || got[2].Kind != "mail_read" || got[2].Target != "" || got[2].Status != "completed" {
			t.Fatalf("managed tool progress: %+v", got)
		}
		return "", err
	}
	_, err := a.executeRun(context.Background(), run, engineInput{Call: func(context.Context, string, json.RawMessage) (string, error) {
		if s := steps(); len(s) != 3 || s[2].Status != "running" {
			t.Fatalf("missing live app call: %+v", s)
		}
		return "private result", nil
	}})
	if err != nil || len(steps()) != 0 {
		t.Fatalf("progress survived the attempt: %v, %v", steps(), err)
	}
}

func TestNativeProgressTargets(t *testing.T) {
	for _, tc := range []struct{ item, kind, target string }{
		{`{"type":"commandExecution","command":"git status --token=secret"}`, "command", ""},
		{`{"type":"commandExecution","commandActions":[{"type":"read","path":"/private/notes.md"}]}`, "read", "notes.md"},
		{`{"type":"fileChange","changes":[{"path":"dir/report.md","kind":{"type":"add"},"diff":"private body"}]}`, "write", "report.md"},
		{`{"type":"webSearch","query":"release notes"}`, "web", "release notes"},
		{`{"type":"webSearch","action":{"url":"https://example.test/page?key=secret"}}`, "fetch", "example.test"},
		{`{"type":"commandExecution","name":"Read","input":{"file_path":"docs/notes.md"}}`, "read", "notes.md"},
		{`{"kind":"edit","title":"editing secret data","locations":[{"path":"docs/spec.md"}]}`, "edit", "spec.md"},
		{`{"title":"unrecognized free-form title with secret data"}`, "tool", ""},
	} {
		kind, target := engine.NativeActivity(decode(json.RawMessage(tc.item)))
		if kind != tc.kind || target != tc.target {
			t.Errorf("%s: got %q %q", tc.item, kind, target)
		}
	}
	if got := engine.ProgressText("one\ntwo "+strings.Repeat("x", 20), 9); got != "one two …" {
		t.Fatal(got)
	}
}

func TestMilestoneSurvivesToolChatterUntilReplyResumes(t *testing.T) {
	var progress runProgress
	progress.update("note", "note", "The totals match.", "reported")
	for i := range 16 {
		id := string(rune('a' + i))
		progress.update(id, "command", "", "running")
		progress.update(id, "", "", "completed")
	}
	steps := progress.snapshot()
	if len(steps) != 8 || steps[0].Target != "The totals match." {
		t.Fatalf("lost the public milestone: %+v", steps)
	}
	progress.update("open", "fetch", "example.org", "running")
	progress.resumeReply()
	if steps := progress.snapshot(); len(steps) != 1 || steps[0].ID != "open" {
		t.Fatalf("reply did not supersede previous progress: %+v", steps)
	}
}

func TestNonCodexEngineCanReportPublicMilestones(t *testing.T) {
	for _, name := range []string{"deepseek", "qoder"} {
		t.Run(name, func(t *testing.T) {
			a := workApp(t)
			run := Run{ID: "long-task", Status: "running", Engine: name}
			if err := a.store.Update("fixture", "", run.ID, func(st *State) error {
				st.Runs = append(st.Runs, run)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			a.execute = func(ctx context.Context, in engineInput) (string, error) {
				found := false
				for _, tool := range in.Tools {
					found = found || tool.Name == "report_progress"
				}
				if !found {
					t.Fatal("engine cannot report progress")
				}
				if _, err := in.Call(ctx, "report_progress", json.RawMessage(`{"message":"The three totals match."}`)); err != nil {
					t.Fatal(err)
				}
				_, _, _, _, _, progress := a.CaptureState()
				if steps := progress[run.ID]; len(steps) != 1 || steps[0].Target != "The three totals match." || steps[0].Kind != "note" {
					t.Fatalf("unexpected progress: %+v", steps)
				}
				return "done", nil
			}
			_, err := a.executeRun(context.Background(), run, engineInput{Call: func(context.Context, string, json.RawMessage) (string, error) {
				t.Fatal("a progress report reached the work tool dispatcher")
				return "", nil
			}})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}
