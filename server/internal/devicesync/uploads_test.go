package devicesync

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"yobo/server/internal/app/eventtasks"
	"yobo/server/internal/app/execution"
	"yobo/server/internal/state"
	"yobo/server/internal/state/statetest"
)

func TestUploadSurvivesUnconfirmedDatabaseCommit(t *testing.T) {
	f, d := newFixture(t), newTestDevice()
	f.addDevice(t, d, []string{state.SyncView, state.SyncSend, state.SyncFiles})
	id, contents := state.ID(), []byte("attachment retained after restart")
	request := func(method, path string, body any) *http.Request {
		return d.request(method, path, f.environment, body)
	}
	wantStatus(t, call(f.remote, request("POST", "/sync/v1/uploads", map[string]any{
		"uploadId": id, "expectedDataEpoch": f.epoch, "conversationId": "talk", "name": "test.txt", "size": len(contents), "checksum": digest(contents),
	})), 200)
	path := "/sync/v1/uploads/" + id
	wantStatus(t, call(f.remote, request("PATCH", path+"?offset=0&expectedDataEpoch="+f.epoch, contents)), 200)

	restart := obstructCommitConfirmation(t, f)
	complete := func() *http.Request {
		return request("POST", path+"/complete", map[string]string{"expectedDataEpoch": f.epoch})
	}
	wantUnconfirmedCommit(t, call(f.remote, complete()))
	if err := f.host.PruneUploads(time.Now()); !errors.Is(err, state.ErrStoreCheckpoint) {
		t.Fatalf("prune before commit confirmation: %v", err)
	}
	if staged, err := os.ReadFile(f.host.stageFile(id)); err != nil || string(staged) != string(contents) {
		t.Fatalf("stage before recovery = %q, %v", staged, err)
	}
	f = restart()
	st, _ := f.store.Snapshot()
	fileID := st.Sync.Uploads[id].FileID
	if st.Sync.DataEpoch != f.epoch || fileID == "" || len(st.Files) != 1 {
		t.Fatalf("reopened epoch=%q, attachment=%q, file count=%d", st.Sync.DataEpoch, fileID, len(st.Files))
	}
	if err := f.host.PruneUploads(time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f.host.stageFile(id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("confirmed stage after pruning: %v", err)
	}
	result := call(f.remote, complete())
	wantStatus(t, result, 200)
	if got := parseResponse[map[string]string](t, result)["fileId"]; got != fileID {
		t.Fatalf("completion replay returned %q, want %q", got, fileID)
	}
	result = call(f.remote, request("GET", "/sync/v1/files/"+fileID+"/versions/"+digest(contents)+"?conversation=talk", nil))
	wantStatus(t, result, 200)
	if result.Body.String() != string(contents) {
		t.Fatalf("download returned %q, want %q", result.Body.String(), contents)
	}
}

func TestCompleteEmptyUploadWithoutChunks(t *testing.T) {
	f, d := newFixture(t), newTestDevice()
	f.addDevice(t, d, []string{state.SyncView, state.SyncSend, state.SyncFiles})
	for _, tc := range []struct {
		name, checksum string
		status         int
	}{
		{"empty", digest(nil), 200},
		{"wrong checksum", digest([]byte("other contents")), 409},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := state.ID()
			wantStatus(t, call(f.remote, d.request("POST", "/sync/v1/uploads", f.environment, map[string]any{
				"uploadId": id, "expectedDataEpoch": f.epoch, "conversationId": "talk", "name": "empty.txt", "size": 0, "checksum": tc.checksum,
			})), 200)
			result := call(f.remote, d.request("POST", "/sync/v1/uploads/"+id+"/complete", f.environment, map[string]string{"expectedDataEpoch": f.epoch}))
			wantStatus(t, result, tc.status)
			if tc.status != 200 {
				return
			}
			fileID := parseResponse[map[string]string](t, result)["fileId"]
			download := call(f.remote, d.request("GET", "/sync/v1/files/"+fileID+"/versions/"+tc.checksum+"?conversation=talk", f.environment, nil))
			wantStatus(t, download, 200)
			if download.Body.Len() != 0 {
				t.Fatalf("download returned %d bytes, want 0", download.Body.Len())
			}
		})
	}
}

