package state

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRestorePreservesUnreadableCurrentDatabaseAndWAL(t *testing.T) {
	for _, interrupted := range []bool{false, true} {
		name := "explicit_restore"
		if interrupted {
			name = "interrupted_after_detaching_WAL"
		}
		t.Run(name, func(t *testing.T) {
			dir, backup, environment, originals := unreadableRestoreFixture(t)
			id := ""
			if interrupted {
				id = ID()
				stage := t.TempDir()
				if err := archiveCorruptDatabase(dir, filepath.Join(dir, "yobo.sqlite"), stage, id); err != nil {
					t.Fatal(err)
				}
				if err := copyBackup(backup, pendingRestorePath(dir, id)); err != nil {
					t.Fatal(err)
				}
				if err := writePrivateFile(filepath.Join(dir, restoreMarker), []byte(id)); err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(filepath.Join(dir, "yobo.sqlite-wal")); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := RestoreDatabase(dir, backup); err != nil {
					t.Fatal(err)
				}
				var err error
				id, err = readRestoreMarker(dir)
				if err != nil || id == "" {
					t.Fatalf("missing recovery marker: %q, %v", id, err)
				}
			}
			for range 2 {
				store, err := openTestStore(dir)
				if err != nil {
					t.Fatal(err)
				}
				after, _ := store.Snapshot()
				if err := store.Close(); err != nil {
					t.Fatal(err)
				}
				if after.Sync.EnvironmentID != environment || after.Sync.DataEpoch != id || after.Sync.RecoveryID != id ||
					after.Sync.Enabled || len(after.Sync.Devices) != 0 || after.EnvironmentHold == "" || len(after.Runs) != 1 ||
					after.Runs[0].StartState != "intent_saved" || after.Runs[0].RecoveryDispatch != nil {
					t.Fatalf("restore did not isolate the previous authority and queued work: %+v, runs=%+v", after.Sync, after.Runs)
				}
			}
			archive := corruptRestoreArchive(dir, id)
			info, err := os.Stat(archive)
			if err != nil || !info.IsDir() || runtime.GOOS != "windows" && info.Mode().Perm() != 0700 {
				t.Fatalf("missing private restore archive: %v, %v", info, err)
			}
			for _, name := range []string{"yobo.sqlite", "yobo.sqlite-wal"} {
				data, err := os.ReadFile(filepath.Join(archive, name))
				if err != nil || !bytes.Equal(data, originals[name]) {
					t.Fatalf("restore changed or lost the original %s: %v", name, err)
				}
			}
			for _, suffix := range []string{"-wal", "-shm"} {
				if _, err := os.Stat(filepath.Join(dir, "yobo.sqlite"+suffix)); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("old sidecar is still beside the restored database: %s, %v", suffix, err)
				}
			}
		})
	}
}

