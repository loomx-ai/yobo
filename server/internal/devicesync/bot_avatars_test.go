package devicesync

import (
	"testing"

	"yobo/server/internal/state"
)

func TestAvatarAgentAccessIsScopedToTheOwningBot(t *testing.T) {
	f := newFixture(t)
	f.host.exec = groupTestExecution{f.host.exec}
	viewer, editor := newTestDevice(), newTestDevice()
	f.addDevice(t, viewer, []string{state.SyncView})
	f.addDevice(t, editor, []string{state.SyncView, state.SyncConfigure})
	for _, method := range []string{"GET", "POST"} {
		for _, tc := range []struct {
			device testDevice
			query  string
		}{{viewer, "?botId=bot"}, {editor, "?botId=private"}, {editor, ""}} {
			wantStatus(t, call(f.remote, tc.device.request(method, "/sync/v1/bot-avatars"+tc.query, f.environment, nil)), 403)
		}
	}
	result := call(f.remote, editor.request("GET", "/sync/v1/bot-avatars?botId=bot", f.environment, nil))
	wantStatus(t, result, 200)
	if engines := parseResponse[[]string](t, result); len(engines) != 1 || engines[0] != "codex" {
		t.Fatal(engines)
	}
	wantStatus(t, call(f.remote, editor.request("POST", "/sync/v1/bot-avatars?botId=bot", f.environment, map[string]string{"engine": "qoder", "prompt": "test"})), 400)
}