func TestLocallyAttachedFileSurvivesUnconfirmedDatabaseCommit(t *testing.T) {
	f, d := newFixture(t), newTestDevice()
	f.addDevice(t, d, []string{state.SyncView, state.SyncFiles})
	restart := obstructCommitConfirmation(t, f)
	exec := f.host.exec.(*execution.Service)
	const contents = "local attachment retained after restart"
	file, err := exec.AttachFile("talk", "test.txt", strings.NewReader(contents))
	if !errors.Is(err, state.ErrStoreCheckpoint) {
		t.Fatalf("first attachment returned error %v, want unconfirmed commit", err)
	}
	if _, err := exec.AttachFile("talk", "later.txt", strings.NewReader("rejected before update")); !errors.Is(err, state.ErrStoreCheckpoint) {
		t.Fatalf("second attachment returned error %v, want halted writes", err)
	}
	paths, err := os.ReadDir(filepath.Join(f.dir, "files"))
	if err != nil || len(paths) != 1 {
		t.Fatalf("expected only the possibly committed attachment, got %v, error %v", paths, err)
	}
	f = restart()
	st, _ := f.store.Snapshot()
	if len(st.Files) != 1 || st.Files[0].ID != file.ID {
		t.Fatalf("expected one file with ID %q, got %+v", file.ID, st.Files)
	}
	path := "/sync/v1/files/" + file.ID + "/versions/" + file.Checksum + "?conversation=talk"
	result := call(f.remote, d.request(http.MethodGet, path, f.environment, nil))
	wantStatus(t, result, 200)
	if result.Body.String() != contents {
		t.Fatalf("download returned %q, want %q", result.Body.String(), contents)
	}
}

func obstructCommitConfirmation(t *testing.T, f fixture) func() fixture {
	t.Helper()
	unblock := statetest.BlockConfirmation(t, f.dir)
	return func() fixture {
		t.Helper()
		if err := f.store.Close(); err != nil {
			t.Fatal(err)
		}
		unblock()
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
		st, _ := store.Snapshot()
		if st.Sync.EnvironmentID != f.environment || st.Sync.DataEpoch != f.epoch || st.Sync.RecoveryID != "" {
			t.Fatalf("restart changed the host identity or data epoch: %q/%q", st.Sync.EnvironmentID, st.Sync.DataEpoch)
		}
		return fixture{store, host, host.RemoteHandler(), local, f.dir, f.environment, f.epoch}
	}
}

func wantUnconfirmedCommit(t *testing.T, response *httptest.ResponseRecorder) {
	t.Helper()
	wantStatus(t, response, 503)
	if parseResponse[map[string]string](t, response)["error"] != "host_storage_unavailable" {
		t.Fatal(response.Body.String())
	}
}

func TestUploadQuotaCountsUnfinishedUploads(t *testing.T) {
	for _, tc := range []struct {
		name, fileID string
		status       int
	}{
		{"unfinished uploads reach the quota", "", 400},
		{"completed uploads keep their receipts and free quota", "previous-file", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, d := newFixture(t), newTestDevice()
			f.addDevice(t, d, []string{state.SyncView, state.SyncSend, state.SyncFiles})
			if err := f.store.Update("test.seed_uploads", "talk", "", func(st *state.State) error {
				st.Sync.Uploads = make(map[string]state.SyncUpload, 5000)
				expires := time.Now().Add(time.Hour).Unix()
				for range 5000 {
					id := state.ID()
					st.Sync.Uploads[id] = state.SyncUpload{ID: id, FileID: tc.fileID, Expires: expires}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			id := state.ID()
			result := call(f.remote, d.request(http.MethodPost, "/sync/v1/uploads", f.environment, map[string]any{
				"uploadId": id, "expectedDataEpoch": f.epoch, "conversationId": "talk", "name": "more.txt", "size": 0, "checksum": digest(nil),
			}))
			wantStatus(t, result, tc.status)
			st, _ := f.store.Snapshot()
			expectedUploads := 5000
			if tc.status == 200 {
				expectedUploads++
			}
			if _, exists := st.Sync.Uploads[id]; exists != (tc.status == 200) || len(st.Sync.Uploads) != expectedUploads {
				t.Fatalf("expected %d upload records, got %d (new record: %v)", expectedUploads, len(st.Sync.Uploads), exists)
			}
			for existingID, u := range st.Sync.Uploads {
				if existingID != id && u.FileID != tc.fileID {
					t.Fatalf("changed an earlier upload record: %+v", u)
				}
			}
		})
	}
}
