package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// The fixture is a subprocess, and calls the actual per-session HTTP tool
// bridges. It intentionally interleaves session messages on one JSONL stream.
func acpLog(t *testing.T, path string) []wire {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var entries []wire
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		var m wire
		if err := json.Unmarshal(line, &m); err != nil {
			t.Fatal(err)
		}
		entries = append(entries, m)
	}
	return entries
}

func TestACPSharedProcessIsolation(t *testing.T) {
	for _, engine := range []string{"deepseek", "qoder"} {
		t.Run(engine, func(t *testing.T) {
			a, _, logPath := fakeACPHost(t, engine)
			ctx := codexTestContext(t)
			var wg sync.WaitGroup
			ids := make(chan string, 2)
			for i, owner := range []string{"bot-A", "bot-B"} {
				model := []string{"model-one", "model-two"}[i]
				wg.Add(1)
				go func() {
					defer wg.Done()
					var native, progress string
					got, err := a.Execute(ctx, Input{Engine: engine, Model: model, Instructions: owner, Prompt: "paired", Tools: []ToolSpec{{Name: owner + "-tool"}}, Native: func(id string) { native = id }, Progress: func(text string) { progress += text }, Call: func(_ context.Context, name string, raw json.RawMessage) (string, error) {
						args := decode(raw)
						if name != owner+"-tool" || str(args, "owner") != owner || str(args, "model") != model || str(args, "session") != native {
							t.Errorf("cross-session tool call: %s %s", name, raw)
						}
						return "result:" + owner, nil
					}})
					want := "begin:" + owner + ";result:" + owner
					if err != nil || got != want || progress != want {
						t.Errorf("output isolation failed: %q %q %v", got, progress, err)
					}
					ids <- native
				}()
			}
			wg.Wait()
			if <-ids == <-ids {
				t.Fatal("sessions shared native ID")
			}
			if engine == "qoder" {
				if _, err := a.Models(ctx, engine); err != nil {
					t.Fatal(err)
				}
			}
			if got, err := a.Execute(ctx, Input{Engine: engine, Instructions: "next", Prompt: "quick"}); err != nil || got != "next" {
				t.Fatal(got, err)
			}
			counts := map[string]int{}
			for _, m := range acpLog(t, logPath) {
				counts[m.Method]++
			}
			if counts["test/process"] != 1 || counts["initialize"] != 1 || counts["session/new"] != counts["session/close"] {
				t.Fatal("process or session leak", counts)
			}
			s := a.acpServers[engine]
			s.mu.Lock()
			defer s.mu.Unlock()
			if len(s.sessions) != 0 || s.leases != 0 {
				t.Fatal("completed session retained")
			}
		})
	}
}

