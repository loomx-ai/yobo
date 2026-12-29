package devicesync

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"yobo/server/internal/app/eventtasks"
	"yobo/server/internal/app/execution"
	"yobo/server/internal/state"
	"yobo/server/internal/workspace"
)

func TestExistingHistoryCopyRetainsAttachmentsAfterRestore(t *testing.T) {
	target, device := newFixture(t), newTestDevice()
	readPermissions := []string{state.SyncView, state.SyncFiles}
	target.addDevice(t, device, readPermissions)
	const id = "existing-copy"
	var files []state.StoredFile
	for _, name := range []string{"first.txt", "second.txt"} {
		file, path, err := workspace.WriteAttachment(filepath.Join(target.dir, "files"), state.ID(), name, strings.NewReader(name))
		if err != nil {
			t.Fatal(err)
		}
		file.ConversationID = "talk"
		files = append(files, state.StoredFile{File: file, LocalPath: path})
	}
	if err := target.store.Update("test.existing_copy", "talk", "", func(st *state.State) error {
		st.Files = append(st.Files, files...)
		st.Sync.Handoffs = map[string]state.SyncHandoff{
			id: {ID: id, BotID: "bot", Context: "hello", Files: []string{files[0].ID, files[1].ID}},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	assertCopy := func(f fixture) {
		t.Helper()
		response := call(f.remote, device.request(http.MethodGet, "/sync/v1/handoffs/"+id, f.environment, nil))
		wantStatus(t, response, 200)
		page := parseResponse[referencePage](t, response)
		if !strings.Contains(page.Context, "hello") || len(page.Files) != len(files) {
			t.Fatalf("missing history or copied attachments: %+v", page)
		}
		for i, file := range page.Files {
			if file.Name != files[i].Name || file.Checksum != files[i].Checksum || file.Message != "" {
				t.Fatalf("copied attachment metadata differs: %+v", file)
			}
			path := "/sync/v1/files/" + file.ID + "/versions/" + file.Checksum
			response := call(f.remote, device.request(http.MethodGet, path, f.environment, nil))
			wantStatus(t, response, 200)
			if got := digest(response.Body.Bytes()); got != file.Checksum {
				t.Fatalf("published file %s has checksum %s", file.Name, got)
			}
		}
	}
	assertCopy(target)

	const localHandoffs = "/v1/device-sync/client/conversations/talk/handoffs"
	context := call(target.local, httptest.NewRequest("GET", localHandoffs, nil))
	wantStatus(t, context, 200)
	workspace := parseResponse[struct {
		Ref      string `json:"workspaceRef"`
		Revision uint64 `json:"executionRevision"`
	}](t, context)
	if err := target.store.Update("test.workspace.approved", "talk", "", func(st *state.State) error {
		copyRecord := st.Sync.Handoffs[id]
		copyRecord.RemoteWorkspace = &state.SyncHandoffWorkspace{Path: target.dir, Epoch: target.epoch, Ref: "previous-approval"}
		st.Sync.Handoffs[id] = copyRecord
		st.Sync.Handoffs["reference"] = state.SyncHandoff{ID: "reference", BotID: "bot", Reference: &state.SyncReference{ID: "reference"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	startPath := localHandoffs + "/" + id + "/start"
	startInput := map[string]any{"commandId": "first-start", "expectedDataEpoch": target.epoch, "workspaceRef": workspace.Ref,
		"executionRevision": workspace.Revision, "text": "Independently continue the copied history"}
	started := call(target.local, httptest.NewRequest("POST", startPath, jsonRequest(t, startInput)))
	wantStatus(t, started, 200)
	work := parseResponse[state.SyncReceipt](t, started)
	if work.WorkID == "" || work.RunID == "" || work.MessageID == "" {
		t.Fatalf("missing handoff Work association: %+v", work)
	}

	target = restoreHandoffFixture(t, target)
	after, _ := target.store.Snapshot()
	copyAfter := after.Sync.Handoffs[id]
	if copyAfter.ID != id || copyAfter.Started == nil || copyAfter.Started.WorkID != work.WorkID || copyAfter.Started.RunID != work.RunID ||
		copyAfter.Started.MessageID != work.MessageID || copyAfter.RemoteWorkspace != nil || len(after.Sync.Handoffs) != 1 ||
		len(after.Sync.Uploads) != 0 || len(after.Sync.Receipts) != 0 {
		t.Fatalf("restore did not preserve the copy and retire previous requests: %+v", after.Sync)
	}
	local := call(target.local, httptest.NewRequest("GET", localHandoffs+"/"+id, nil))
	wantStatus(t, local, 200)
	if page := parseResponse[referencePage](t, local); page.Context != copyAfter.Context || len(page.Files) != 2 {
		t.Fatalf("restored local copy did not open with attachments: %+v", page)
	}
	wantStatus(t, call(target.local, httptest.NewRequest("POST", startPath, jsonRequest(t, startInput))), 409)
	wantStatus(t, call(target.remote, device.request("GET", "/sync/v1/handoffs/"+id, target.environment, nil)), 403)
	share := strings.NewReader(`{"enabled":true,"name":"B","bots":["bot"]}`)
	wantStatus(t, call(target.local, httptest.NewRequest("POST", "/v1/device-sync/sharing", share)), 200)
	target.addDevice(t, device, readPermissions)
	assertCopy(target)
	wantStatus(t, call(target.remote, device.request("GET", "/sync/v1/handoffs/reference", target.environment, nil)), 403)
	expectError := func(result *httptest.ResponseRecorder, code error) {
		t.Helper()
		wantStatus(t, result, 409)
		if got := parseResponse[struct{ Error string }](t, result).Error; got != code.Error() {
			t.Fatalf("error = %q, want %q", got, code)
		}
	}
	target.addDevice(t, device, []string{state.SyncView, state.SyncFiles, state.SyncSend})
	ordinaryUpload := map[string]any{"uploadId": state.ID(), "expectedDataEpoch": target.epoch, "conversationId": "talk",
		"name": files[0].Name, "size": files[0].Size, "checksum": files[0].Checksum}
	request := device.request(http.MethodPost, "/sync/v1/uploads", target.environment, ordinaryUpload)
	expectError(call(target.remote, request), state.ErrSyncContext)

	if err := target.host.exec.(*execution.Service).ClearEnvironmentHold(true, after.Sync.RecoveryID); err != nil {
		t.Fatal(err)
	}
	startInput["expectedDataEpoch"] = target.epoch
	result := call(target.local, httptest.NewRequest("POST", startPath, jsonRequest(t, startInput)))
	expectError(result, &state.HandoffAlreadyStarted{})
	if got := parseResponse[struct{ Receipt state.SyncReceipt }](t, result).Receipt; got.WorkID != work.WorkID || got.RunID != work.RunID || got.MessageID != work.MessageID {
		t.Fatalf("duplicate start did not locate the original work: %+v", got)
	}
	after, _ = target.store.Snapshot()
	if len(after.WorkItems) != 1 || len(after.Runs) != 1 || len(after.Files) != 2 {
		t.Fatalf("restore duplicated a Work, Run, or attachment: %+v", after.Sync)
	}
}

func restoreHandoffFixture(t *testing.T, f fixture) fixture {
	t.Helper()
	backup := filepath.Join(t.TempDir(), "before-restore.sqlite")
	writeRestoreBackup(t, f.dir, backup)
	return restoreHandoffFromBackup(t, f, backup)
}

func restoreHandoffFromBackup(t *testing.T, f fixture, backup string) fixture {
	t.Helper()
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := state.RestoreDatabase(f.dir, backup); err != nil {
		t.Fatal(err)
	}
	store, err := state.Open(f.dir, func() state.State { return state.State{} }, func(st *state.State) error {
		execution.Recover(st, f.dir)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	host := New(t.Context(), store, f.host.vault, execution.New(t.Context(), f.dir, store, nil, nil, eventtasks.Sources{}))
	host.DataDir = f.dir
	local := http.NewServeMux()
	host.RegisterLocal(local)
	after, _ := store.Snapshot()
	if after.Sync.EnvironmentID != f.environment || after.Sync.DataEpoch == f.epoch || after.EnvironmentHold == "" {
		t.Fatal("restore did not retain the environment and enter recovery under a new epoch")
	}
	return fixture{store, host, host.RemoteHandler(), local, f.dir, f.environment, after.Sync.DataEpoch}
}

func TestRestoredHandoffRequiresReviewIfStartedAfterBackup(t *testing.T) {
	f, device := newFixture(t), newTestDevice()
	const list = "/v1/device-sync/client/conversations/talk/handoffs"
	ids := []string{"late-local", "late-remote", "never-started"}
	if err := f.store.Update("test.handoffs", "talk", "", func(st *state.State) error {
		st.Sync.Handoffs = make(map[string]state.SyncHandoff)
		for _, id := range ids {
			st.Sync.Handoffs[id] = state.SyncHandoff{ID: id, BotID: "bot", Context: "Selected source history"}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	localStart := func(id, commandID, reviewID string) *httptest.ResponseRecorder {
		t.Helper()
		response := call(f.local, httptest.NewRequest(http.MethodGet, list, nil))
		wantStatus(t, response, 200)
		workspace := parseResponse[struct {
			Ref      string `json:"workspaceRef"`
			Revision uint64 `json:"executionRevision"`
		}](t, response)
		input := map[string]any{"commandId": commandID, "expectedDataEpoch": f.epoch, "workspaceRef": workspace.Ref,
			"executionRevision": workspace.Revision, "text": "Start independent work", "reviewedRecoveryId": reviewID}
		return call(f.local, httptest.NewRequest(http.MethodPost, list+"/"+id+"/start", jsonRequest(t, input)))
	}
	backup := filepath.Join(t.TempDir(), "before-start.sqlite")
	writeRestoreBackup(t, f.dir, backup)
	original := make(map[string]state.SyncReceipt)
	for _, id := range ids[:2] {
		result := localStart(id, "old-"+id, "")
		wantStatus(t, result, 200)
		original[id] = parseResponse[state.SyncReceipt](t, result)
	}
	f = restoreHandoffFromBackup(t, f, backup)
	st, _ := f.store.Snapshot()
	if st.Sync.Handoffs[ids[0]].RecoveryReviewID != f.epoch || st.Sync.Handoffs[ids[1]].RecoveryReviewID != f.epoch ||
		st.Sync.Handoffs[ids[2]].RecoveryReviewID != "" || len(st.WorkItems) != 0 {
		t.Fatalf("unexpected restored Work and copy state: %+v", st.Sync.Handoffs)
	}
	wantStatus(t, call(f.local, httptest.NewRequest("POST", "/v1/device-sync/sharing", strings.NewReader(`{"enabled":true,"name":"B","bots":["bot"]}`))), 200)
	f.addDevice(t, device, []string{state.SyncView, state.SyncSend})
	if err := f.host.exec.(*execution.Service).ClearEnvironmentHold(true, st.Sync.RecoveryID); err != nil {
		t.Fatal(err)
	}
	listed := call(f.local, httptest.NewRequest(http.MethodGet, list, nil))
	wantStatus(t, listed, 200)
	if !strings.Contains(listed.Body.String(), `"recoveryReviewId":"`+f.epoch+`"`) {
		t.Fatal(listed.Body.String())
	}
	remoteDetail := f.detail(t, device)
	var handoffs []struct {
		ID    string
		Value struct{ RecoveryReviewID string }
	}
	if err := json.Unmarshal(remoteDetail["handoffs"], &handoffs); err != nil || len(handoffs) != len(ids) {
		t.Fatalf("missing handoff projection: %s", remoteDetail["handoffs"])
	}
	for _, row := range handoffs {
		if row.Value.RecoveryReviewID != st.Sync.Handoffs[row.ID].RecoveryReviewID {
			t.Fatalf("unexpected review ID in remote projection: %+v", row)
		}
	}
	remoteStart := func(id, reviewID string) command {
		detail := f.detail(t, device)
		return envelope(t, f, "handoff.start", "talk", map[string]any{
			"text": "Start independent work", "handoffId": id, "executionRevision": detail["executionRevision"],
			"workspaceRef": detail["workspaceRef"], "reviewedRecoveryId": reviewID,
		})
	}
	send := func(cmd command) *httptest.ResponseRecorder {
		return call(f.remote, device.request(http.MethodPost, "/sync/v1/commands", f.environment, cmd))
	}
	for _, reviewID := range []string{"", "stale-recovery"} {
		for _, response := range []*httptest.ResponseRecorder{localStart(ids[0], "review-local", reviewID), send(remoteStart(ids[1], reviewID))} {
			wantStatus(t, response, 409)
			if got := parseResponse[map[string]string](t, response)["error"]; got != state.ErrHandoffRecoveryReview.Error() {
				t.Fatalf("unexpected rejection: %s", response.Body)
			}
		}
	}
	st, _ = f.store.Snapshot()
	if len(st.WorkItems) != 0 || len(st.Runs) != 0 || len(st.Sync.Receipts) != 0 {
		t.Fatal("review rejection recorded a start or receipt")
	}
	local := localStart(ids[0], "review-local", f.epoch)
	wantStatus(t, local, 200)
	remoteCommand := remoteStart(ids[1], f.epoch)
	remote := send(remoteCommand)
	wantStatus(t, remote, 200)
	retry := send(remoteCommand)
	wantStatus(t, retry, 200)
	for id, result := range map[string]*httptest.ResponseRecorder{ids[0]: local, ids[1]: remote} {
		next := parseResponse[state.SyncReceipt](t, result)
		if next.WorkID == "" || next.WorkID == original[id].WorkID || next.RunID == original[id].RunID {
			t.Fatalf("new start reused the pre-restore Work or Run: %+v", next)
		}
	}
	if parseResponse[state.SyncReceipt](t, retry) != parseResponse[state.SyncReceipt](t, remote) {
		t.Fatal("retry changed the new Work receipt")
	}
	wantStatus(t, localStart(ids[2], "verified-unused", ""), 200)
	st, _ = f.store.Snapshot()
	if len(st.WorkItems) != len(ids) || len(st.Runs) != len(ids) {
		t.Fatal("unexpected number of new Work items and Runs")
	}
}
