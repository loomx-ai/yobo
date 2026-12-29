package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// A real subprocess speaks JSONL, allowing tests to cover concurrent RPCs,
// interleaved server requests, process lifetime and cancellation without inference.
func TestCodexSharedProcessConcurrentThreads(t *testing.T) {
	a, _, logPath := fakeCodexHost(t)
	ctx := codexTestContext(t)
	var wg sync.WaitGroup
	ids := make(chan string, 2)
	for _, owner := range []string{"bot-A", "bot-B"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var native, progress string
			result, err := a.Execute(ctx, Input{Engine: "codex", Prompt: "paired", Instructions: owner, Model: owner + "-model", Tools: []ToolSpec{{Name: "shared_tool"}}, Native: func(id string) { native = id }, Progress: func(text string) { progress += text }, Call: func(ctx context.Context, name string, args json.RawMessage) (string, error) {
				if name != "shared_tool" || str(decode(args), "thread") != native {
					t.Errorf("tool routed to wrong owner: %s %s", owner, args)
				}
				return owner, nil
			}})
			if err != nil || result != owner || progress != native || native == "" {
				t.Errorf("%s: result=%s progress=%s native=%s err=%v", owner, result, progress, native, err)
			}
			ids <- native
		}()
	}
	wg.Wait()
	if <-ids == <-ids {
		t.Fatal("bots shared a thread")
	}
	if _, err := a.Models(ctx, "codex"); err != nil {
		t.Fatal(err)
	}
	if result, err := a.Execute(ctx, Input{Engine: "codex", Prompt: "quick"}); err != nil || result != "quick-result" {
		t.Fatal(result, err)
	}
	logData, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	log := string(logData)
	if strings.Count(log, "process\n") != 1 || strings.Count(log, "initialize \n") != 1 || strings.Count(log, "thread/unsubscribe ") != 3 {
		t.Fatalf("unexpected process/session lifecycle:\n%s", log)
	}
	server := a.codexServer
	server.mu.Lock()
	defer server.mu.Unlock()
	if len(server.sessions) != 0 {
		t.Fatal("completed sessions leaked")
	}
}

func TestCodexChatOnlyReusesLiveEphemeralThreads(t *testing.T) {
	a, _, logPath := fakeCodexHost(t)
	ctx := codexTestContext(t)
	var id, turn string
	save := func(tid, turnID, _ string) { id, turn = tid, turnID }
	execute := func(prompt, context string, checkpoint ChatCheckpoint) {
		t.Helper()
		checkpoint.Save = save
		if _, err := a.Execute(ctx, Input{Engine: "codex", Prompt: prompt, Context: context, ChatCheckpoint: &checkpoint}); err != nil {
			t.Fatal(err)
		}
	}
	execute("obsolete turn", "history from Yobo", ChatCheckpoint{ThreadID: "old-personal-thread", TurnID: "turn-old-personal-thread"})
	first := id
	if first == "" || first == "old-personal-thread" {
		t.Fatalf("expected a fresh private thread, got %q", first)
	}
	execute("corrected turn", "retained context for the edit", ChatCheckpoint{ThreadID: first, TurnID: turn, Rewind: true})
	if id == first {
		t.Fatal("an edit reused a thread containing the discarded turn")
	}
	edited := id
	execute("next turn", "history should not be repeated", ChatCheckpoint{ThreadID: id, TurnID: turn, ResumeContext: "unseen Worker delivery"})
	if id != edited {
		t.Fatal("ordinary continuation lost its live thread")
	}
	execute("replacement turn", "rebuild from Yobo", ChatCheckpoint{ThreadID: id, TurnID: "stale-turn"})
	if id == edited {
		t.Fatal("a stale checkpoint reused a newer turn")
	}
	log, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	output := string(log)
	if strings.Contains(output, "thread/resume") || strings.Contains(output, "old-personal-thread") ||
		strings.Count(output, "thread-config ") != 3 || strings.Count(output, `"ephemeral":true`) != 3 {
		t.Fatal("chat must never open a stored Codex thread")
	}
	for _, expected := range []string{"thread/unsubscribe " + first, "history from Yobo", "retained context for the edit", "rebuild from Yobo", "unseen Worker delivery"} {
		if !strings.Contains(output, expected) {
			t.Fatalf("missing %q in native trace", expected)
		}
	}
	if strings.Contains(output, "history should not be repeated") ||
		strings.Count(output, "obsolete turn") != 1 {
		t.Fatal("stale or duplicate history entered the native request")
	}
}

