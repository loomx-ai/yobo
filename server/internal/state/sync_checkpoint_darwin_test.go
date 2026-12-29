package state

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestRestartAfterMacOSDeviceRenumbering(t *testing.T) {
	for _, pending := range []bool{false, true} {
		stage := "confirmed"
		if pending {
			stage = "pending"
		}
		t.Run(stage, func(t *testing.T) {
			dir := t.TempDir()
			store, err := openTestStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			if err := store.Update("test.paired", "", "", func(st *State) error {
				st.Sync.PeerEnabled = true
				st.Sync.PeerGroupID = ID()
				st.SetMigrationOwner("bot", MigrationOwner{Identity: "source/chat", Version: 1, Phase: "active",
					Address: MigrationAddress{Environment: st.Sync.EnvironmentID, Bot: "bot", Conversation: "chat"}, Proof: "verified"})
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if pending {
				leaveCommittedCheckpointPending(t, store, func(st *State) error {
					st.Sync.Name = "new name"
					return nil
				})
			}
			before, _ := store.ReadOnly()
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			// The volume, directory and SQLite head survive a reboot, but macOS
			// can enumerate disks in a different order on the next mount.
			for _, name := range []string{syncCheckpointFile, pendingSyncCheckpointFile} {
				if name == pendingSyncCheckpointFile && !pending {
					continue
				}
				path := filepath.Join(dir, name)
				w, err := readSyncCheckpoint(path)
				if err != nil {
					t.Fatal(err)
				}
				w.Device += 2
				raw, err := json.Marshal(w)
				if err != nil {
					t.Fatal(err)
				}
				if err := writePrivateFile(path, raw); err != nil {
					t.Fatal(err)
				}
			}
			reopened, err := openTestStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			after, _ := reopened.ReadOnly()
			if after.Sync.EnvironmentID != before.Sync.EnvironmentID || after.Sync.DataEpoch != before.Sync.DataEpoch ||
				after.Sync.PeerGroupID != before.Sync.PeerGroupID || !after.Sync.PeerEnabled ||
				after.MigrationLocked("bot") || after.EnvironmentHold != "" {
				t.Fatalf("reboot changed identity=%t, ownership=%s, hold=%q",
					after.Sync.EnvironmentID != before.Sync.EnvironmentID, after.Sync.MigrationOwners["bot"].Phase, after.EnvironmentHold)
			}
		})
	}
}
