package state

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"

	"yobo/server/internal/workspace"
)

const syncHistoryFileSchema = `
CREATE TABLE IF NOT EXISTS sync_snapshot_file_tracking (snapshot TEXT PRIMARY KEY);
CREATE TABLE IF NOT EXISTS sync_snapshot_files (
 snapshot TEXT NOT NULL, id TEXT NOT NULL, checksum TEXT NOT NULL, name TEXT NOT NULL, size INTEGER NOT NULL,
 PRIMARY KEY(snapshot,id,checksum)
);
CREATE INDEX IF NOT EXISTS sync_snapshot_files_checksum ON sync_snapshot_files(checksum);
CREATE TABLE IF NOT EXISTS sync_snapshot_file_content (checksum TEXT PRIMARY KEY, content BLOB NOT NULL);
`

const historySnapshotBytes = 64 << 20
const historyRetainedFileBytes = 256 << 20
const historyFileBytes = 20 << 20

var ErrSyncFileMissing = errors.New("file_version_missing")

func pruneHistoryReferences(tx *sql.Tx) error {
	_, err := tx.Exec(`DELETE FROM sync_snapshot_objects WHERE snapshot NOT IN (SELECT id FROM sync_snapshots);
		DELETE FROM sync_snapshot_renewals WHERE snapshot NOT IN (SELECT id FROM sync_snapshots);
		DELETE FROM sync_history_views WHERE snapshot NOT IN (SELECT id FROM sync_snapshots);
		DELETE FROM sync_snapshot_replay WHERE snapshot NOT IN (SELECT id FROM sync_snapshots);
		DELETE FROM sync_snapshot_file_tracking WHERE snapshot NOT IN (SELECT id FROM sync_snapshots);
		DELETE FROM sync_snapshot_files WHERE snapshot NOT IN (SELECT id FROM sync_snapshots);
		DELETE FROM sync_snapshot_file_content WHERE checksum NOT IN (SELECT checksum FROM sync_snapshot_files)`)
	return err
}

// Capture revisions while the projection and the corresponding file metadata are current.
func captureChangedHistoryFiles(tx *sql.Tx, st *State) error {
	rows, err := tx.Query(`SELECT h.id,c.id FROM sync_changes c JOIN sync_snapshots h ON h.conversation=c.conversation
		JOIN sync_snapshot_file_tracking t ON t.snapshot=h.id
		WHERE c.seq=(SELECT MAX(seq) FROM events) AND c.kind='file' AND c.value IS NOT NULL AND h.through=0`)
	if err != nil {
		return err
	}
	type reference struct{ snapshot, file string }
	var changed []reference
	for rows.Next() {
		var ref reference
		if err = rows.Scan(&ref.snapshot, &ref.file); err != nil {
			rows.Close()
			return err
		}
		changed = append(changed, ref)
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(changed) == 0 {
		return err
	}
	files := make(map[string]StoredFile, len(st.Files))
	for _, f := range st.Files {
		files[f.ID] = f
	}
	invalid := make(map[string]bool)
	for _, ref := range changed {
		file, exists := files[ref.file]
		if !exists || invalid[ref.snapshot] {
			continue
		}
		if err = captureHistoryFile(tx, ref.snapshot, file); errors.Is(err, ErrSyncSnapshotQuota) {
			if _, err = tx.Exec("DELETE FROM sync_snapshots WHERE id=?", ref.snapshot); err != nil {
				return err
			}
			if err = pruneHistoryReferences(tx); err != nil {
				return err
			}
			invalid[ref.snapshot] = true
		} else if err != nil {
			return err
		}
	}
	return nil
}

func captureHistoryFile(tx *sql.Tx, snapshot string, file StoredFile) error {
	var exists bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sync_snapshot_files WHERE snapshot=? AND id=? AND checksum=?)`,
		snapshot, file.ID, file.Checksum).Scan(&exists); err != nil || exists {
		return err
	}
	var reserved int64
	if err := tx.QueryRow(`SELECT COALESCE((SELECT SUM(length(value)) FROM sync_snapshot_objects WHERE snapshot=?),0)
		+ COALESCE((SELECT SUM(size) FROM sync_snapshot_files WHERE snapshot=?),0)`, snapshot, snapshot).Scan(&reserved); err != nil {
		return err
	}
	available := max(0, historySnapshotBytes-reserved)
	if file.Size < 0 || file.Size > min(historyFileBytes, available) {
		return SyncSnapshotQuotaError{AvailableBytes: min(historyFileBytes, available), TextOnlyAvailable: true}
	}
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sync_snapshot_file_content WHERE checksum=?)`, file.Checksum).
		Scan(&exists); err != nil {
		return err
	}
	if !exists {
		content := historyFileContent(file)
		if content != nil {
			if err := tx.QueryRow(`SELECT COALESCE(SUM(length(content)),0) FROM sync_snapshot_file_content`).Scan(&reserved); err != nil {
				return err
			}
			if reserved+file.Size > historyRetainedFileBytes {
				return SyncSnapshotQuotaError{AvailableBytes: min(available, max(0, historyRetainedFileBytes-reserved)), TextOnlyAvailable: true}
			}
			if _, err := tx.Exec(`INSERT INTO sync_snapshot_file_content VALUES (?,?)`, file.Checksum, content); err != nil {
				return err
			}
		}
	}
	_, err := tx.Exec(`INSERT INTO sync_snapshot_files VALUES (?,?,?,?,?)`, snapshot, file.ID, file.Checksum, file.Name, file.Size)
	return err
}

func historyFileContent(file StoredFile) []byte {
	if file.LocalPath == "" {
		return nil
	}
	input, err := os.Open(file.LocalPath)
	if err != nil {
		return nil
	}
	content, err := workspace.ReadLimited(input, historyFileBytes)
	if err != nil || int64(len(content)) != file.Size {
		return nil
	}
	digest := sha256.Sum256(content)
	if hex.EncodeToString(digest[:]) != file.Checksum {
		return nil
	}
	return content
}

func (r SyncReader) HistoryFile(history SyncHistory, id, checksum string, includeContent bool) (name string, content []byte, err error) {
	var size int64
	var contentSize sql.NullInt64
	err = r.db.QueryRow(`SELECT f.name,f.size,CASE WHEN ? THEN c.content END,length(c.content)
		FROM sync_snapshot_files f LEFT JOIN sync_snapshot_file_content c ON c.checksum=f.checksum
		WHERE f.snapshot=? AND f.id=? AND f.checksum=?`, includeContent, history.ID, id, checksum).
		Scan(&name, &size, &content, &contentSize)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "", nil, ErrSyncForbidden
	case err != nil:
		return "", nil, err
	case !contentSize.Valid || contentSize.Int64 != size || size > historyFileBytes || includeContent && int64(len(content)) != size:
		return "", nil, ErrSyncFileMissing
	default:
		return name, content, nil
	}
}
