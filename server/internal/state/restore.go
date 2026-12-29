package state

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"yobo/server/internal/platform"
)

const restoreMarker = "restore-pending"

// RestoreDatabase runs only from the local command line while the service is
// stopped. The marker survives replacement and is consumed by normal startup.
func RestoreDatabase(dir, source string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "service.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := platform.TryLock(lock); err != nil {
		return errors.New("Stop the Yobo service before restoring a backup.")
	}
	defer platform.Unlock(lock)
	id, err := readRestoreMarker(dir)
	if err != nil {
		return err
	}
	source, err = filepath.Abs(source)
	if err != nil {
		return err
	}
	sourceInfo, err := os.Stat(source)
	if err != nil || !sourceInfo.Mode().IsRegular() {
		return errors.New("The SQLite backup is unavailable.")
	}
	target := filepath.Join(dir, "yobo.sqlite")
	targetInfo, err := os.Stat(target)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if targetInfo != nil && os.SameFile(sourceInfo, targetInfo) {
		return errors.New("Choose a backup separate from the current database.")
	}
	stage, err := os.MkdirTemp(dir, ".restore-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	restored := filepath.Join(stage, "database.sqlite")
	if err := copyBackup(source, restored); err != nil {
		return err
	}
	if targetInfo != nil {
		corrupt, err := currentDatabaseIsCorrupt(target)
		if err != nil {
			return err
		}
		if corrupt {
			id = ID()
			if err := archiveCorruptDatabase(dir, target, stage, id); err != nil {
				return err
			}
		} else {
			id, err = prepareCurrentDatabase(dir, target, id, stage)
			if err != nil {
				return err
			}
		}
	} else if id == "" {
		id = ID()
	}
	if err := syncRestoreFile(restored); err != nil {
		return err
	}
	if err := platform.Rename(restored, pendingRestorePath(dir, id)); err != nil {
		return err
	}
	// Persist the staged backup before publishing the marker so startup can
	// finish the replacement after any interruption.
	if err := syncDirectory(dir); err != nil {
		return err
	}
	if err := writePrivateFile(filepath.Join(dir, restoreMarker), []byte(id)); err != nil {
		return err
	}
	return promotePendingRestore(dir, id)
}