func TestCodexRejectsPersistentThreadBeforeSending(t *testing.T) {
	t.Setenv("YOBO_FAKE_CODEX_PERSISTENT", "1")
	a, _, logPath := fakeCodexHost(t)
	_, err := a.Execute(codexTestContext(t), Input{Engine: "codex", Prompt: "private message", ChatCheckpoint: &ChatCheckpoint{}})
	if err == nil || !strings.Contains(err.Error(), "ephemeral") {
		t.Fatalf("expected a private thread error, got %v", err)
	}
	trace, err := os.ReadFile(logPath)
	if err != nil || strings.Contains(string(trace), "turn/start") || !strings.Contains(string(trace), "thread/unsubscribe") {
		t.Fatalf("unexpected request after private thread rejection: %s (%v)", trace, err)
	}
}

func TestCodexEvictedChatRebuildsFromYobo(t *testing.T) {
	a, _, logPath := fakeCodexHost(t)
	ctx := codexTestContext(t)
	var first ChatCheckpoint
	for range maxIdleCodexChats + 1 {
		cp := ChatCheckpoint{Save: func(thread, turn, _ string) {
			if first.ThreadID == "" {
				first.ThreadID, first.TurnID = thread, turn
			}
		}}
		if _, err := a.Execute(ctx, Input{Engine: "codex", Prompt: "quick", ChatCheckpoint: &cp}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.Execute(ctx, Input{Engine: "codex", Prompt: "quick", Context: "retained history", ChatCheckpoint: &first}); err != nil {
		t.Fatal(err)
	}
	trace, err := os.ReadFile(logPath)
	if err != nil || !strings.Contains(string(trace), "thread/unsubscribe "+first.ThreadID+"\n") ||
		!strings.Contains(string(trace), "retained history") || strings.Contains(string(trace), "thread/resume") {
		t.Fatal("eviction did not release the old subscription and rebuild from retained context", err)
	}
}

func TestCodexLiveModelChangeAtCompletion(t *testing.T) {
	h, _, log := fakeCodexHost(t)
	updates := make(chan Followup, 2)
	var rejected, accepted bool
	updates <- Followup{Prompt: "DO_NOT_SEND", Selection: &ModelSelection{Model: "missing"}, Accepted: func(err error) { rejected = errors.Is(err, ErrModelUnavailable) }}
	updates <- Followup{Prompt: "reasoning", Selection: &ModelSelection{Model: "at-completion", ReasoningEffort: "high"}, Accepted: func(err error) { accepted = err == nil }}
	result, err := h.Execute(codexTestContext(t), Input{Engine: "codex", Model: "first", Prompt: "steer-hold", Followups: updates})
	if err != nil || result != "high" || !rejected || !accepted {
		t.Fatal(result, err, rejected, accepted)
	}
	data, err := os.ReadFile(log)
	trace := string(data)
	if err != nil || strings.Count(trace, "thread/start ") != 1 || strings.Count(trace, "turn/start ") != 2 ||
		strings.Contains(trace, "turn/steer ") || strings.Contains(trace, "turn/interrupt ") || strings.Contains(trace, "DO_NOT_SEND") {
		t.Fatal(trace, err)
	}
}

func TestCodexReasoningEffortPerExecution(t *testing.T) {
	a, _, logPath := fakeCodexHost(t)
	for _, effort := range []string{"high", "persistent", "low", ""} {
		want := effort
		if want == "" {
			want = "runtime-default"
		}
		got, err := a.Execute(codexTestContext(t), Input{Engine: "codex", Prompt: "reasoning", ReasoningEffort: effort})
		if err != nil || got != want {
			t.Fatalf("effort %q: got %q, %v", effort, got, err)
		}
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "model_reasoning_effort") {
		t.Fatal("thread configuration still overrides default effort")
	}
}

func TestCodexPreservesNativeConfiguration(t *testing.T) {
	a, _, logPath := fakeCodexHost(t)
	dir := t.TempDir()
	if _, err := a.Execute(codexTestContext(t), Input{Engine: "codex", Directory: dir, Instructions: "Yobo role", Prompt: "quick"}); err != nil {
		t.Fatal(err)
	}
	args, err := os.ReadFile(logPath + ".args")
	if err != nil || string(args) != "app-server\n--stdio\n-c\nfeatures.step_model_switching=true\n" {
		t.Fatal("native startup overridden", string(args), err)
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, "thread-config ") {
			continue
		}
		params := decode([]byte(strings.TrimPrefix(line, "thread-config ")))
		if str(params, "cwd") != dir || str(params, "developerInstructions") != "Yobo role" {
			t.Fatal("workdir or role missing", params)
		}
		for _, key := range []string{"approvalPolicy", "sandbox", "config", "baseInstructions", "environments"} {
			if _, exists := params[key]; exists {
				t.Fatalf("native setting overridden: %s", key)
			}
		}
		return
	}
	t.Fatal("thread/start was not recorded")
}

func TestCodexPlainFinalOnlyUsesFinalMessages(t *testing.T) {
	s := &codexSession{}
	complete := func(phase, text string) {
		s.handle(nil, wire{Method: "item/completed"}, object{"item": object{"type": "agentMessage", "phase": phase, "text": text}})
	}
	complete("commentary", "Reading the list.")
	if s.final != "" {
		t.Fatal("interim progress became the final reply")
	}
	complete("final_answer", "| Project | Stars |")
	complete("commentary", "Closing.")
	if s.final != "| Project | Stars |" {
		t.Fatal("lost the final reply")
	}
}

func TestCodexPlainCommentaryStreamsOnlyAsPublicProgress(t *testing.T) {
	var reply, note string
	s := &codexSession{ctx: context.Background(), in: Input{
		Progress: func(delta string) { reply += delta },
		PublicUpdate: func(kind, text string) {
			if kind == "interim" {
				note = text
			}
		},
	}}
	item := object{"type": "agentMessage", "id": "note", "phase": "commentary", "text": "Checked the totals."}
	s.handle(nil, wire{Method: "item/started"}, object{"item": item})
	s.handle(nil, wire{Method: "item/agentMessage/delta"}, object{"itemId": "note", "delta": "Checked"})
	s.handle(nil, wire{Method: "item/completed"}, object{"item": item})
	s.handle(nil, wire{Method: "item/agentMessage/delta"}, object{"itemId": "final", "delta": "Here is the report."})
	if note != "Checked the totals." || reply != "Here is the report." {
		t.Fatalf("note %q, reply %q", note, reply)
	}
}

func TestCodexStructuredFinal(t *testing.T) {
	a, _, logPath := fakeCodexHost(t)
	var deltas strings.Builder
	got, err := a.Execute(codexTestContext(t), Input{
		Engine: "codex", Prompt: "structured", OutputSchema: object{"type": "object"},
		Progress: func(part string) { deltas.WriteString(part) },
	})
	if err != nil || got != `{"reply":"ok"}` || deltas.String() != "ok" {
		t.Fatalf("final %q, deltas %q, err %v", got, deltas.String(), err)
	}
	data, err := os.ReadFile(logPath)
	if err != nil || !strings.Contains(string(data), `"outputSchema":{"type":"object"}`) {
		t.Fatalf("missing output schema: %s, %v", data, err)
	}
}

func TestCodexNativeApprovals(t *testing.T) {
	for _, method := range []string{"item/commandExecution/requestApproval", "item/fileChange/requestApproval", "item/permissions/requestApproval"} {
		for _, allow := range []bool{true, false} {
			t.Run(fmt.Sprint(method, "/", allow), func(t *testing.T) {
				a, _, _ := fakeCodexHost(t)
				called := false
				result, err := a.Execute(codexTestContext(t), Input{Engine: "codex", Prompt: "approval:" + method, Approve: func(_ context.Context, name string, raw json.RawMessage) error {
					called = name == method && str(decode(raw), "threadId") == "thread-1"
					if !allow {
						return errors.New("rejected")
					}
					return nil
				}})
				if err != nil || !called {
					t.Fatal(result, err, called)
				}
				response := decode([]byte(result))
				if method == "item/permissions/requestApproval" {
					if granted := obj(obj(response, "permissions"), "network")["enabled"] == true; granted != allow {
						t.Fatal("wrong permission response", result)
					}
				} else if (str(response, "decision") == "accept") != allow {
					t.Fatal("wrong approval response", result)
				}
			})
		}
	}
}

func TestCodexCancelOnlyOneThread(t *testing.T) {
	a, _, logPath := fakeCodexHost(t)
	ctx := codexTestContext(t)
	first, cancel := context.WithCancel(ctx)
	defer cancel()
	started := make(chan struct{}, 2)
	type result struct {
		text string
		err  error
	}
	one, two := make(chan result, 1), make(chan result, 1)
	run := func(ctx context.Context, done chan result) {
		text, err := a.Execute(ctx, Input{Engine: "codex", Prompt: "hold", Progress: func(string) { started <- struct{}{} }})
		done <- result{text, err}
	}
	go run(first, one)
	go run(ctx, two)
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
	if got := <-two; got.err != nil || got.text != "survivor" {
		t.Fatal(got)
	}
	if _, err := a.Models(ctx, "codex"); err != nil {
		t.Fatal("shared process died", err)
	}
	data, _ := os.ReadFile(logPath)
	if strings.Count(string(data), "turn/interrupt ") != 1 || strings.Count(string(data), "process\n") != 1 {
		t.Fatal(string(data))
	}
}

func TestCodexCancelWaitsForLocalTool(t *testing.T) {
	a, _, _ := fakeCodexHost(t)
	ctx, cancel := context.WithCancel(codexTestContext(t))
	defer cancel()
	started, stopped, returned := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		_, err := a.Execute(ctx, Input{Engine: "codex", Prompt: "blocked-tool", Tools: []ToolSpec{{Name: "shared_tool"}}, Call: func(ctx context.Context, _ string, _ json.RawMessage) (string, error) {
			close(started)
			<-ctx.Done()
			close(stopped)
			return "", ctx.Err()
		}})
		returned <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	cancel()
	if err := <-returned; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	default:
		t.Fatal("returned before local tool stopped")
	}
}