func unreadableRestoreFixture(t *testing.T) (dir, backup, environment string, originals map[string][]byte) {
	t.Helper()
	dir = t.TempDir()
	store, err := openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Update("test.before_backup", "", "", func(st *State) error {
		st.Sync.Enabled = true
		st.Sync.Devices = map[string]SyncDevice{"phone": {ID: "phone", ShareEpoch: st.Sync.ShareEpoch}}
		st.Runs = []Run{{ID: "queued", RequestID: "original-request", Status: "queued", StartState: "not_started"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	before, _ := store.Snapshot()
	backup = filepath.Join(t.TempDir(), "backup.sqlite")
	if _, err := store.db.Exec("VACUUM INTO ?", backup); err != nil {
		t.Fatal(err)
	}
	const database = "yobo.sqlite"
	files := []string{database, database + "-wal", database + "-shm"}
	originals = map[string][]byte{}
	for _, name := range files {
		originals[name], err = os.ReadFile(filepath.Join(dir, name))
		if err != nil || len(originals[name]) == 0 {
			t.Fatalf("could not capture %s: %v", name, err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	clear(originals[database][:16])
	clear(originals[database+"-wal"][:32])
	for _, name := range files {
		if err := os.WriteFile(filepath.Join(dir, name), originals[name], 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir, backup, before.Sync.EnvironmentID, originals
}

func TestAutomaticRestoreKeepsItsIDAfterProcessTermination(t *testing.T) {
	for _, scenario := range []string{"rollback", "migration-rollback", "clone", "before-device-sync"} {
		t.Run(scenario, func(t *testing.T) {
			dir, original := automaticRestoreFixture(t, scenario)
			id := killDuringAutomaticRestore(t, dir, "before-checkpoint")
			for _, stage := range []string{"after-checkpoint", "after-commit"} {
				if resumed := killDuringAutomaticRestore(t, dir, stage); resumed != id {
					t.Fatalf("startup at %s used recovery ID %q, want %q", stage, resumed, id)
				}
			}
			for range 2 {
				store, err := openTestStore(dir)
				if err != nil {
					t.Fatal(err)
				}
				st, _ := store.Snapshot()
				if err := store.Close(); err != nil {
					t.Fatal(err)
				}
				if st.Sync.RecoveryID != id || st.Sync.DataEpoch != id || st.EnvironmentHold == "" || st.Sync.Enabled ||
					len(st.Sync.Devices) != 0 || len(st.Runs) != 1 || st.Runs[0].StartState == "not_started" {
					t.Fatalf("restart changed the recovery ID or reopened old authority: %+v, runs=%+v", st.Sync, st.Runs)
				}
				if (scenario == "rollback" || scenario == "migration-rollback") != (st.Sync.EnvironmentID == original) {
					t.Fatalf("unexpected environment identity %q (original %q)", st.Sync.EnvironmentID, original)
				}
				if scenario == "migration-rollback" {
					owner := st.Sync.MigrationOwners["bot"]
					if owner.Phase != "recovery" || owner.Version != 2 || owner.Identity != original+"/conversation" || !st.MigrationLocked("bot") {
						t.Fatalf("lost the newer ownership watermark: %+v", owner)
					}
				}
			}
			if pending, err := readRestoreMarker(dir); err != nil || pending != "" {
				t.Fatalf("completed recovery retained pending marker %q: %v", pending, err)
			}
		})
	}
}

func TestExplicitRestorePreservesDatabaseAfterInterruptedAutomaticRecovery(t *testing.T) {
	dir, _ := automaticRestoreFixture(t, "rollback")
	id := killDuringAutomaticRestore(t, dir, "after-checkpoint")
	selected := t.TempDir()
	store, err := openTestStore(selected)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Update("test.selected_backup", "", "", func(st *State) error {
		st.Runs = []Run{{ID: "selected-run", Status: "queued", StartState: "not_started"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := RestoreDatabase(dir, filepath.Join(selected, "yobo.sqlite")); err != nil {
		t.Fatal(err)
	}
	preserved := filepath.Join(dir, "yobo.interrupted-restore-"+id+".sqlite")
	info, err := os.Stat(preserved)
	if err != nil || !info.Mode().IsRegular() || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("missing private preservation copy: %v, %v", info, err)
	}
	db, err := openRestoreReadOnly(preserved)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var originalRun string
	if err := db.QueryRow(`SELECT json_extract(body, '$.id') FROM history_rows WHERE kind='run' AND ordinal=0`).Scan(&originalRun); err != nil || originalRun != "old-run" {
		t.Fatalf("previous database was not preserved: run=%q, error=%v", originalRun, err)
	}
	if _, err := os.Stat(preRestorePath(dir, id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("preservation copy was registered as execution evidence: %v", err)
	}
	store, err = openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	st, _ := store.Snapshot()
	if st.Sync.RecoveryID != id || st.EnvironmentHold == "" || len(st.Runs) != 1 || st.Runs[0].ID != "selected-run" ||
		st.Runs[0].StartState != "intent_saved" || st.Runs[0].RecoveryDispatch != nil {
		t.Fatalf("the selected database did not resume the same recovery safely: %+v, runs=%+v", st.Sync, st.Runs)
	}
}

func automaticRestoreFixture(t *testing.T, scenario string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	store, err := openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Update("test.before_backup", "", "", func(st *State) error {
		st.Sync.Enabled = true
		st.Sync.Devices = map[string]SyncDevice{"phone": {ID: "phone", ShareEpoch: st.Sync.ShareEpoch}}
		st.Runs = []Run{{ID: "old-run", Status: "queued", StartState: "not_started"}}
		if scenario == "migration-rollback" {
			owner := st.MigrationOwner("bot", "conversation")
			owner.MigrationID, owner.Version = "m", 1
			st.SetMigrationOwner("bot", owner)
			st.SaveMigration(Migration{ID: "m", Identity: owner.Identity, Phase: "published", Target: owner.Address, Version: 1})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	original, _ := store.Snapshot()
	switch scenario {
	case "rollback", "migration-rollback":
		backup := filepath.Join(dir, "before.sqlite")
		if _, err := store.db.Exec("VACUUM INTO ?", backup); err != nil {
			t.Fatal(err)
		}
		if err := store.Update("test.after_backup", "", "", func(st *State) error {
			st.Runs[0].Status = "completed"
			if scenario == "migration-rollback" {
				owner := st.Sync.MigrationOwners["bot"]
				owner.Phase, owner.Version = "retired", 2
				st.SetMigrationOwner("bot", owner)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(backup, filepath.Join(dir, "yobo.sqlite")); err != nil {
			t.Fatal(err)
		}
	case "clone":
		clone := t.TempDir()
		if _, err := store.db.Exec("VACUUM INTO ?", filepath.Join(clone, "yobo.sqlite")); err != nil {
			t.Fatal(err)
		}
		watermark, err := os.ReadFile(filepath.Join(dir, "host-watermark"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(clone, "host-watermark"), watermark, 0600); err != nil {
			t.Fatal(err)
		}
		dir = clone
	case "before-device-sync":
		if _, err := store.db.Exec(`DROP TRIGGER require_device_sync_schema;
			DROP TRIGGER require_entity_schema;
 UPDATE state SET body=json_set(json_remove(body,'$.deviceSync','$.history'),'$.runs',json((SELECT json_group_array(json(body)) FROM history_rows WHERE kind='run' ORDER BY ordinal)));
 DROP TABLE history_rows; DROP TABLE run_activity; PRAGMA user_version=4;`); err != nil {
			t.Fatal(err)
		}
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(dir, "host-watermark")); err != nil {
			t.Fatal(err)
		}
	}
	return dir, original.Sync.EnvironmentID
}

const restoreCrashTimeout = 15 * time.Second

func killDuringAutomaticRestore(t *testing.T, dir, stage string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), restoreCrashTimeout)
	defer cancel()
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAutomaticRestoreCrashProcess$")
	child.Env = append(os.Environ(), "YOBO_TEST_AUTO_RESTORE_DIR="+dir, "YOBO_TEST_AUTO_RESTORE_STAGE="+stage)
	output, err := child.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || ctx.Err() != nil ||
		(runtime.GOOS == "windows" && exit.ExitCode() != 1) ||
		(runtime.GOOS != "windows" && exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL) {
		t.Fatalf("expected forced termination %s, got %v\n%s", stage, err, output)
	}
	line := strings.TrimSpace(string(output))
	id, ok := strings.CutPrefix(line, "recovery=")
	pending, err := readRestoreMarker(dir)
	if !ok || pending == "" || pending != id || err != nil {
		t.Fatalf("interrupted recovery %s did not persist its ID: child=%q, marker=%q, error=%v", stage, output, pending, err)
	}
	return id
}

func TestAutomaticRestoreCrashProcess(t *testing.T) {
	dir := os.Getenv("YOBO_TEST_AUTO_RESTORE_DIR")
	if dir == "" {
		return
	}
	crash := func(id string) {
		fmt.Printf("recovery=%s\n", id)
		process, err := os.FindProcess(os.Getpid())
		if err != nil {
			t.Fatal(err)
		}
		if err := process.Kill(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(restoreCrashTimeout)
		t.Fatal("child survived forced termination")
	}
	stage := os.Getenv("YOBO_TEST_AUTO_RESTORE_STAGE")
	store, err := Open(dir, func() State { return State{} }, func(st *State) error {
		if st.Sync.RecoveryID == "" || st.EnvironmentHold == "" {
			return errors.New("startup did not enter recovery")
		}
		if stage == "after-commit" {
			return nil
		}
		if stage == "after-checkpoint" {
			directory, err := identifyDirectory(dir)
			if err != nil {
				return err
			}
			checkpoint := &Store{directory: directory}
			// Stage the watermark as startup would just before committing the recovery.
			db, err := openRestoreReadOnly(filepath.Join(dir, "yobo.sqlite"))
			if err != nil {
				return err
			}
			var sequence int64
			err = db.QueryRow("SELECT COALESCE(MAX(seq),0) FROM events").Scan(&sequence)
			if err := errors.Join(err, db.Close()); err != nil {
				return err
			}
			if err := checkpoint.stageSyncCheckpoint(st.Sync, sequence+1, ID()); err != nil {
				return err
			}
		}
		crash(st.Sync.RecoveryID)
		return nil
	})
	if stage == "after-commit" && err == nil {
		// Recreate the marker as it was between the commit and cleanup,
		// then terminate without closing the live WAL.
		st, _ := store.ReadOnly()
		if err := writePrivateFile(filepath.Join(dir, restoreMarker), []byte(st.Sync.RecoveryID)); err != nil {
			t.Fatal(err)
		}
		crash(st.Sync.RecoveryID)
	}
	if store != nil {
		_ = store.Close()
	}
	t.Fatalf("child survived the recovery interruption: %v", err)
}