func prepareCurrentDatabase(dir, target, pendingID, stage string) (id string, err error) {
	db, err := sql.Open("sqlite", target)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	var committed, hasState bool
	if pendingID != "" {
		var hasStateTable bool
		if err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='state')`).Scan(&hasStateTable); err != nil {
			return "", err
		}
		if hasStateTable {
			if err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM state WHERE id=1),
				EXISTS(SELECT 1 FROM state WHERE id=1 AND json_extract(body, '$.deviceSync.recoveryId') = ?)`, pendingID).Scan(&hasState, &committed); err != nil {
				return "", err
			}
		}
	}
	id = pendingID
	if id == "" || committed {
		if err := confirmPreRestoreCheckpoint(dir, db, pendingID); err != nil {
			return "", err
		}
		id = ID()
		backup := preRestorePath(dir, id)
		if _, err := db.Exec("VACUUM INTO ?", backup); err != nil {
			return "", err
		}
		if err := syncRestoreFile(backup); err != nil {
			return "", err
		}
		// Retain the last confirmed watermark with the frozen source database.
		watermark, err := os.ReadFile(filepath.Join(dir, syncCheckpointFile))
		if err == nil {
			if err := writePrivateFile(restoreWatermarkPath(dir, id), watermark); err != nil {
				return "", err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	} else if hasState {
		if err := preserveInterruptedRestore(dir, id, stage, db); err != nil {
			return "", err
		}
	}
	// The current WAL belongs to the old main file even when a marker exists.
	var busy, frames, checkpointed int
	if err := db.QueryRow("PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &frames, &checkpointed); err != nil {
		return "", err
	}
	if busy != 0 {
		return "", errors.New("Could not checkpoint the current Yobo database before restoring.")
	}
	return id, nil
}

func confirmPreRestoreCheckpoint(dir string, db *sql.DB, recoveryID string) error {
	if _, err := os.Stat(filepath.Join(dir, pendingSyncCheckpointFile)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	directory, err := identifyDirectory(dir)
	if err != nil {
		return err
	}
	s := Store{directory: directory, db: db}
	var body []byte
	if err := db.QueryRow("SELECT body FROM state WHERE id=1").Scan(&body); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	if s.state, err = readBackupState(db, body); err != nil {
		return err
	}
	if err := db.QueryRow("SELECT COALESCE(MAX(seq),0) FROM events").Scan(&s.sequence); err != nil {
		return err
	}
	_, _, err = s.syncCheckpointForStartup(recoveryID)
	return err
}

func preserveInterruptedRestore(dir, id, stage string, db *sql.DB) error {
	// An automatic marker can predate any retained copy. Keep its database in a
	// separate file because it cannot establish which old work never started.
	preserved := filepath.Join(dir, "yobo.interrupted-restore-"+id+".sqlite")
	for _, path := range []string{preRestorePath(dir, id), preserved} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	staged := filepath.Join(stage, "previous.sqlite")
	if _, err := db.Exec("VACUUM INTO ?", staged); err != nil {
		return err
	}
	if err := os.Chmod(staged, 0600); err != nil {
		return err
	}
	if err := syncRestoreFile(staged); err != nil {
		return err
	}
	if err := platform.Rename(staged, preserved); err != nil {
		return err
	}
	return syncDirectory(dir)
}

var sqliteSidecars = [...]string{"-wal", "-shm", "-journal"}

func currentDatabaseIsCorrupt(target string) (bool, error) {
	db, err := openRestoreReadOnly(target)
	if err != nil {
		return false, err
	}
	var result string
	err = db.QueryRow("PRAGMA quick_check(1)").Scan(&result)
	if closeErr := db.Close(); closeErr != nil {
		return false, errors.Join(err, closeErr)
	}
	if err == nil {
		return result != "ok", nil
	}
	var failure *sqlite.Error
	if errors.As(err, &failure) {
		code := failure.Code() & 0xff
		if code == sqlite3.SQLITE_CORRUPT || code == sqlite3.SQLITE_NOTADB {
			return true, nil
		}
		// Let the read-write connection recover a valid hot rollback journal.
		if failure.Code() == sqlite3.SQLITE_READONLY_ROLLBACK || failure.Code() == sqlite3.SQLITE_READONLY_RECOVERY {
			return false, nil
		}
	}
	return false, err
}

func corruptRestoreArchive(dir, id string) string {
	return filepath.Join(dir, "yobo.corrupt-restore-"+id)
}

func archiveCorruptDatabase(dir, target, stage, id string) error {
	archive := filepath.Join(stage, "corrupt-database")
	if err := os.Mkdir(archive, 0700); err != nil {
		return err
	}
	if err := copyRestoreOriginal(target, archive); err != nil {
		return err
	}
	for _, suffix := range sqliteSidecars {
		if err := copyRestoreOriginal(target+suffix, archive); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := syncDirectory(archive); err != nil {
		return err
	}
	if err := platform.Rename(archive, corruptRestoreArchive(dir, id)); err != nil {
		return err
	}
	return syncDirectory(dir)
}

func copyRestoreOriginal(path, archive string) error {
	original, err := os.Open(path)
	if err != nil {
		return err
	}
	defer original.Close()
	copy, err := os.OpenFile(filepath.Join(archive, filepath.Base(path)), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(copy, original)
	if err == nil {
		err = copy.Sync()
	}
	return errors.Join(err, copy.Close())
}

func detachCorruptDatabaseSidecars(dir, target, id string) error {
	archive := corruptRestoreArchive(dir, id)
	if _, err := os.Stat(filepath.Join(archive, filepath.Base(target))); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	for _, suffix := range sqliteSidecars {
		path := target + suffix
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		if _, err := os.Stat(filepath.Join(archive, filepath.Base(path))); err != nil {
			return fmt.Errorf("Could not verify the preserved SQLite sidecar: %w", err)
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	return syncDirectory(dir)
}

func syncRestoreFile(path string) error {
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	return errors.Join(file.Sync(), file.Close())
}

func restoreWatermarkPath(dir, id string) string {
	return filepath.Join(dir, "yobo.pre-restore-"+id+".watermark")
}

func preRestorePath(dir, id string) string {
	return filepath.Join(dir, "yobo.pre-restore-"+id+".sqlite")
}

func pendingRestorePath(dir, id string) string {
	return filepath.Join(dir, ".restore-"+id+".sqlite")
}

// A process can restart after the marker was published but before the
// staged copy was installed. Recheck it before replacing the current database.
func resumePendingRestore(dir, id string) error {
	staged := pendingRestorePath(dir, id)
	if _, err := os.Stat(staged); err == nil {
		if err := validateRestoreBackup(staged); err != nil {
			return fmt.Errorf("The pending restore has an invalid staged backup: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return promotePendingRestore(dir, id)
}

func promotePendingRestore(dir, id string) error {
	target := filepath.Join(dir, "yobo.sqlite")
	current, err := os.Stat(target)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if _, err := os.Stat(target + "-wal"); err == nil {
			return errors.New("The current Yobo database is missing and its WAL still exists.")
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	staged := pendingRestorePath(dir, id)
	if _, err := os.Stat(staged); err == nil {
		if err := detachCorruptDatabaseSidecars(dir, target, id); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := platform.Rename(staged, target); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		// The marker also covers automatic recovery of the current database
		// and an already promoted backup. Check readability here. Startup
		// applies the recovery ID, ownership watermark and execution hold.
		if current == nil || !current.Mode().IsRegular() {
			return errors.New("The pending restore has neither a staged backup nor a current Yobo database.")
		}
		db, err := openRestoreReadOnly(target)
		if err != nil {
			return err
		}
		defer db.Close()
		if _, err := readRestoreState(db); err != nil {
			return fmt.Errorf("The pending restore has no readable Yobo state: %w", err)
		}
		return nil
	}
	return syncDirectory(dir)
}

func copyBackup(source, destination string) error {
	original, err := openRestoreReadOnly(source)
	if err != nil {
		return err
	}
	defer original.Close()
	if err := checkRestoreIntegrity(original); err != nil {
		return err
	}
	if _, err := original.Exec("VACUUM INTO ?", destination); err != nil {
		return fmt.Errorf("Could not copy the backup: %w", err)
	}
	if err := os.Chmod(destination, 0600); err != nil {
		return err
	}
	return validateRestoreBackup(destination)
}

func validateRestoreBackup(path string) error {
	db, err := openRestoreReadOnly(path)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := checkRestoreIntegrity(db); err != nil {
		return err
	}
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version > entityVersion || version == 6 || version == 7 {
		return errors.New("The backup requires a newer Yobo service.")
	}
	st, err := readRestoreState(db)
	if err != nil {
		return errors.New("The backup does not contain Yobo history.")
	}
	if len(st.Sync.MigrationOwners) > 0 || len(st.Sync.Migrations) > 0 {
		return errors.New("Cannot restore a backup with device ownership migrations.")
	}
	return nil
}

func checkRestoreIntegrity(db *sql.DB) error {
	var result string
	if err := db.QueryRow("PRAGMA quick_check").Scan(&result); err != nil || result != "ok" {
		return errors.New("The SQLite backup failed its integrity check.")
	}
	return nil
}

func openRestoreReadOnly(path string) (*sql.DB, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	return sql.Open("sqlite", restoreDatabaseURI(absolute))
}

func restoreDatabaseURI(absolute string) string {
	path := filepath.ToSlash(absolute)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	location := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro"}
	return location.String()
}

func readRestoreState(db *sql.DB) (State, error) {
	var body []byte
	err := db.QueryRow(`SELECT body FROM state WHERE id=1 AND json_type(body) = 'object'`).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return State{}, errors.New("Yobo history is missing or invalid.")
	}
	if err != nil {
		return State{}, err
	}
	return readBackupState(db, body)
}

func readRestoreMarker(dir string) (string, error) {
	value, err := os.ReadFile(filepath.Join(dir, restoreMarker))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	id := string(value)
	if len(id) != 32 || strings.Trim(id, "0123456789abcdef") != "" {
		return "", errors.New("Invalid recovery marker.")
	}
	return id, nil
}

func readBackupState(db *sql.DB, body []byte) (State, error) {
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return State{}, err
	}
	st, err := decodeStored(db, body, version)
	if err == nil && version == entityVersion {
		var delta map[string]activityDelta
		delta, err = readActivity(db)
		if err == nil {
			err = applyActivity(&st, delta)
		}
	}
	return st, err
}
