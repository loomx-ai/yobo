package devicesync

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"yobo/server/internal/state"
)

func TestLocalHandoffStartPreservesWorkAndSharesTheStartReceipt(t *testing.T) {
	f, other := newFixture(t), newTestDevice()
	f.addDevice(t, other, []string{state.SyncView, state.SyncSend})
	if err := f.store.Update("test.handoff", "talk", "", func(st *state.State) error {
		st.Sync.Handoffs = map[string]state.SyncHandoff{"transfer": {ID: "transfer", BotID: "bot", Context: "Selected source history"}}
		st.Runs = append(st.Runs, state.Run{ID: "original", ConversationID: "talk", BotID: "bot", Status: "queued", Workdir: f.dir})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	prefix := "/v1/device-sync/client/conversations/"
	read := func(path string) *httptest.ResponseRecorder {
		return call(f.local, httptest.NewRequest(http.MethodGet, prefix+path, nil))
	}
	listed := read("talk/handoffs")
	wantStatus(t, listed, 200)
	detail := parseResponse[struct {
		Items             []struct{ ID string }
		DataEpoch         string
		WorkspaceRef      string
		ExecutionRevision uint64
	}](t, listed)
	if len(detail.Items) != 1 || detail.Items[0].ID != "transfer" {
		t.Fatal(listed.Body.String())
	}
	contents := read("talk/handoffs/transfer")
	wantStatus(t, contents, 200)
	if got := parseResponse[referencePage](t, contents); got.Context != "Selected source history" {
		t.Fatalf("unexpected imported history: %+v", got)
	}
	wantStatus(t, read("secret/handoffs/transfer"), 403)

	first := map[string]any{"commandId": "start-1", "expectedDataEpoch": detail.DataEpoch, "workspaceRef": detail.WorkspaceRef,
		"executionRevision": detail.ExecutionRevision, "text": "Continue this in a new Work"}
	post := func(path string, value map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return call(f.local, httptest.NewRequest(http.MethodPost, prefix+path, bytes.NewReader(data)))
	}
	const start = "talk/handoffs/transfer/start"
	wantStatus(t, post("secret/handoffs/transfer/start", first), 403)
	stale := maps.Clone(first)
	stale["workspaceRef"] = "old-directory"
	wantStatus(t, post(start, stale), 409)
	stale = maps.Clone(first)
	stale["expectedDataEpoch"] = "old-generation"
	wantStatus(t, post(start, stale), 409)
	chosen := filepath.Join(f.dir, "chosen-workspace")
	if err := os.Mkdir(chosen, 0700); err != nil {
		t.Fatal(err)
	}
	const directory = "talk/handoffs/transfer/workspace"
	wantStatus(t, post("secret/handoffs/transfer/workspace", map[string]any{"path": chosen}), 403)
	preview := func() string {
		t.Helper()
		result := post(directory, map[string]any{"path": chosen})
		wantStatus(t, result, 200)
		value := parseResponse[struct {
			Ref   string `json:"workspaceRef"`
			Label string `json:"workspaceLabel"`
		}](t, result)
		if value.Ref == "" || value.Label != "chosen-workspace" {
			t.Fatal(result.Body.String())
		}
		return value.Ref
	}
	first["workdir"], first["workspaceRef"] = chosen, preview()
	if err := os.Rename(chosen, chosen+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(chosen, 0700); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, post(start, first), 409)
	first["workspaceRef"] = preview()
	before, _ := f.store.Snapshot()
	if len(before.WorkItems) != 0 || len(before.Runs) != 1 {
		t.Fatalf("a rejected start created work: %+v", before.WorkItems)
	}
	accepted := post(start, first)
	wantStatus(t, accepted, 200)
	receipt := parseResponse[state.SyncReceipt](t, accepted)
	if receipt.CommandID != "start-1" || receipt.ConversationID != "talk" || receipt.WorkID == "" || receipt.RunID == "" ||
		receipt.MessageID == "" || receipt.CommittedCursor == 0 || receipt.Digest != "" {
		t.Fatalf("incomplete start receipt: %+v", receipt)
	}
	retry := post(start, first)
	wantStatus(t, retry, 200)
	if got := parseResponse[state.SyncReceipt](t, retry); got != receipt {
		t.Fatalf("start retry = %+v, want %+v", got, receipt)
	}
	changed := maps.Clone(first)
	changed["text"] = "Different text for the same command"
	reused := post(start, changed)
	wantStatus(t, reused, 409)
	if got := parseResponse[map[string]string](t, reused)["error"]; got != state.ErrSyncConflict.Error() {
		t.Fatal(reused.Body.String())
	}
	changed["commandId"] = "start-2"
	remote := envelope(t, f, "handoff.start", "talk", sendInput{HandoffID: "transfer", Text: "A remote draft", WorkspaceRef: detail.WorkspaceRef})
	for _, conflict := range []*httptest.ResponseRecorder{post(start, changed), call(f.remote,
		other.request(http.MethodPost, "/sync/v1/commands", f.environment, remote))} {
		wantStatus(t, conflict, 409)
		got := parseResponse[struct {
			Error   string
			Receipt state.SyncReceipt
		}](t, conflict)
		if got.Error != "handoff_already_started" || got.Receipt.WorkID != receipt.WorkID || got.Receipt.MessageID != receipt.MessageID {
			t.Fatal(conflict.Body.String())
		}
	}
	after, _ := f.store.Snapshot()
	old, newRun := after.Run("original"), after.Run(receipt.RunID)
	resolved, err := filepath.EvalSymlinks(chosen)
	if err != nil {
		t.Fatal(err)
	}
	if len(after.WorkItems) != 1 || len(after.Runs) != 2 || old == nil || len(old.Inputs) != 0 || newRun == nil ||
		newRun.WorkItemID != receipt.WorkID || newRun.Workdir != resolved || old.Workdir != f.dir || after.Sync.Handoffs["transfer"].StartedBy != localHandoffOwner {
		t.Fatalf("handoff modified the original Run or added duplicate Work: %+v, %+v", after.Runs, after.WorkItems)
	}
}
