//go:build integration

package execution

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"yobo/server/internal/engine"
)

func TestRealQoderIntroductionWithoutApproval(t *testing.T) {
	if os.Getenv("YOBO_TEST_ENGINE") != "qoder" {
		t.Skip("set YOBO_TEST_ENGINE=qoder to verify the initial question needs no approval")
	}
	a := realApp(t, "qoder")
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	b, err := a.BotCommands().SaveBot(ctx, Bot{Name: "Weekly Reports", Engine: "qoder", Instructions: "In the first interaction, use ask_user to briefly introduce yourself and ask whether the user wants reminders or help organizing weekly reports. End the turn after calling it."})
	if err != nil {
		t.Fatal(err)
	}
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
			st, _ := a.store.Snapshot()
			for _, r := range st.Runs {
				if r.BotID != b.ID {
					continue
				}
				for _, p := range st.Approvals {
					if p.RunID == r.ID {
						t.Fatal("introduction required approval", p.Tool)
					}
				}
				if terminal(r.Status) {
					for _, m := range st.Messages {
						if r.Status == "completed" && m.RunID == r.ID && m.Question != nil {
							t.Log("real Qoder introduction presented a question without approval")
							return
						}
					}
					t.Fatal("introduction did not present its question", r.Status, r.Error)
				}
			}
		}
	}
}

func TestRealQoderApproval(t *testing.T) {
	if os.Getenv("YOBO_TEST_ENGINE") != "qoder" {
		t.Skip("set YOBO_TEST_ENGINE=qoder to verify real file approval and rejection")
	}
	a := realApp(t, "qoder")
	var writeTool ToolSpec
	for _, tool := range workerTools() {
		if tool.Name == "write_file" {
			writeTool = tool
			break
		}
	}
	for _, decision := range []string{"approved", "rejected"} {
		t.Run(decision, func(t *testing.T) {
			r := seedRun(t, a)
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			type outcome struct {
				text string
				err  error
			}
			done := make(chan outcome, 1)
			go func() {
				text, err := a.executeEngine(ctx, engineInput{Engine: "qoder", Model: os.Getenv("YOBO_TEST_QODER_MODEL"), Directory: r.Workdir, ApprovalMode: "ask", Followups: make(chan engine.Followup), Instructions: "Call the Yobo MCP write_file tool exactly once. After it returns, report the result and end the turn. Never retry a rejected operation.", Prompt: `Call the Yobo MCP write_file tool with exactly {"path":"` + decision + `.txt","content":"YOBO_APPROVAL_OK"}. The path must be relative; do not expand it.`, Tools: []ToolSpec{writeTool}, Call: func(ctx context.Context, name string, raw json.RawMessage) (string, error) {
					return a.tool(ctx, r, name, raw)
				}})
				done <- outcome{text, err}
			}()
			ticker := time.NewTicker(50 * time.Millisecond)
			defer ticker.Stop()
			resolved := false
			for {
				select {
				case result := <-done:
					if result.err != nil || !resolved {
						t.Fatalf("approval workflow incomplete: resolved=%v error=%v response=%q", resolved, result.err, result.text)
					}
					b, err := os.ReadFile(filepath.Join(r.Workdir, decision+".txt"))
					if decision == "approved" && (err != nil || string(b) != "YOBO_APPROVAL_OK") {
						t.Fatal("approved artifact missing", err, string(b))
					}
					if decision == "rejected" && !os.IsNotExist(err) {
						t.Fatal("rejected write created a file", err)
					}
					return
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case <-ticker.C:
					st, _ := a.store.Snapshot()
					for _, p := range st.Approvals {
						if p.RunID != r.ID || p.Status != "pending" {
							continue
						}
						if _, err := os.Stat(filepath.Join(r.Workdir, decision+".txt")); !os.IsNotExist(err) {
							t.Fatal("file was written before approval", err)
						}
						if err := a.Resolve(p.ID, p.Digest, decision); err != nil {
							t.Fatal(err)
						}
						resolved = true
					}
				}
			}
		})
	}
}
