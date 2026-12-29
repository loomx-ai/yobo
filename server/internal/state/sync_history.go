package state

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"
)

const syncHistorySchema = syncHistoryFileSchema + `
CREATE TABLE IF NOT EXISTS sync_snapshots (
 id TEXT PRIMARY KEY, device TEXT NOT NULL, conversation TEXT NOT NULL, epoch TEXT NOT NULL,
 authorization INTEGER NOT NULL, sequence INTEGER NOT NULL, through INTEGER NOT NULL DEFAULT 0,
 files INTEGER NOT NULL, expires INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS sync_snapshot_objects (
 snapshot TEXT NOT NULL, kind TEXT NOT NULL, id TEXT NOT NULL, bot TEXT NOT NULL, conversation TEXT NOT NULL,
 position TEXT NOT NULL, permission TEXT NOT NULL, revision INTEGER NOT NULL, value BLOB NOT NULL,
 PRIMARY KEY(snapshot,kind,id)
);
CREATE INDEX IF NOT EXISTS sync_snapshot_position ON sync_snapshot_objects(snapshot,position);
CREATE TABLE IF NOT EXISTS sync_snapshot_renewals (snapshot TEXT PRIMARY KEY, max_expires INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS sync_history_views (snapshot TEXT PRIMARY KEY);
CREATE TABLE IF NOT EXISTS sync_snapshot_replay (snapshot TEXT PRIMARY KEY, bytes INTEGER NOT NULL);
`

var ErrSyncSnapshotExpired = errors.New("snapshot_expired")
var ErrSyncSnapshotQuota = errors.New("snapshot_quota")

type SyncSnapshotQuotaError struct {
	AvailableBytes    int64 `json:"availableBytes"`
	TextOnlyAvailable bool  `json:"textOnlyAvailable"`
}

func (e SyncSnapshotQuotaError) Error() string { return ErrSyncSnapshotQuota.Error() }
func (e SyncSnapshotQuotaError) Unwrap() error { return ErrSyncSnapshotQuota }

type SyncHistory struct {
	ID             string `json:"snapshotId"`
	Device         string `json:"deviceId"`
	Conversation   string `json:"conversationId"`
	Epoch          string `json:"dataEpoch"`
	Authorization  uint64 `json:"authorizationVersion"`
	Sequence       int64  `json:"sequence"`
	Through        int64  `json:"through,omitempty"`
	Files          bool   `json:"files"`
	Expires        int64  `json:"expiresAt"`
	ManifestDigest string `json:"manifestDigest,omitempty"`
	FirstPageToken string `json:"firstPageToken,omitempty"`
	View           bool   `json:"-"`
}

func (r SyncReader) CreateHistory(device, conversation string, files bool) (SyncHistory, error) {
	return r.createHistory(device, conversation, files, false, "")
}

func (r SyncReader) CreateHistoryView(device, conversation, before, newestPosition string) (SyncHistory, error) {
	var id string
	err := r.db.QueryRow(`SELECT h.id FROM sync_snapshots h JOIN sync_history_views v ON v.snapshot=h.id
		WHERE h.device=? AND h.conversation=? AND h.epoch=? AND h.authorization=? AND h.sequence=? AND h.expires>?
		AND EXISTS (SELECT 1 FROM sync_snapshot_objects o WHERE o.snapshot=h.id AND o.position=?)
		ORDER BY h.expires DESC,h.id LIMIT 1`, device, conversation, r.State.Sync.DataEpoch,
		r.State.Sync.historyAuthorization(device), r.Sequence, time.Now().Unix(), newestPosition).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return r.createHistory(device, conversation, false, true, before)
	}
	if err != nil {
		return SyncHistory{}, err
	}
	return r.History(id, device, conversation)
}