func TestCodexCancelQueuedWriteSkipsTurn(t *testing.T) {
	host, info, logPath := fakeCodexHost(t)
	ctx := codexTestContext(t)
	server, err := host.sharedCodex(ctx, info)
	if err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() {
		_, err := host.Execute(runCtx, Input{Engine: "codex", Prompt: "must-not-start", Native: func(string) {
			// Simulate a concurrent writer just after thread/start succeeds.
			server.client.writing <- struct{}{}
			close(ready)
		}})
		done <- err
	}()
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for {
		server.client.mu.Lock()
		waiting := len(server.client.pending) != 0
		server.client.mu.Unlock()
		if waiting || ctx.Err() != nil {
			break
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-server.client.writing
	if err := <-done; !errors.Is(err, context.Canceled) || errors.Is(err, ErrExecutionUnknown) {
		t.Fatalf("unsent request should be cancelled without affecting the transport: %v", err)
	}
	if got, err := host.Execute(ctx, Input{Engine: "codex", Prompt: "quick"}); err != nil || got != "quick-result" {
		t.Fatalf("healthy transport became unavailable: %q %v", got, err)
	}
	log, err := os.ReadFile(logPath)
	if err != nil || strings.Count(string(log), "process\n") != 1 || strings.Contains(string(log), "must-not-start") {
		t.Fatalf("cancelled turn sent or healthy process replaced: %q %v", log, err)
	}
}

func TestCodexBlockedWriteRetiresBrokenTransport(t *testing.T) {
	host, info, logPath := fakeCodexHost(t)
	ctx := codexTestContext(t)
	started, done := make(chan struct{}), make(chan error, 1)
	go func() {
		_, err := host.Execute(ctx, Input{Engine: "codex", Prompt: "stall-stdin", Progress: func(string) { close(started) }})
		done <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	server, err := host.sharedCodex(ctx, info)
	if err != nil {
		t.Fatal(err)
	}
	writeCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	write := make(chan error, 1)
	go func() {
		_, err := server.client.Call(writeCtx, "probe", strings.Repeat("x", 512<<10))
		write <- err
	}()
	select {
	case err := <-write:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("blocked write: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("blocked RPC write outlived its deadline")
	}
	select {
	case err := <-done:
		if !errors.Is(err, ErrExecutionUnknown) {
			t.Fatalf("lost in-flight turn should be unconfirmed: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("the broken transport did not release its active session")
	}
	if got, err := host.Execute(ctx, Input{Engine: "codex", Prompt: "quick"}); err != nil || got != "quick-result" {
		t.Fatalf("replacement execution: %q %v", got, err)
	}
	log, err := os.ReadFile(logPath)
	if err != nil || strings.Count(string(log), "process\n") != 2 || strings.Count(string(log), "turn/start ") != 2 {
		t.Fatalf("lost work was replayed or process was not replaced: %q %v", log, err)
	}
}

func TestCodexOversizedFrameRetiresBrokenTransport(t *testing.T) {
	host, _, logPath := fakeCodexHost(t)
	ctx := codexTestContext(t)
	_, err := host.Execute(ctx, Input{Engine: "codex", Prompt: "oversized-frame"})
	if !errors.Is(err, ErrExecutionUnknown) || !strings.Contains(err.Error(), "RPC read failed") {
		t.Fatalf("lost transport should leave the turn unconfirmed: %v", err)
	}
	result, err := host.Execute(ctx, Input{Engine: "codex", Prompt: "quick"})
	if err != nil || result != "quick-result" {
		t.Fatalf("next turn reused a broken transport: %q %v", result, err)
	}
	log, err := os.ReadFile(logPath)
	if err != nil || strings.Count(string(log), "process\n") != 2 || strings.Count(string(log), "turn/start ") != 2 {
		t.Fatalf("expected one replacement without replaying the failed turn: %q %v", log, err)
	}
}

func TestCodexProcessExitAndRestart(t *testing.T) {
	a, info, logPath := fakeCodexHost(t)
	ctx := codexTestContext(t)
	started := make(chan struct{})
	returned := make(chan error, 1)
	go func() {
		_, err := a.Execute(ctx, Input{Engine: "codex", Prompt: "hold", Progress: func(string) { close(started) }})
		returned <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	server, err := a.sharedCodex(ctx, info)
	if err != nil {
		t.Fatal(err)
	}
	server.client.Close()
	if err := <-returned; err == nil {
		t.Fatal("process exit reported success")
	}
	if result, err := a.Execute(ctx, Input{Engine: "codex", Prompt: "quick"}); err != nil || result != "quick-result" {
		t.Fatal(result, err)
	}
	data, _ := os.ReadFile(logPath)
	if strings.Count(string(data), "process\n") != 2 || strings.Count(string(data), "turn/start ") != 2 {
		t.Fatal("lost work must not be replayed", string(data))
	}
	server = a.codexServer
	a.Close()
	select {
	case <-server.client.ended:
	default:
		t.Fatal("shutdown left process alive")
	}
}

func TestCodexThreadToolPermissions(t *testing.T) {
	a, _, _ := fakeCodexHost(t)
	result, err := a.Execute(codexTestContext(t), Input{Engine: "codex", Prompt: "blocked-tool", Call: func(context.Context, string, json.RawMessage) (string, error) {
		t.Error("unadvertised tool was executed")
		return "unexpected", nil
	}})
	if err != nil || !strings.Contains(result, "not authorized to use this tool") {
		t.Fatal(result, err)
	}
}
