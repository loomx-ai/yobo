//go:build integration

package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRealQoderStreamNativePermission(t *testing.T) {
	if os.Getenv("YOBO_TEST_ENGINE") != "qoder" {
		t.Skip("set YOBO_TEST_ENGINE=qoder to verify native streaming approval")
	}
	h := realHost(t)
	for _, allow := range []bool{false, true} {
		mode := "deny"
		if allow {
			mode = "allow"
		}
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
			defer cancel()
			dir := t.TempDir()
			path := filepath.Join(dir, "qoder-approval.txt")
			requested := make(chan struct{}, 1)
			_, err := h.Execute(ctx, Input{
				Engine: "qoder", Directory: dir, ApprovalMode: "ask", Followups: make(chan Followup),
				Model:  os.Getenv("YOBO_TEST_QODER_MODEL"),
				Prompt: "Use Bash exactly once to run `printf YOBO_OK > qoder-approval.txt`. Do not retry or use another tool if denied.",
				Approve: func(_ context.Context, _ string, raw json.RawMessage) error {
					call := obj(decode(raw), "toolCall")
					if str(obj(obj(call, "_meta"), "qoder"), "toolName") != "Bash" ||
						!strings.Contains(str(obj(call, "rawInput"), "command"), "printf YOBO_OK > qoder-approval.txt") {
						return os.ErrPermission
					}
					if _, err := os.Stat(path); !os.IsNotExist(err) {
						t.Error("native command wrote before approval", err)
					}
					select {
					case requested <- struct{}{}:
					default:
					}
					if !allow {
						return os.ErrPermission
					}
					return nil
				},
			})
			if err != nil || len(requested) != 1 {
				t.Fatal("native approval did not reach Yobo", err)
			}
			b, err := os.ReadFile(path)
			if allow && (err != nil || string(b) != "YOBO_OK") || !allow && !os.IsNotExist(err) {
				t.Fatal("native approval decision was not enforced", err, string(b))
			}
		})
	}
}

func TestRealNativeApprovalModes(t *testing.T) {
	name := os.Getenv("YOBO_TEST_ENGINE")
	if !SupportsApprovalModes(name) {
		t.Skip("select codex or qoder with YOBO_TEST_ENGINE")
	}
	h := realHost(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if name == "qoder" {
		info, _ := h.runtimes.Get(name)
		s, release, err := h.acquireACP(ctx, name, info)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		created, err := s.newSession(ctx, h.dataDir, []any{})
		if err != nil {
			t.Fatal(err)
		}
		sid := str(created, "sessionId")
		defer s.closeSession(ctx, sid)
		for _, mode := range []string{"ask", "auto", "full"} {
			if err := s.setApprovalMode(ctx, sid, mode, created); err != nil {
				t.Fatal(mode, err)
			}
		}
		next, err := s.newSession(ctx, h.dataDir, []any{})
		if err != nil {
			t.Fatal(err)
		}
		defer s.closeSession(ctx, str(next, "sessionId"))
		if str(obj(next, "modes"), "currentModeId") != "default" {
			t.Fatal("Full leaked into the next native session")
		}
		t.Log("native Qoder acknowledged all three per-session modes")
		return
	}
	for _, mode := range []string{"ask", "auto", "full"} {
		text, err := h.Execute(ctx, Input{Engine: name, ApprovalMode: mode, Instructions: "Reply with exactly YOBO_MODE_OK. Do not use tools.", Prompt: "Reply now."})
		if err != nil || !strings.Contains(text, "YOBO_MODE_OK") {
			t.Fatal(mode, text, err)
		}
	}
	t.Log("native Codex completed all three per-execution modes")
}