func (r SyncReader) createHistory(device, conversation string, files, view bool, before string) (SyncHistory, error) {
	started := time.Now()
	out := SyncHistory{ID: ID(), Device: device, Conversation: conversation, Epoch: r.State.Sync.DataEpoch,
		Authorization: r.State.Sync.historyAuthorization(device), Sequence: r.Sequence, Files: files, View: view,
		Expires: started.Add(30 * time.Minute).Unix()}
	tx, err := r.db.Begin()
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	if err = cleanupSyncHistory(tx, r.State, started); err != nil {
		return out, err
	}
	var count, textBytes, attachmentMetadataBytes int64
	if err = tx.QueryRow(`SELECT COUNT(*) FROM sync_snapshots
		WHERE (id IN (SELECT snapshot FROM sync_history_views))=?`, view).Scan(&count); err != nil {
		return out, err
	}
	const snapshotLimit = 12
	if count >= snapshotLimit {
		if !view {
			return out, SyncSnapshotQuotaError{}
		}
		// Browsing has no explicit release. Rotate only its least recently
		// used views, leaving pinned downloads and their replay ranges intact.
		// Deleting the old view and publishing the new one commit together.
		if _, err = tx.Exec(`DELETE FROM sync_snapshots WHERE id IN (
			SELECT snapshot FROM sync_history_views ORDER BY rowid LIMIT ?
		)`, count-snapshotLimit+1); err != nil {
			return out, err
		}
		if err = pruneHistoryReferences(tx); err != nil {
			return out, err
		}
	}
	if err = tx.QueryRow(`SELECT COALESCE(SUM(CASE WHEN kind='message' THEN length(value) END),0),
		COALESCE(SUM(CASE WHEN kind='file' THEN length(value) END),0) FROM sync_objects
		WHERE conversation=? AND (kind='message' OR (? AND kind='file')) AND (?='' OR position<?)`,
		conversation, files, before, before).Scan(&textBytes, &attachmentMetadataBytes); err != nil {
		return out, err
	}
	if textBytes+attachmentMetadataBytes > historySnapshotBytes {
		return out, SyncSnapshotQuotaError{AvailableBytes: max(0, historySnapshotBytes-textBytes), TextOnlyAvailable: files && textBytes <= historySnapshotBytes}
	}
	if _, err = tx.Exec("INSERT INTO sync_snapshots(id,device,conversation,epoch,authorization,sequence,files,expires) VALUES (?,?,?,?,?,?,?,?)",
		out.ID, device, conversation, out.Epoch, out.Authorization, out.Sequence, files, out.Expires); err != nil {
		return out, err
	}
	if _, err = tx.Exec("INSERT INTO sync_snapshot_renewals VALUES (?,?)", out.ID, started.Add(24*time.Hour).Unix()); err != nil {
		return out, err
	}
	if _, err = tx.Exec(`INSERT INTO sync_snapshot_objects SELECT ?,kind,id,bot,conversation,position,permission,revision,value
		FROM sync_objects WHERE conversation=? AND (kind='message' OR (? AND kind='file')) AND (?='' OR position<?)`,
		out.ID, conversation, files, before, before); err != nil {
		return out, err
	}
	if view {
		if _, err = tx.Exec(`INSERT INTO sync_history_views VALUES (?)`, out.ID); err != nil {
			return out, err
		}
		return out, tx.Commit()
	}
	if _, err = tx.Exec(`INSERT INTO sync_snapshot_replay VALUES (?,0)`, out.ID); err != nil {
		return out, err
	}
	if files {
		if _, err = tx.Exec(`INSERT INTO sync_snapshot_file_tracking VALUES (?)`, out.ID); err != nil {
			return out, err
		}
		for _, file := range r.State.Files {
			if file.ConversationID == conversation {
				if err = captureHistoryFile(tx, out.ID, file); err != nil {
					return out, err
				}
			}
		}
	}
	out.ManifestDigest, err = historyManifestDigest(tx, out.ID)
	if err != nil {
		return out, err
	}
	out.FirstPageToken = HistoryFirstPageToken(out.ID)
	return out, tx.Commit()
}

func HistoryFirstPageToken(snapshot string) string { return "first:" + snapshot }

func historyManifestDigest(tx *sql.Tx, snapshot string) (string, error) {
	rows, err := tx.Query(`SELECT kind,id,position,revision,CASE WHEN kind='file' THEN value END
		FROM sync_snapshot_objects WHERE snapshot=? ORDER BY position DESC`, snapshot)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	hash := sha256.New()
	for rows.Next() {
		var kind, id, position, size, checksum string
		var revision int64
		var value []byte
		if err := rows.Scan(&kind, &id, &position, &revision, &value); err != nil {
			return "", err
		}
		if kind == "file" {
			var file struct {
				Size     int64  `json:"size"`
				Checksum string `json:"checksum"`
			}
			if err := json.Unmarshal(value, &file); err != nil {
				return "", err
			}
			size = strconv.FormatInt(file.Size, 10)
			checksum = file.Checksum
		}
		// Hash six UTF-8 fields per row, each prefixed with its decimal byte length and a colon.
		for _, field := range []string{kind, id, position, strconv.FormatInt(revision, 10), size, checksum} {
			fmt.Fprintf(hash, "%d:%s", len(field), field)
		}
	}
	return hex.EncodeToString(hash.Sum(nil)), rows.Err()
}

