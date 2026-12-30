package engine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func tinyPNG(t *testing.T) string {
	t.Helper()
	data, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aPeUAAAAASUVORK5CYII=")
	path := filepath.Join(t.TempDir(), "image.png")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDeepSeekRemoteUsesTemporarySessions(t *testing.T) {
	h, info, log := fakeACPHost(t, "deepseek")
	_, closeProcess, err := h.startDeepSeekRemote(codexTestContext(t), info, Input{}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer closeProcess()
	args, err := os.ReadFile(log + ".web.args")
	if err != nil {
		t.Fatal(err)
	}
	_, tail, ok := strings.Cut(string(args), "--patch\n")
	path, _, _ := strings.Cut(tail, "\n")
	patch, err := os.ReadFile(path)
	if !ok || err != nil || !strings.Contains(string(patch), "id: session-persistence-jsonl") ||
		!strings.Contains(string(patch), filepath.Join(filepath.Dir(path), "sessions")) {
		t.Fatal("the Web host does not have a private session journal")
	}
	if err := closeProcess(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(path)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("temporary session directory survived process shutdown")
	}
}

func TestDeepSeekRemoteTurnBoundaryAndAttachments(t *testing.T) {
	h, _, log := fakeACPHost(t, "deepseek")
	updates := make(chan Followup, 1)
	image := tinyPNG(t)
	accepted := 0
	sealed := false
	result, err := h.Execute(codexTestContext(t), Input{Engine: "deepseek", Prompt: "first", ImagePaths: []string{image}, Followups: updates, Seal: func() bool {
		if sealed {
			return true
		}
		sealed = true
		updates <- Followup{Prompt: "NEW_DIRECTION", Selection: &ModelSelection{Model: "deepseek-v4-pro"}, ImagePaths: []string{image}, Accepted: func(err error) {
			if err != nil {
				t.Error(err)
			}
			accepted++
		}}
		return false
	}})
	if err != nil || result != "NEW_DIRECTION" || accepted != 1 {
		t.Fatal(result, err, accepted)
	}
	counts := map[string]int{}
	for _, message := range acpLog(t, log) {
		counts[message.Method]++
		if message.Method == "session/selectModel" {
			request := obj(decode(message.Params), "request")
			if counts["session/prompt"] != 1 || request["sessionId"] != "web-session" || request["model"] != "deepseek-v4-pro" || request["provider"] != "deepseek-official" {
				t.Fatalf("wrong selection for the follow-up: %v", request)
			}
		}
		if message.Method == "session/prompt" {
			request := obj(decode(message.Params), "request")
			if len(array(request, "content")) != 2 {
				t.Fatal("image lost")
			}
		}
	}
	if counts["session/create"] != 1 || counts["session/selectModel"] != 1 || counts["session/prompt"] != 2 || counts["session/cancel"] != 0 {
		t.Fatal(counts)
	}
	args, err := os.ReadFile(log + ".web.args")
	if err != nil || !strings.Contains(string(args), "web\n") || !strings.Contains(string(args), "--no-open\n") {
		t.Fatal("not using native web profile", err)
	}
}

func TestDeepSeekToolResultKeepsTextForHistory(t *testing.T) {
	var updates []object
	var names []string
	in := Input{NativeEvent: func(name string, raw json.RawMessage) {
		names = append(names, name)
		updates = append(updates, obj(decode(raw), "update"))
		if len(raw) >= 16000 {
			t.Fatal("native event exceeds the stored tool record limit")
		}
	}}
	emit := func(kind string, data object) {
		deepseekNativeEvent(in, object{"type": "event", "event": object{"type": kind, "data": data}})
	}
	emit("tool/call", object{"callId": "tool-1", "name": "read_file", "arguments": "private arguments"})
	emit("tool/result", object{"meta": "private metadata", "message": object{
		"toolCallId": "tool-1", "content": []any{
			object{"type": "text", "text": "selected content"},
			object{"type": "image", "text": "image data"},
			object{"type": "text", "text": "second block"},
		},
	}})
	emit("tool/result", object{"message": object{"callId": "older-call", "isError": true,
		"content": []any{object{"type": "text", "text": strings.Repeat("<", 4096)}},
	}})
	if len(updates) != 3 || strings.Join(names, ",") != "tool_call,tool_call_update,tool_call_update" {
		t.Fatalf("unexpected native updates: %v", names)
	}
	if call, result := updates[0], updates[1]; call["title"] != "read_file" || len(call) != 3 ||
		call["toolCallId"] != result["toolCallId"] || result["status"] != "completed" ||
		result["content"] != "selected content\nsecond block" || len(result) != 3 {
		t.Fatalf("unexpected tool lifecycle: %v %v", call, result)
	}
	if result := updates[2]; result["toolCallId"] != "older-call" || result["status"] != "failed" ||
		result["content"] != strings.Repeat("<", 2048)+"…" {
		t.Fatal("legacy or oversized result was not preserved in the expected format")
	}
}

func TestDeepSeekRemoteRejectedInput(t *testing.T) {
	h, _, log := fakeACPHost(t, "deepseek")
	if err := os.WriteFile(log+".reject", nil, 0600); err != nil {
		t.Fatal(err)
	}
	updates := make(chan Followup, 1)
	accepted := make(chan error, 1)
	_, err := h.Execute(codexTestContext(t), Input{Engine: "deepseek", Prompt: "steer-hold", Followups: updates, Progress: func(string) {
		updates <- Followup{Prompt: "reject", Accepted: func(err error) { accepted <- err }}
	}})
	if err == nil || <-accepted == nil {
		t.Fatal("rejected input reported as submitted", err)
	}
}

func TestDeepSeekRemotePermission(t *testing.T) {
	for _, decision := range []string{"allowed-once", "rejected"} {
		t.Run(decision, func(t *testing.T) {
			h, _, _ := fakeACPHost(t, "deepseek")
			called := false
			result, err := h.Execute(codexTestContext(t), Input{Engine: "deepseek", Prompt: "permission", Followups: make(chan Followup), Approve: func(ctx context.Context, name string, raw json.RawMessage) error {
				called = name == "approval/request" && str(decode(raw), "toolName") == "Bash"
				if decision == "rejected" {
					return errors.New("denied")
				}
				return nil
			}})
			if err != nil || !called || result != decision {
				t.Fatal(result, err, called)
			}
		})
	}
}

func TestDeepSeekRemoteCancelIsolated(t *testing.T) {
	h, _, _ := fakeACPHost(t, "deepseek")
	ctx := codexTestContext(t)
	one, stop := context.WithCancel(ctx)
	defer stop()
	started := make(chan struct{}, 2)
	first, second := make(chan error, 1), make(chan error, 1)
	updates := make(chan Followup, 1)
	run := func(ctx context.Context, followups <-chan Followup, done chan error) {
		_, err := h.Execute(ctx, Input{Engine: "deepseek", Prompt: "steer-hold", Followups: followups, Progress: func(string) { started <- struct{}{} }})
		done <- err
	}
	go run(one, make(chan Followup), first)
	go run(ctx, updates, second)
	for range 2 {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	stop()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	updates <- Followup{Prompt: "NEW_DIRECTION"}
	if err := <-second; err != nil {
		t.Fatal("other Bot stopped", err)
	}
}

func TestDeepSeekRemoteShutdown(t *testing.T) {
	for _, forced := range []bool{false, true} {
		t.Run(fmt.Sprint("forced=", forced), func(t *testing.T) {
			h, _, log := fakeACPHost(t, "deepseek")
			if forced {
				if err := os.WriteFile(log+".ignore-term", nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithCancel(codexTestContext(t))
			defer cancel()
			_, err := h.Execute(ctx, Input{Engine: "deepseek", Prompt: "steer-hold", Followups: make(chan Followup), Progress: func(string) {
				if forced {
					cancel()
				} else {
					h.Close()
				}
			}})
			if !errors.Is(err, context.Canceled) || errors.Is(err, ErrExecutionUnknown) != forced {
				t.Fatal("incorrect native shutdown state", err)
			}
			cancellations := 0
			for _, message := range acpLog(t, log) {
				if message.Method == "session/cancel" {
					cancellations++
				}
			}
			if cancellations != 1 {
				t.Fatalf("got %d session cancellations, want 1", cancellations)
			}
		})
	}
}
