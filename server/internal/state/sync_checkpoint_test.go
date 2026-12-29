package state

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestCheckpointDirectoryIdentity(t *testing.T) {
	current := checkpointDirectory{Location: "/profile", Device: 2, Inode: 5, VolumeUUID: "data"}
	remounted := current
	remounted.Device++
	if !current.matches(remounted) {
		t.Fatal("mount order changed the identity of the same volume")
	}
	var legacy syncCheckpoint
	if err := json.Unmarshal([]byte(`{"Location":"/profile","Device":2,"Inode":5}`), &legacy); err != nil {
		t.Fatal(err)
	}
	if !legacy.matches(current) {
		t.Fatal("existing checkpoints must upgrade without changing identity")
	}
	legacy.Device++
	if legacy.matches(current) {
		t.Fatal("a legacy checkpoint cannot prove two different devices are the same volume")
	}
	for _, changed := range []checkpointDirectory{
		{Location: "/clone", Device: 2, Inode: 5, VolumeUUID: "data"},
		{Location: "/profile", Device: 2, Inode: 6, VolumeUUID: "data"},
		{Location: "/profile", Device: 2, Inode: 5, VolumeUUID: "other"},
		{Location: "/profile", Device: 2, Inode: 5},
	} {
		if current.matches(changed) {
			t.Fatalf("accepted a different or unverified directory: %+v", changed)
		}
	}
}

func TestStartupResolvesPendingSyncCheckpoint(t *testing.T) {
	for _, stage := range []string{"before SQLite commit", "after SQLite commit"} {
		t.Run(stage, func(t *testing.T) {
			dir := t.TempDir()
			store, err := openTestStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			if err := store.Update("test.device_authorized", "", "", func(st *State) error {
				st.Sync.Enabled = true
				st.Sync.Devices = map[string]SyncDevice{"phone": {ID: "phone", ShareEpoch: st.Sync.ShareEpoch}}
				st.Sync.Receipts = map[string]SyncReceipt{"original": {RunID: "existing"}}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			before, sequence := store.Snapshot()
			committed := stage == "after SQLite commit"
			if committed {
				leaveCommittedCheckpointPending(t, store, func(st *State) error {
					st.Sync.Receipts["next"] = SyncReceipt{RunID: "new"}
					return nil
				})
			} else if err := store.stageSyncCheckpoint(before.Sync, sequence+1, ID()); err != nil {
				t.Fatal(err)
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := openTestStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			after, _ := reopened.Snapshot()
			if after.Sync.DataEpoch != before.Sync.DataEpoch || after.Sync.ShareEpoch != before.Sync.ShareEpoch ||
				after.Sync.Devices["phone"].ID != "phone" || after.Sync.Receipts["original"].RunID != "existing" || after.EnvironmentHold != "" {
				t.Fatalf("ordinary restart changed device authority or receipts: %+v", after.Sync)
			}
			if got := after.Sync.Receipts["next"].CommittedCursor; committed && got != sequence+1 || !committed && got != 0 {
				t.Fatalf("unexpected cursor %d for the interrupted command", got)
			}
		})
	}
}

func TestStartupRecoversDatabaseWithDifferentEventAtConfirmedSequence(t *testing.T) {
	dir := t.TempDir()
	store, err := openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	before, sequence := store.Snapshot()
	if _, err := store.db.Exec(`UPDATE events SET body=json_set(body,'$.event_id',?) WHERE seq=?`, ID(), sequence); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	after, _ := reopened.Snapshot()
	if after.Sync.EnvironmentID != before.Sync.EnvironmentID || after.Sync.DataEpoch == before.Sync.DataEpoch || after.EnvironmentHold == "" {
		t.Fatalf("startup accepted a different database head at sequence %d: %+v", sequence, after.Sync)
	}
}

func TestRestoreFreezesCommittedPendingSyncCheckpoint(t *testing.T) {
	dir := t.TempDir()
	store, err := openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	backup := filepath.Join(t.TempDir(), "backup.sqlite")
	if _, err := store.db.Exec("VACUUM INTO ?", backup); err != nil {
		t.Fatal(err)
	}
	leaveCommittedCheckpointPending(t, store, func(st *State) error {
		st.Sync.Name = "changed after backup"
		return nil
	})
	before, sequence := store.Snapshot()
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := RestoreDatabase(dir, backup); err != nil {
		t.Fatal(err)
	}
	recoveryID, err := readRestoreMarker(dir)
	if err != nil || recoveryID == "" {
		t.Fatalf("missing recovery marker: %q, %v", recoveryID, err)
	}
	frozen, err := readSyncCheckpoint(restoreWatermarkPath(dir, recoveryID))
	if err != nil || frozen.Sequence != sequence || frozen.DataEpoch != before.Sync.DataEpoch || frozen.EventID == "" {
		t.Fatalf("frozen source watermark does not identify the latest commit: %+v, %v", frozen, err)
	}
	reopened, err := openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	after, _ := reopened.Snapshot()
	if after.Sync.RecoveryID != recoveryID || after.Sync.DataEpoch != recoveryID || after.EnvironmentHold == "" {
		t.Fatalf("explicit restore did not switch epochs: %+v", after.Sync)
	}
}

func leaveCommittedCheckpointPending(t *testing.T, store *Store, update func(*State) error) {
	t.Helper()
	confirmed := filepath.Join(store.directory.Location, syncCheckpointFile)
	old, err := os.ReadFile(confirmed)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Update("test.pending", "", "", update); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(confirmed, filepath.Join(store.directory.Location, pendingSyncCheckpointFile)); err != nil {
		t.Fatal(err)
	}
	if err := writePrivateFile(confirmed, old); err != nil {
		t.Fatal(err)
	}
}
