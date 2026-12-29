package execution

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"yobo/server/internal/state"
	"yobo/server/internal/state/statetest"
	"yobo/server/internal/workspace"
)

func TestArtifactCleanupAcrossCommitBoundary(t *testing.T) {
	a := workApp(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	st, _ := a.store.ReadOnly()
	c := st.Conversations[0]
	run := state.Run{ID: state.ID(), BotID: c.BotID, ConversationID: c.ID, Status: "completed"}
	must(a.store.Update("test.run", c.ID, run.ID, func(st *state.State) error {
		st.Runs = append(st.Runs, run)
		return nil
	}))
	files := filepath.Join(a.dataDir, "files")
	must(os.MkdirAll(files, 0700))
	root, err := os.OpenRoot(t.TempDir())
	must(err)
	defer root.Close()
	must(root.WriteFile("result.txt", []byte("published version"), 0600))
	// Staging failed before COMMIT. The SQLite transaction must roll back.
	pending := filepath.Join(a.dataDir, "host-watermark-pending")
	must(os.Mkdir(pending, 0700))
	if _, err := a.publish(root, run, "result.txt", ""); err == nil || errors.Is(err, state.ErrStoreCheckpoint) {
		t.Fatalf("expected a definite rollback, got %v", err)
	}
	must(os.Remove(pending))
	unblock := statetest.BlockConfirmation(t, a.dataDir)
	file, err := a.publish(root, run, "result.txt", "previous version", true)
	if !errors.Is(err, state.ErrStoreCheckpoint) {
		t.Fatalf("expected a pending confirmation, got %v", err)
	}
	if _, err := a.publish(root, run, "result.txt", ""); !errors.Is(err, state.ErrStoreCheckpoint) {
		t.Fatalf("expected subsequent write to be halted, got %v", err)
	}
	must(a.store.Close())
	unblock()
	reopened, err := OpenStore(a.dataDir, st.Settings.Workdir)
	must(err)
	defer reopened.Close()
	after, _ := reopened.ReadOnly()
	entries, err := os.ReadDir(files)
	must(err)
	if len(entries) != 1 || len(after.Files) != 1 || after.Files[0].ID != file.ID || !after.Files[0].DingTalkVoice ||
		len(after.Run(run.ID).Files) != 1 || after.Run(run.ID).Files[0] != file.ID {
		t.Fatal("expected only the committed artifact and its Run reference to survive")
	}
	if file.Kind != "artifact" || file.WorkspacePath != "result.txt" || file.Before != "previous version" || file.Checksum != hash("published version") {
		t.Fatal("published file metadata changed")
	}
	must(workspace.VerifyChecksum(after.Files[0].LocalPath, file.Checksum))
}
