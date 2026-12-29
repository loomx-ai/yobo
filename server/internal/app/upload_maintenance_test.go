package app

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"yobo/server/internal/state"
)

func TestStartupPrunesUploadStagesAfterRecovery(t *testing.T) {
	dir := t.TempDir()
	stageDir := filepath.Join(dir, "sync-uploads")
	if err := os.Mkdir(stageDir, 0700); err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore(dir, dir)
	if err != nil {
		t.Fatal(err)
	}
	orphan, expired, completed, active, revoked, retiredImport := state.ID(), state.ID(), state.ID(), state.ID(), state.ID(), state.ID()
	ids := []string{orphan, expired, completed, active, revoked, retiredImport, "unrelated.txt"}
	for _, id := range ids {
		if err := os.WriteFile(filepath.Join(stageDir, id), []byte(id), 0600); err != nil {
			t.Fatal(err)
		}
	}
	linked := state.ID()
	if err := os.Symlink(filepath.Join(stageDir, active), filepath.Join(stageDir, linked)); err != nil {
		t.Fatal(err)
	}
	err = store.Update("test.stage_uploads", "", "", func(st *state.State) error {
		st.Sync.Enabled = true
		st.Sync.Devices = map[string]state.SyncDevice{
			"granted": {ID: "granted", ShareEpoch: st.Sync.ShareEpoch, AuthorizationVersion: 2},
		}
		st.Sync.Uploads = make(map[string]state.SyncUpload)
		for _, id := range []string{expired, completed, active, revoked, retiredImport} {
			u := state.SyncUpload{ID: id, Expires: time.Now().Add(time.Hour).Unix(), Epoch: st.Sync.DataEpoch,
				ShareEpoch: st.Sync.ShareEpoch, Device: "granted", Authorization: 2}
			switch id {
			case expired:
				u.Expires = time.Now().Add(-time.Minute).Unix()
			case completed:
				u.FileID = "published-file"
			case revoked:
				u.Authorization = 1
			case retiredImport:
				u.ImportRequest = "legacy-import"
			}
			st.Sync.Uploads[id] = u
		}
		return nil
	})
	if closeErr := store.Close(); err != nil || closeErr != nil {
		t.Fatal(err, closeErr)
	}

	a, err := New(dir, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	for _, id := range []string{orphan, expired, completed, revoked, retiredImport} {
		if _, err := os.Lstat(filepath.Join(stageDir, id)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("discarded stage %s still exists or could not be checked: %v", id, err)
		}
	}
	for _, id := range []string{active, "unrelated.txt"} {
		got, err := os.ReadFile(filepath.Join(stageDir, id))
		if err != nil || string(got) != id {
			t.Errorf("preserved stage %s = %q, %v", id, got, err)
		}
	}
	if path, err := os.Readlink(filepath.Join(stageDir, linked)); err != nil || path != filepath.Join(stageDir, active) {
		t.Errorf("unrelated symbolic link changed: %q, %v", path, err)
	}
	if err := a.store.ReadSync(func(view state.SyncReader) error {
		uploads := view.State.Sync.Uploads
		if len(uploads) != 2 || uploads[completed].FileID != "published-file" || uploads[active].ID != active {
			t.Errorf("upload states after startup: %+v", uploads)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