func TestACPCancelIsolatedAndDrainsTools(t *testing.T) {
	for _, engine := range []string{"deepseek", "qoder"} {
		t.Run(engine, func(t *testing.T) {
			a, _, logPath := fakeACPHost(t, engine)
			ctx := codexTestContext(t)
			first, cancel := context.WithCancel(ctx)
			defer cancel()
			started := make(chan string, 2)
			stopped := make(chan struct{})
			finishOther := make(chan struct{})
			type answer struct {
				text string
				err  error
			}
			one, two := make(chan answer, 1), make(chan answer, 1)
			run := func(ctx context.Context, owner string, result chan answer) {
				text, err := a.Execute(ctx, Input{Engine: engine, Instructions: owner, Prompt: "call", Tools: []ToolSpec{{Name: "shared_tool"}}, Call: func(ctx context.Context, _ string, _ json.RawMessage) (string, error) {
					started <- owner
					if owner == "cancel-me" {
						<-ctx.Done()
						close(stopped)
						return "", ctx.Err()
					}
					select {
					case <-finishOther:
						return "survived", nil
					case <-ctx.Done():
						return "", ctx.Err()
					}
				}})
				result <- answer{text, err}
			}
			go run(first, "cancel-me", one)
			go run(ctx, "other", two)
			for i := 0; i < 2; i++ {
				select {
				case <-started:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			cancel()
			if got := <-one; !errors.Is(got.err, context.Canceled) {
				t.Fatal(got)
			}
			select {
			case <-stopped:
			default:
				t.Fatal("returned before local tool stopped")
			}
			select {
			case got := <-two:
				t.Fatal("other session stopped", got)
			default:
			}
			close(finishOther)
			if got := <-two; got.err != nil || got.text != "begin:other;survived" {
				t.Fatal(got)
			}
			count := 0
			for _, m := range acpLog(t, logPath) {
				if m.Method == "session/cancel" {
					count++
				}
			}
			if count != 1 {
				t.Fatal("wrong cancellation count", count)
			}
		})
	}
}

func TestACPProcessExitRestartsWithoutReplay(t *testing.T) {
	for _, engine := range []string{"deepseek", "qoder"} {
		t.Run(engine, func(t *testing.T) {
			a, info, logPath := fakeACPHost(t, engine)
			ctx := codexTestContext(t)
			started := make(chan struct{})
			done := make(chan error, 1)
			go func() {
				_, err := a.Execute(ctx, Input{Engine: engine, Prompt: "hold", Progress: func(string) { close(started) }})
				done <- err
			}()
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			s, release, err := a.acquireACP(ctx, engine, info)
			if err != nil {
				t.Fatal(err)
			}
			s.client.Close()
			release()
			if err := <-done; err == nil {
				t.Fatal("lost process reported success")
			}
			if got, err := a.Execute(ctx, Input{Engine: engine, Instructions: "new", Prompt: "quick"}); err != nil || got != "new" {
				t.Fatal(got, err)
			}
			counts := map[string]int{}
			for _, m := range acpLog(t, logPath) {
				counts[m.Method]++
			}
			if counts["test/process"] != 2 || counts["session/prompt"] != 2 {
				t.Fatal("unexpected replay or process count", counts)
			}
			s = a.acpServers[engine]
			a.Close()
			select {
			case <-s.client.ended:
			default:
				t.Fatal("process survived shutdown")
			}
			if _, err := os.Stat(s.dir); !os.IsNotExist(err) {
				t.Fatal("runtime directory retained", err)
			}
		})
	}
}

func TestACPFailedCloseRecyclesIdleProcess(t *testing.T) {
	a, _, logPath := fakeACPHost(t, "qoder")
	ctx := codexTestContext(t)
	if _, err := a.Execute(ctx, Input{Engine: "qoder", Prompt: "close-fails", Instructions: "result"}); err == nil || !strings.Contains(err.Error(), "session closure was not confirmed") {
		t.Fatal(err)
	}
	if _, err := a.Execute(ctx, Input{Engine: "qoder", Prompt: "quick", Instructions: "next"}); err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, m := range acpLog(t, logPath) {
		if m.Method == "test/process" {
			count++
		}
	}
	if count != 2 {
		t.Fatal("unhealthy process reused", count)
	}
}

func TestACPUnconfirmedCreationRetiresAfterOtherSessions(t *testing.T) {
	a, info, logPath := fakeACPHost(t, "qoder")
	ctx := codexTestContext(t)
	s, release, err := a.acquireACP(ctx, "qoder", info)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { release() }()
	created, err := s.newSession(ctx, s.dir, []any{})
	if err != nil {
		t.Fatal(err)
	}
	setupCtx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := s.newSession(setupCtx, filepath.Join(s.dir, "unconfirmed-session"), []any{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("expected creation timeout", err)
	}
	if _, unexpectedRelease, err := a.acquireACP(ctx, "qoder", info); err == nil {
		unexpectedRelease()
		t.Fatal("accepted new work on uncertain connection")
	}
	if err := s.closeSession(ctx, str(created, "sessionId")); err != nil {
		t.Fatal("existing session lost its connection", err)
	}
	// Release the simulated active execution before allowing replacement.
	release()
	release = func() {}
	next, nextRelease, err := a.acquireACP(ctx, "qoder", info)
	if err != nil {
		t.Fatal(err)
	}
	defer nextRelease()
	if next == s {
		t.Fatal("uncertain connection was reused")
	}
	count := 0
	for _, m := range acpLog(t, logPath) {
		if m.Method == "test/process" {
			count++
		}
	}
	if count != 2 {
		t.Fatal("unexpected process count", count)
	}
}
