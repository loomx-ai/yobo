package devicesync

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"yobo/server/internal/state"
)

func TestRemoteHandoffWorkspaceApprovalIsScopedAndRevocable(t *testing.T) {
	f, sender, reader := newFixture(t), newTestDevice(), newTestDevice()
	f.addDevice(t, sender, []string{state.SyncView, state.SyncSend})
	f.addDevice(t, reader, []string{state.SyncView})
	if err := f.store.Update("test.handoff", "talk", "", func(st *state.State) error {
		st.Sync.Handoffs = map[string]state.SyncHandoff{
			"transfer": {ID: "transfer", BotID: "bot"},
			"another":  {ID: "another", BotID: "bot"},
		}
		st.Runs = append(st.Runs, state.Run{ID: "original", ConversationID: "talk", BotID: "bot", Status: "queued", Workdir: f.dir})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "project-for-handoff")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	const local = "/v1/device-sync/client/conversations/talk/handoffs/transfer/workspace"
	const remote = "/sync/v1/handoffs/transfer/workspaces"
	localRequest := func(method string, input map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		data, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		return call(f.local, httptest.NewRequest(method, local, bytes.NewReader(data)))
	}
	preview := func() string {
		t.Helper()
		result := localRequest(http.MethodPost, map[string]string{"path": path})
		wantStatus(t, result, 200)
		return parseResponse[map[string]any](t, result)["workspaceRef"].(string)
	}
	approve := func(ref string, status int) {
		t.Helper()
		wantStatus(t, localRequest(http.MethodPut, map[string]string{"path": path, "workspaceRef": ref, "expectedDataEpoch": f.epoch}), status)
	}
	type listed struct {
		Options []struct {
			Ref     string `json:"workspaceRef"`
			Label   string `json:"workspaceLabel"`
			Default bool   `json:"default"`
		}
		Revision uint64 `json:"executionRevision"`
	}
	list := func() listed {
		t.Helper()
		result := call(f.remote, sender.request(http.MethodGet, remote, f.environment, nil))
		wantStatus(t, result, 200)
		if strings.Contains(result.Body.String(), path) {
			t.Fatal("listed the host path")
		}
		return parseResponse[listed](t, result)
	}
	if options := list().Options; len(options) != 1 || !options[0].Default {
		t.Fatalf("initial options: %+v", options)
	}
	ref := preview()
	approve(ref, 200)
	wantStatus(t, call(f.remote, reader.request(http.MethodGet, remote, f.environment, nil)), 403)
	wantStatus(t, call(f.remote, sender.request(http.MethodGet, "/sync/v1/handoffs/missing/workspaces", f.environment, nil)), 403)
	choices := list()
	if len(choices.Options) != 2 || choices.Options[1].Ref == ref || choices.Options[1].Label != "project-for-handoff" {
		t.Fatalf("approved options: %+v", choices.Options)
	}
	send := func(d testDevice, cmd command) *httptest.ResponseRecorder {
		return call(f.remote, d.request(http.MethodPost, "/sync/v1/commands", f.environment, cmd))
	}
	start := func(kind, transfer, target string, revision uint64) command {
		return envelope(t, f, kind, "talk", sendInput{HandoffID: transfer, WorkspaceRef: target, Text: "first request", ExecutionRevision: revision})
	}
	approved := choices.Options[1].Ref
	wantStatus(t, send(sender, start("handoff.start", "another", approved, choices.Revision)), 409)
	wantStatus(t, send(sender, start("message.send", "", approved, choices.Revision)), 409)
	wantStatus(t, send(sender, start("handoff.start", "transfer", approved, 0)), 409)
	wantStatus(t, send(reader, start("handoff.start", "transfer", approved, choices.Revision)), 403)
	wantStatus(t, localRequest(http.MethodPut, map[string]string{"expectedDataEpoch": f.epoch}), 200)
	approve(ref, 200)
	if list().Options[1].Ref == approved {
		t.Fatal("reapproval reused the revoked reference")
	}
	wantStatus(t, send(sender, start("handoff.start", "transfer", approved, choices.Revision)), 409)
	choices = list()
	if err := os.Rename(path, path+"-original"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, send(sender, start("handoff.start", "transfer", choices.Options[1].Ref, choices.Revision)), 409)
	approve(ref, 409)
	approve(preview(), 200)
	choices = list()
	cmd := start("handoff.start", "transfer", choices.Options[1].Ref, choices.Revision)
	accepted := send(sender, cmd)
	wantStatus(t, accepted, 200)
	if strings.Contains(accepted.Body.String(), path) {
		t.Fatal("receipt leaked the host path")
	}
	receipt := parseResponse[state.SyncReceipt](t, accepted)
	if replay := send(sender, cmd); parseResponse[state.SyncReceipt](t, replay) != receipt {
		t.Fatalf("replay = %s, want %+v", replay.Body, receipt)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := f.store.Snapshot()
	if newRun, original := st.Run(receipt.RunID), st.Run("original"); newRun == nil || newRun.Workdir != resolved ||
		original == nil || original.Workdir != f.dir || len(original.Inputs) > 0 || len(st.WorkItems) != 1 {
		t.Fatalf("new run = %+v, original = %+v, work items = %d", newRun, original, len(st.WorkItems))
	}
}
