package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func fakeQoder(t *testing.T, mode string) (*Host, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "engines"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "qodercli")
	log := filepath.Join(dir, "requests")
	script := `#!/bin/sh
printf '%s\n' "$@" > '` + log + `.args'
while IFS= read -r line; do
printf '%s\n' "$line" >> '` + log + `'
id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
case "$line" in
  *'"method":"initialize"'*) echo '{"id":1,"result":{"agentInfo":{"name":"qoder-cli"},"agentCapabilities":{"sessionCapabilities":{"close":{}},"mcpCapabilities":{"http":true}}}}';;
  *'"method":"session/new"'*) echo '{"id":2,"result":{"sessionId":"qoder-session","models":{"availableModels":[{"modelId":"auto","name":"Auto"},{"modelId":"native-id","name":"Native Model"},{"modelId":"native-id"},{"modelId":"fallback"},{"modelId":""}]}}}';;
  *'"method":"session/set_model"'*) printf '{"id":%s,"result":{}}\n' "$id";;
  *'"method":"session/close"'*) printf '{"id":%s,"result":{}}\n' "$id";;
  *'"method":"session/cancel"'*) echo '{"id":4,"result":{"stopReason":"cancelled"}}';;
  *'"method":"session/prompt"'*)
`
	if mode == "cancel" {
		script += ":\n"
	} else if mode == "error" {
		script += `echo '{"id":4,"error":{"code":-32000,"message":"model unavailable"}}'
`
	} else {
		script += `echo '{"id":901,"method":"session/request_permission","params":{"sessionId":"qoder-session","options":[{"optionId":"allow","kind":"allow_once"}]}}'
;;
  *'"id":901'*) echo '{"id":902,"method":"fs/write_text_file","params":{"path":"/forbidden","content":"bad"}}';;
  *'"id":902'*)
echo '{"method":"session/update","params":{"sessionId":"qoder-session","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Hello "}}}}'
echo '{"method":"session/update","params":{"sessionId":"qoder-session","update":{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"private"}}}}'
echo '{"method":"session/update","params":{"sessionId":"qoder-session","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Qoder"}}}}'
echo '{"id":4,"result":{"stopReason":"end_turn"}}'
`
	}
	script += ";;\nesac\ndone\n"
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	m := NewRuntimes(dir)
	m.entries["qoder"] = RuntimeInfo{Engine: "qoder", Status: "ready", Path: path, Authenticated: true}
	a, err := New(context.Background(), dir, m)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a, log
}

func TestQoderACP(t *testing.T) {
	a, log := fakeQoder(t, "success")
	var native string
	var progress strings.Builder
	approved := false
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got, err := a.Execute(ctx, Input{Engine: "qoder", Model: "native-id", Directory: a.dataDir, Instructions: "role instructions", Prompt: "hello", Tools: []ToolSpec{{Name: "yobo_ping"}}, Native: func(id string) { native = id }, Progress: func(text string) { progress.WriteString(text) }, Approve: func(_ context.Context, name string, raw json.RawMessage) error {
		approved = name == "session/request_permission" && str(decode(raw), "sessionId") == "qoder-session"
		return nil
	}})
	if err != nil || got != "Hello Qoder" || progress.String() != got || native != "qoder-session" {
		t.Fatalf("Qoder result: %q, native %q, progress %q, error %v", got, native, progress.String(), err)
	}
	args, _ := os.ReadFile(log + ".args")
	if string(args) != "--acp\n" {
		t.Fatalf("unexpected startup overrides: %s", args)
	}
	requests, _ := os.ReadFile(log)
	if !approved || !strings.Contains(string(requests), `"optionId":"allow","outcome":"selected"`) || !strings.Contains(string(requests), `"cwd":"`+a.dataDir+`"`) {
		t.Fatal("native permission or workdir missing", approved, string(requests))
	}
	if !strings.Contains(string(requests), `"modelId":"native-id"`) || !strings.Contains(string(requests), `"Authorization"`) || !strings.Contains(string(requests), "role instructions") {
		t.Fatal("model or authenticated MCP missing", string(requests))
	}
	if !strings.Contains(string(requests), `"error":{"code":-32601,"message":"Client capability unavailable"},"id":902`) {
		t.Fatal("native file operation was not rejected", string(requests))
	}
}

func TestQoderModels(t *testing.T) {
	a, _ := fakeQoder(t, "success")
	got, err := a.Models(context.Background(), "qoder")
	want := []ModelOption{{ID: "auto", Label: "Auto"}, {ID: "native-id", Label: "Native Model"}, {ID: "fallback", Label: "fallback"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal(got, err)
	}
}

func TestQoderModelsCancellationClosesCreatedSession(t *testing.T) {
	h, _, logPath := fakeACPHost(t, "qoder")
	ctx := codexTestContext(t)
	gate := logPath + ".hold-new"
	if err := os.WriteFile(gate, nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(gate) })
	request, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := h.Models(request, "qoder")
		done <- err
	}()
	for {
		if _, err := os.Stat(logPath + ".new-held"); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatal("model discovery ended before session creation", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(5 * time.Millisecond):
		}
	}
	cancel()
	select {
	case err := <-done:
		t.Fatal("cancelled discovery abandoned its unconfirmed session", err)
	case <-time.After(50 * time.Millisecond):
	}
	if err := os.Remove(gate); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal("model discovery lost cancellation", err)
		}
	case <-ctx.Done():
		t.Fatal("model discovery did not finish cleanup", ctx.Err())
	}
	if _, err := h.Models(ctx, "qoder"); err != nil {
		t.Fatal("cancelled catalog poisoned the shared process", err)
	}
	counts := map[string]int{}
	for _, entry := range acpLog(t, logPath) {
		counts[entry.Method]++
	}
	if counts["test/process"] != 1 || counts["session/new"] != 2 || counts["session/close"] != 2 {
		t.Fatal("cancelled catalog leaked a session or replaced the shared process", counts)
	}
}

func TestQoderFailureAndCancellation(t *testing.T) {
	for _, mode := range []string{"error", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			a, _ := fakeQoder(t, mode)
			timeout := 5 * time.Second
			if mode == "cancel" {
				timeout = time.Second
			}
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			_, err := a.Execute(ctx, Input{Engine: "qoder", Model: "native-id", Native: func(string) {}})
			if mode == "error" && (err == nil || !strings.Contains(err.Error(), "model unavailable")) {
				t.Fatal("lost protocol error", err)
			}
			if mode == "cancel" && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal("cancellation did not stop Qoder", err)
			}
		})
	}
}