func cleanupSyncHistory(tx *sql.Tx, st *State, now time.Time) error {
	if _, err := tx.Exec(`DELETE FROM sync_snapshots WHERE expires<=? OR epoch<>?
		OR (files AND id NOT IN (SELECT snapshot FROM sync_snapshot_file_tracking))`,
		now.Unix(), st.Sync.DataEpoch); err != nil {
		return err
	}
	rows, err := tx.Query(`SELECT id, device, authorization FROM sync_snapshots`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var invalid []string
	for rows.Next() {
		var id, device string
		var version uint64
		if err = rows.Scan(&id, &device, &version); err != nil {
			return err
		}
		if version != st.Sync.historyAuthorization(device) {
			invalid = append(invalid, id)
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, id := range invalid {
		if _, err = tx.Exec(`DELETE FROM sync_snapshots WHERE id=?`, id); err != nil {
			return err
		}
	}
	return pruneHistoryReferences(tx)
}

func (r SyncReader) RenewHistory(history SyncHistory) error {
	if history.View {
		// The view table is a small recency queue. Snapshot IDs stay stable
		// while a successful page or text read moves its entry to the back.
		if _, err := r.db.Exec(`UPDATE sync_history_views SET rowid=(SELECT MAX(rowid)+1 FROM sync_history_views)
			WHERE snapshot=? AND rowid<(SELECT MAX(rowid) FROM sync_history_views)`, history.ID); err != nil {
			return err
		}
	}
	now := time.Now()
	if history.Expires >= now.Add(15*time.Minute).Unix() {
		return nil
	}
	_, err := r.db.Exec(`UPDATE sync_snapshots SET expires=MAX(expires,MIN(?,COALESCE(
		(SELECT max_expires FROM sync_snapshot_renewals WHERE snapshot=?),expires))) WHERE id=?`,
		now.Add(30*time.Minute).Unix(), history.ID, history.ID)
	return err
}

func (r SyncReader) ReleaseHistory(history SyncHistory) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("DELETE FROM sync_snapshots WHERE id=?", history.ID); err != nil {
		return err
	}
	if err := maintainSyncLog(tx, r.State, r.Sequence, time.Now()); err != nil {
		return err
	}
	return tx.Commit()
}

func (r SyncReader) History(id, device, conversation string) (SyncHistory, error) {
	var out SyncHistory
	var tracking bool
	err := r.db.QueryRow(`SELECT h.id,device,conversation,epoch,authorization,sequence,through,files,expires,
		t.snapshot IS NOT NULL,v.snapshot IS NOT NULL FROM sync_snapshots h
		LEFT JOIN sync_snapshot_file_tracking t ON t.snapshot=h.id
		LEFT JOIN sync_history_views v ON v.snapshot=h.id
		WHERE h.id=? AND device=? AND conversation=?`, id, device, conversation).
		Scan(&out.ID, &out.Device, &out.Conversation, &out.Epoch, &out.Authorization, &out.Sequence, &out.Through, &out.Files, &out.Expires, &tracking, &out.View)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (out.Epoch != r.State.Sync.DataEpoch ||
		out.Authorization != r.State.Sync.historyAuthorization(device) || out.Expires <= time.Now().Unix() || out.Files && !tracking) {
		return out, ErrSyncSnapshotExpired
	}
	return out, err
}

func (r SyncReader) HistoryPage(id, before string, limit int) ([]SyncObject, error) {
	rows, err := r.db.Query(`SELECT kind,id,bot,conversation,position,permission,revision,value FROM sync_snapshot_objects
		WHERE snapshot=? AND (?='' OR position<?) ORDER BY position DESC LIMIT ?`, id, before, before, limit)
	if err != nil {
		return nil, err
	}
	return readSyncObjects(rows)
}

func (r SyncReader) FinishHistory(history SyncHistory) (SyncHistory, error) {
	if history.Through == 0 {
		history.Through = r.Sequence
		_, err := r.db.Exec("UPDATE sync_snapshots SET through=? WHERE id=?", history.Through, history.ID)
		return history, err
	}
	return history, nil
}

func (r SyncReader) HistoryChanges(h SyncHistory, after int64, key string) ([]SyncObject, error) {
	if h.Through == 0 || after < h.Sequence || after > h.Through {
		return nil, ErrSyncSnapshotExpired
	}
	rows, err := r.db.Query(`SELECT kind,id,bot,conversation,position,permission,seq,value FROM sync_changes
		WHERE conversation=? AND (seq>? OR (?<>'' AND seq=? AND kind||'/'||id>?)) AND seq<=?
		AND (kind='message' OR (? AND kind='file')) ORDER BY seq,kind||'/'||id LIMIT 51`,
		h.Conversation, after, key, after, key, h.Through, h.Files)
	if err != nil {
		return nil, err
	}
	return readSyncObjects(rows)
}
