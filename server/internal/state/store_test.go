package state

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"yobo/server/internal/bots"
)

func TestHistoryLeaseRenewsOnlyWhileActiveAndReleasesItsManifest(t *testing.T) {
	s, err := openTestStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	err = s.ReadSync(func(r SyncReader) error {
		snapshot, err := r.CreateHistory("phone", "conversation", false)
		if err != nil {
			return err
		}
		oldExpiry := time.Now().Add(2 * time.Minute).Unix()
		if _, err := s.db.Exec("UPDATE sync_snapshots SET expires=? WHERE id=?", oldExpiry, snapshot.ID); err != nil {
			return err
		}
		snapshot.Expires = oldExpiry
		if err := r.RenewHistory(snapshot); err != nil {
			return err
		}
		renewed, err := r.History(snapshot.ID, "phone", "conversation")
		if err != nil {
			return err
		}
		if renewed.Expires <= oldExpiry {
			t.Fatal("active snapshot did not renew")
		}
		if err := r.ReleaseHistory(renewed); err != nil {
			return err
		}
		_, err = r.History(snapshot.ID, "phone", "conversation")
		if !errors.Is(err, ErrSyncSnapshotExpired) {
			t.Fatal("released snapshot can still be read")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRestoreDatabaseURI(t *testing.T) {
	for path, want := range map[string]string{
		"D:/Yobo data/backup #1%.sqlite": "file:///D:/Yobo%20data/backup%20%231%25.sqlite?mode=ro",
		"/home/example/yobo.sqlite":      "file:///home/example/yobo.sqlite?mode=ro",
		"//server/share/backup.sqlite":   "file:////server/share/backup.sqlite?mode=ro",
	} {
		if got := restoreDatabaseURI(path); got != want {
			t.Errorf("backup URI for %q = %q, want %q", path, got, want)
		}
	}
}

func TestRestoreRotatesDataEpochAndQuarantinesOldWork(t *testing.T) {
	dir := t.TempDir()
	s, err := openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Update("test.queued", "", "", func(st *State) error {
		st.Sync.Enabled = true
		st.Sync.Devices = map[string]SyncDevice{"phone": {ID: "phone", ShareEpoch: st.Sync.ShareEpoch}}
		st.Runs = append(st.Runs, Run{ID: "r", Status: "queued", StartState: "not_started"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	before, _ := s.Snapshot()
	backup := filepath.Join(dir, "snapshot.sqlite")
	if _, err := s.db.Exec("VACUUM INTO ?", backup); err != nil {
		t.Fatal(err)
	}
	if err := s.Update("test.executed", "", "", func(st *State) error {
		st.Runs[0].Status = "completed"
		st.Sync.CloseSharing()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := RestoreDatabase(dir, backup); err != nil {
		t.Fatal(err)
	}
	s, err = openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	after, _ := s.Snapshot()
	if after.Sync.EnvironmentID != before.Sync.EnvironmentID || after.Sync.DataEpoch == before.Sync.DataEpoch ||
		after.Sync.Enabled || len(after.Sync.Devices) != 0 || after.EnvironmentHold == "" || after.Runs[0].StartState == "not_started" {
		t.Fatalf("restore reactivated old work or authority: %+v", after.Sync)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	last, _ := again.Snapshot()
	if last.Sync.DataEpoch != after.Sync.DataEpoch || last.Sync.RecoveryID != after.Sync.RecoveryID {
		t.Fatal("ordinary recovery restart changed epoch")
	}
}

func TestRestoreRejectsUndecodableStateBeforeReplacingDatabase(t *testing.T) {
	dir := t.TempDir()
	store, err := openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	before, _ := store.Snapshot()
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "yobo.sqlite")
	original, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}

	backup := filepath.Join(t.TempDir(), "malformed.sqlite")
	db, err := sql.Open("sqlite", backup)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE state (id INTEGER PRIMARY KEY, body TEXT NOT NULL);
		INSERT INTO state VALUES (1, '{"runs":"malformed"}')`)
	if err := errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
	if err := RestoreDatabase(dir, backup); err == nil {
		t.Error("restore accepted a backup that the host cannot decode")
	}
	current, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(original, current) {
		t.Errorf("invalid backup changed the current database: %v", err)
	}
	if marker, err := readRestoreMarker(dir); err != nil || marker != "" {
		t.Errorf("invalid backup entered pending recovery: %q, %v", marker, err)
	}
	store, err = openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	after, _ := store.Snapshot()
	if after.Sync.EnvironmentID != before.Sync.EnvironmentID || after.Sync.DataEpoch != before.Sync.DataEpoch || after.EnvironmentHold != "" {
		t.Fatalf("invalid backup changed the startup identity or recovery status: %+v", after.Sync)
	}
}

func TestStartupFinishesAnInterruptedBackupRestore(t *testing.T) {
	dir := t.TempDir()
	s, err := openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	before, _ := s.Snapshot()
	backup := filepath.Join(t.TempDir(), "backup.sqlite")
	if _, err := s.db.Exec("VACUUM INTO ?", backup); err != nil {
		t.Fatal(err)
	}
	if err := s.Update("test.after_backup", "", "", func(st *State) error {
		st.Runs = append(st.Runs, Run{ID: "created-after-backup", Status: "completed"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	recoveryID := ID()
	if err := copyBackup(backup, pendingRestorePath(dir, recoveryID)); err != nil {
		t.Fatal(err)
	}
	if err := writePrivateFile(filepath.Join(dir, restoreMarker), []byte(recoveryID)); err != nil {
		t.Fatal(err)
	}
	interrupted := errors.New("startup interrupted before committing recovery")
	first, err := Open(dir, func() State { return State{} }, func(st *State) error {
		if st.Sync.RecoveryID != recoveryID || st.Sync.EnvironmentID != before.Sync.EnvironmentID || len(st.Runs) != 0 {
			t.Errorf("startup saw the wrong database or recovery: runs=%+v sync=%+v", st.Runs, st.Sync)
		}
		return interrupted
	})
	if first != nil {
		_ = first.Close()
	}
	if !errors.Is(err, interrupted) {
		t.Fatalf("expected first startup to stop during recovery, got %v", err)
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
		if st.Sync.RecoveryID != recoveryID || st.Sync.DataEpoch != recoveryID || st.Sync.EnvironmentID != before.Sync.EnvironmentID ||
			st.EnvironmentHold == "" || len(st.Runs) != 0 {
			t.Fatalf("restart did not finish the same restore: runs=%+v sync=%+v", st.Runs, st.Sync)
		}
	}
}

func TestStartupRetainsCurrentDatabaseWithInvalidStagedBackup(t *testing.T) {
	t.Run("external ownership migration", func(t *testing.T) {
		assertInvalidStagedBackupRetained(t, func(t *testing.T, path string) {
			dir, _ := automaticRestoreFixture(t, "migration-rollback")
			source := filepath.Join(dir, "yobo.sqlite")
			if err := RestoreDatabase(t.TempDir(), source); err == nil {
				t.Fatal("explicit restore accepted external migration ownership")
			}
			if err := os.Rename(source, path); err != nil {
				t.Fatal(err)
			}
		})
	})
	t.Run("missing state", func(t *testing.T) {
		assertInvalidStagedBackupRetained(t, func(t *testing.T, path string) {
			staged, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			_, err = staged.Exec("DELETE FROM state")
			if err := errors.Join(err, staged.Close()); err != nil {
				t.Fatal(err)
			}
		})
	})
	t.Run("damaged event page with readable state", func(t *testing.T) {
		assertInvalidStagedBackupRetained(t, corruptStagedEventPage)
	})
}

func corruptStagedEventPage(t *testing.T, path string) {
	t.Helper()
	staged, err := openRestoreReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	var pageSize, rootPage int64
	if err := staged.QueryRow(`SELECT page_size,rootpage FROM pragma_page_size,sqlite_schema WHERE name='events'`).Scan(&pageSize, &rootPage); err != nil {
		_ = staged.Close()
		t.Fatal(err)
	}
	if err := staged.Close(); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Invalidate the B-tree page type while leaving the state table intact.
	_, err = file.WriteAt([]byte{0}, (rootPage-1)*pageSize)
	if err := errors.Join(err, file.Close()); err != nil {
		t.Fatal(err)
	}
	staged, err = openRestoreReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	defer staged.Close()
	if _, err := readRestoreState(staged); err != nil {
		t.Fatalf("fixture did not preserve readable state: %v", err)
	}
}

func assertInvalidStagedBackupRetained(t *testing.T, damage func(*testing.T, string)) {
	t.Helper()
	dir := t.TempDir()
	store, err := openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "backup.sqlite")
	if err := store.Update("test.history", "", "", func(st *State) error {
		st.Runs = append(st.Runs, Run{ID: "recorded-run", Status: "completed"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec("VACUUM INTO ?", backup); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "yobo.sqlite")
	original, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	recoveryID := ID()
	pending := pendingRestorePath(dir, recoveryID)
	if err := copyBackup(backup, pending); err != nil {
		t.Fatal(err)
	}
	damage(t, pending)
	if err := writePrivateFile(filepath.Join(dir, restoreMarker), []byte(recoveryID)); err != nil {
		t.Fatal(err)
	}
	if store, err := openTestStore(dir); err == nil {
		_ = store.Close()
		t.Error("startup accepted an invalid staged backup")
	}
	current, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(current, original) {
		t.Errorf("startup replaced the current database: %v", err)
	}
	if _, err := os.Stat(pending); err != nil {
		t.Errorf("startup discarded the staged database: %v", err)
	}
	if id, err := readRestoreMarker(dir); err != nil || id != recoveryID {
		t.Fatalf("startup discarded the recovery ID: %q, %v", id, err)
	}
	if err := RestoreDatabase(dir, backup); err != nil {
		t.Fatal(err)
	}
	store, err = openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	after, _ := store.Snapshot()
	if after.Sync.RecoveryID != recoveryID || after.Sync.DataEpoch != recoveryID || after.EnvironmentHold == "" ||
		len(after.Runs) != 1 || after.Runs[0].ID != "recorded-run" {
		t.Fatal("retry did not restore the history under the original recovery ID")
	}
}

func TestRestoreSupersedesCommittedRestoreWithPendingMarker(t *testing.T) {
	dir := t.TempDir()
	store, err := openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	original, _ := store.Snapshot()
	backups := t.TempDir()
	first := filepath.Join(backups, "first.sqlite")
	second := filepath.Join(backups, "second.sqlite")
	if _, err := store.db.Exec("VACUUM INTO ?", first); err != nil {
		t.Fatal(err)
	}
	if err := store.Update("test.second_backup", "", "", func(st *State) error {
		st.Runs = append(st.Runs, Run{ID: "second-backup", Status: "completed"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec("VACUUM INTO ?", second); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := RestoreDatabase(dir, first); err != nil {
		t.Fatal(err)
	}
	firstRecovery, err := readRestoreMarker(dir)
	if err != nil || firstRecovery == "" {
		t.Fatalf("first recovery ID missing: %q, %v", firstRecovery, err)
	}
	child := exec.Command(os.Args[0], "-test.run=^TestRestoreCommittedWALProcess$")
	child.Env = append(os.Environ(), "YOBO_TEST_RESTORE_WAL_DIR="+dir)
	if output, err := child.CombinedOutput(); err != nil {
		t.Fatalf("could not leave a committed WAL: %v\n%s", err, output)
	}
	wal, err := os.Stat(filepath.Join(dir, "yobo.sqlite-wal"))
	if err != nil || wal.Size() == 0 {
		t.Fatalf("child did not leave a WAL with committed frames: %v", err)
	}
	if err := RestoreDatabase(dir, second); err != nil {
		t.Fatal(err)
	}
	store, err = openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	last, _ := store.Snapshot()
	if len(last.Runs) != 1 || last.Runs[0].ID != "second-backup" {
		t.Fatalf("the current database did not come from the second backup: %+v", last.Runs)
	}
	if last.Sync.RecoveryID == firstRecovery || last.Sync.DataEpoch != last.Sync.RecoveryID ||
		last.Sync.EnvironmentID != original.Sync.EnvironmentID || last.EnvironmentHold == "" {
		t.Fatalf("the second restore did not start an independent recovery: %+v", last.Sync)
	}
}

func TestRestoreCommittedWALProcess(t *testing.T) {
	dir := os.Getenv("YOBO_TEST_RESTORE_WAL_DIR")
	if dir == "" {
		return
	}
	store, err := openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := store.Snapshot()
	if st.Sync.RecoveryID == "" || len(st.Runs) != 0 {
		t.Fatal("the child did not complete the first restore")
	}
	// Recreate termination after the recovery transaction but before marker cleanup.
	if err := writePrivateFile(filepath.Join(dir, restoreMarker), []byte(st.Sync.RecoveryID)); err != nil {
		t.Fatal(err)
	}
	os.Exit(0)
}

func TestStartupRetainsPendingRestoreWhenTheDatabaseIsMissing(t *testing.T) {
	dir := t.TempDir()
	recoveryID := ID()
	if err := writePrivateFile(filepath.Join(dir, restoreMarker), []byte(recoveryID)); err != nil {
		t.Fatal(err)
	}
	if store, err := openTestStore(dir); err == nil {
		_ = store.Close()
		t.Fatal("startup accepted a pending restore with no database")
	}
	if id, err := readRestoreMarker(dir); err != nil || id != recoveryID {
		t.Fatalf("startup discarded the pending restore: %q, %v", id, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "yobo.sqlite")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("startup created a database during the pending restore: %v", err)
	}
}

func TestStartupRetainsPendingRestoreWhenCurrentDatabaseIsEmpty(t *testing.T) {
	dir := t.TempDir()
	recoveryID := ID()
	if err := writePrivateFile(filepath.Join(dir, restoreMarker), []byte(recoveryID)); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "yobo.sqlite")
	if err := os.WriteFile(target, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if store, err := openTestStore(dir); err == nil {
		_ = store.Close()
		t.Fatal("startup accepted an empty database for the pending restore")
	}
	if id, err := readRestoreMarker(dir); err != nil || id != recoveryID {
		t.Fatalf("startup discarded the pending restore: %q, %v", id, err)
	}
	if info, err := os.Stat(target); err != nil || info.Size() != 0 {
		t.Fatalf("startup modified the empty database during the pending restore: %v", err)
	}
	backupDir := t.TempDir()
	backupStore, err := openTestStore(backupDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := backupStore.Close(); err != nil {
		t.Fatal(err)
	}
	if err := RestoreDatabase(dir, filepath.Join(backupDir, "yobo.sqlite")); err != nil {
		t.Fatalf("could not resume the pending recovery using a valid backup: %v", err)
	}
	store, err := openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	st, _ := store.Snapshot()
	if st.Sync.RecoveryID != recoveryID || st.EnvironmentHold == "" {
		t.Fatalf("the valid backup did not resume the pending recovery: %+v", st.Sync)
	}

}

func openTestStore(dir string) (*Store, error) {
	return Open(dir, func() State { return State{} }, func(*State) error { return nil })
}

func TestUpgradeRequiresFreshFullAccessAndReminderDisclosureOnce(t *testing.T) {
	dir := t.TempDir()
	open := func() *Store {
		t.Helper()
		store, err := openTestStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		return store
	}
	store := open()
	if err := store.Update("test.legacy", "", "", func(st *State) error {
		st.AccessDefaultsUpdated = false
		st.Bots = []bots.Bot{{ID: "first", ApprovalMode: "full"}, {ID: "second", ApprovalMode: "auto"}}
		st.Runs = []Run{{ID: "history", Status: "completed", ApprovalMode: "full"}}
		st.Assistant.Enabled, st.Assistant.Introduced = true, true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	store.Close()
	store = open()
	current, _ := store.Snapshot()
	if current.Bots[0].ApprovalMode != "ask" || current.Bots[1].ApprovalMode != "auto" || current.Runs[0].ApprovalMode != "full" ||
		!current.Assistant.Enabled || current.Assistant.Introduced {
		t.Fatal("upgrade did not preserve history and require fresh authorization")
	}
	if err := store.Update("test.authorized", "", "", func(st *State) error {
		st.Bots[0].ApprovalMode = "full"
		st.Assistant.Introduced = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	store.Close()
	store = open()
	defer store.Close()
	current, _ = store.Snapshot()
	if current.Bots[0].ApprovalMode != "full" || !current.Assistant.Introduced {
		t.Fatal("restart lost authorization after upgrade")
	}
}

func TestLegacyDeviceAuthorizationsKeepTheirOriginalVersionAfterRestart(t *testing.T) {
	dir := t.TempDir()
	open := func() *Store {
		t.Helper()
		s, err := openTestStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	s := open()
	const legacyVersion = 9
	if err := s.Update("test.legacy_device", "", "", func(st *State) error {
		st.Sync.Enabled = true
		st.Sync.AuthorizationVersion = legacyVersion
		st.Sync.Devices = map[string]SyncDevice{
			"first": {ID: "first", ShareEpoch: st.Sync.ShareEpoch,
				Bots: map[string][]string{"bot": {SyncView, "export_history", SyncSend, "import_history", SyncFiles}}},
			"second": {ID: "second", ShareEpoch: st.Sync.ShareEpoch},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s = open()
	if err := s.Update("test.update_device", "", "", func(st *State) error {
		d := st.Sync.Devices["second"]
		if d.AuthorizationVersion != legacyVersion {
			t.Fatalf("legacy version changed: %d", d.AuthorizationVersion)
		}
		st.Sync.SetDeviceGrant(d)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s = open()
	st, _ := s.Snapshot()
	if st.Sync.AuthorizationVersion != legacyVersion+1 || st.Sync.Devices["first"].AuthorizationVersion != legacyVersion ||
		st.Sync.Devices["second"].AuthorizationVersion != legacyVersion+1 {
		t.Fatalf("directory and device authorization versions did not persist: %+v", st.Sync.Devices)
	}
	if got := st.Sync.Devices["first"].Permissions("bot"); !slices.Equal(got, []string{SyncView, SyncSend, SyncFiles}) {
		t.Fatalf("unexpected permissions after retiring history copy: %v", got)
	}
}

func TestStoreOwnershipAndFutureVersion(t *testing.T) {
	dir := t.TempDir()
	s, err := openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if other, err := openTestStore(dir); err == nil {
		other.Close()
		t.Fatal("second writer accepted")
	}
	if _, err := s.db.Exec("PRAGMA user_version=100"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if other, err := openTestStore(dir); err == nil {
		other.Close()
		t.Fatal("future database accepted")
	}
}

func TestSchemaMigrationBackup(t *testing.T) {
	dir := t.TempDir()
	s, err := openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TRIGGER require_entity_schema; DROP TABLE history_rows; DROP TABLE run_activity; UPDATE state SET body=json_remove(body,'$.history'); PRAGMA user_version=1`); err != nil {
		s.Close()
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	files, err := filepath.Glob(filepath.Join(dir, "yobo.pre-connectors-*.sqlite"))
	if err != nil || len(files) != 1 {
		t.Fatalf("migration backup missing: %v, %v", files, err)
	}
	var version int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != entityVersion {
		t.Fatalf("version not committed: %d, %v", version, err)
	}
}

func TestRestoreRetainsRelayRetirementsAfterTheBackup(t *testing.T) {
	dir := t.TempDir()
	s, err := openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	backup := filepath.Join(dir, "before-sharing.sqlite")
	if _, err := s.db.Exec("VACUUM INTO ?", backup); err != nil {
		t.Fatal(err)
	}
	var retired, current string
	if err := s.Update("test.shared", "", "", func(st *State) error {
		st.Sync.Enabled, st.Sync.OwnerSubject, st.Sync.HostPublicKey = true, "owner", "key"
		retired = st.Sync.ShareEpoch
		st.Sync.CloseSharing()
		st.Sync.Enabled, st.Sync.OwnerSubject = true, "new-owner"
		current = st.Sync.ShareEpoch
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := RestoreDatabase(dir, backup); err != nil {
		t.Fatal(err)
	}
	reopened, err := openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	st, _ := reopened.Snapshot()
	queue := st.Sync.RelayRetirements
	if st.Sync.Enabled || len(queue) != 2 || queue[0].Epoch != retired || queue[1].Epoch != current {
		t.Fatalf("restore discarded or duplicated relay retirements: %+v", st.Sync)
	}
}

func TestClonedDirectoryDiscardsIdentityAuthorityAndRetirementQueue(t *testing.T) {
	source := t.TempDir()
	original, err := openTestStore(source)
	if err != nil {
		t.Fatal(err)
	}
	defer original.Close()
	if err := original.Update("test.offline.host", "", "", func(st *State) error {
		st.Sync.Enabled, st.Sync.OwnerSubject, st.Sync.HostPublicKey = true, "owner", "key"
		st.Sync.Devices = map[string]SyncDevice{"phone": {ID: "phone", ShareEpoch: st.Sync.ShareEpoch}}
		st.Sync.queueRelayRetirement(ID(), time.Now().Unix())
		st.Runs = append(st.Runs, Run{ID: "queued", Status: "queued", StartState: "not_started"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	before, _ := original.Snapshot()
	clone := t.TempDir()
	if _, err := original.db.Exec("VACUUM INTO ?", filepath.Join(clone, "yobo.sqlite")); err != nil {
		t.Fatal(err)
	}
	watermark, err := os.ReadFile(filepath.Join(source, "host-watermark"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(clone, "host-watermark"), watermark, 0600); err != nil {
		t.Fatal(err)
	}
	store, err := openTestStore(clone)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	state, _ := store.Snapshot()
	if state.Sync.EnvironmentID == before.Sync.EnvironmentID || state.Sync.DataEpoch == before.Sync.DataEpoch ||
		state.Sync.ShareEpoch == before.Sync.ShareEpoch || state.Sync.HostPublicKey != "" || state.Sync.Enabled ||
		len(state.Sync.Devices) != 0 || len(state.Sync.RelayRetirements) != 0 || state.EnvironmentHold == "" ||
		state.Runs[0].StartState == "not_started" {
		t.Fatalf("cloned directory inherited identity or execution authority: %+v", state.Sync)
	}
	after, _ := original.Snapshot()
	if !after.Sync.Enabled || after.Sync.HostPublicKey != before.Sync.HostPublicKey || len(after.Sync.RelayRetirements) != 1 {
		t.Fatal("opening clone affected the source environment")
	}
}
