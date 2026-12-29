package devicesync

import (
	"strings"
	"testing"

	"yobo/server/internal/state"
)

func TestRejectMalformedCommandPayloadsBeforeExecution(t *testing.T) {
	f, device := newFixture(t), newTestDevice()
	f.addDevice(t, device, []string{state.SyncView, state.SyncSend})
	ref := f.detail(t, device)["workspaceRef"]
	version := strings.Repeat("a", 64)
	for _, tc := range []struct {
		name, kind string
		payload    map[string]any
	}{
		{"missing workspace", "message.send", map[string]any{"text": "hello"}},
		{"missing text", "message.send", map[string]any{"workspaceRef": ref}},
		{"unknown key", "message.send", map[string]any{"workspaceRef": ref, "text": "hello", "unknown": true}},
		{"null target", "message.send", map[string]any{"workspaceRef": ref, "text": "hello", "questionId": nil}},
		{"unpaired run", "message.send", map[string]any{"workspaceRef": ref, "text": "hello", "runId": "r"}},
		{"unpaired edit", "message.send", map[string]any{"workspaceRef": ref, "text": "hello", "editMessageId": "m"}},
		{"edit and answer", "message.send", map[string]any{"workspaceRef": ref, "text": "hello", "editMessageId": "m",
			"executionRevision": 1, "messageVersion": version, "tailVersion": version, "questionId": "q"}},
		{"handoff and question", "handoff.start", map[string]any{"workspaceRef": ref, "text": "hello", "handoffId": "h", "questionId": "q"}},
		{"missing answer", "work.answer", map[string]any{"questionId": "q"}},
		{"missing question", "work.answer", map[string]any{"text": "hello"}},
		{"connector revision", "work.answer", map[string]any{"questionId": "q", "text": "hello", "intentId": "intent"}},
		{"missing version", "routine.control", map[string]any{"action": "pause"}},
		{"missing name revision", "routine.patch", map[string]any{"name": "new"}},
		{"wrong revision", "routine.patch", map[string]any{"name": "new", "expectedInstructionRevision": 1}},
		{"extraneous revision", "routine.patch", map[string]any{"instructions": "new", "expectedInstructionRevision": 1, "expectedNameRevision": 0}},
		{"zero revision", "routine.patch", map[string]any{"instructions": "new", "expectedInstructionRevision": 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := envelope(t, f, tc.kind, "talk", tc.payload)
			resp := call(f.remote, device.request("POST", "/sync/v1/commands?sendMode=online", f.environment, cmd))
			wantStatus(t, resp, 400)
			if !strings.Contains(resp.Body.String(), "invalid_request") {
				t.Fatalf("unexpected response: %s", resp.Body)
			}
		})
	}
}

func TestRemotePlainTextPreservesMentionsWithoutDelegating(t *testing.T) {
	f := newFixture(t)
	sender := newTestDevice()
	f.addDevice(t, sender, []string{state.SyncView, state.SyncSend})
	detail := f.detail(t, sender)
	const text = "@Private hello"
	input := envelope(t, f, "message.send", "talk", map[string]any{
		"text": text, "workspaceRef": detail["workspaceRef"], "executionRevision": detail["executionRevision"],
	})
	var original string
	for range 2 {
		response := call(f.remote, sender.request("POST", "/sync/v1/commands?sendMode=online", f.environment, input))
		wantStatus(t, response, 200)
		receipt := parseResponse[state.SyncReceipt](t, response)
		st, _ := f.store.ReadOnly()
		run := st.Run(receipt.RunID)
		if run == nil || !run.SyncedInput || run.BotID != "bot" || run.TargetBotID != "" || len(run.TargetBotIDs) != 0 || run.Goal != text || st.Message(receipt.MessageID).Text != text {
			t.Fatal("plain text unexpectedly changed owner, destination or content")
		}
		if original != "" && original != run.ID {
			t.Fatal("retry changed Run")
		}
		original = run.ID
	}
}
