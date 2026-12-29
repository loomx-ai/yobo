package state

import (
	"database/sql"
	"time"
)

const (
	syncLogAge         = 7 * 24 * time.Hour
	syncLogBytes       = 128 << 20
	syncLogSequences   = 5000
	historyReplayLimit = 64 << 20
)

// Include the serialized payload and row identity. File contents and operation receipts live outside this log.
const syncChangeBytes = `32+length(CAST(kind AS BLOB))+length(CAST(id AS BLOB))+length(CAST(bot AS BLOB))
	+length(CAST(conversation AS BLOB))+length(CAST(position AS BLOB))+length(CAST(permission AS BLOB))
	+COALESCE(length(value),0)`

func migrateSyncLog(tx *sql.Tx, now time.Time) error {
	_, err := tx.Exec(`INSERT INTO sync_change_batches(seq,recorded_at,bytes)
		WITH missing AS (
			SELECT seq,SUM(`+syncChangeBytes+`) AS bytes FROM sync_changes
			WHERE seq>(SELECT floor FROM sync_window WHERE id=1)
			AND seq NOT IN (SELECT seq FROM sync_change_batches) GROUP BY seq
		)
		SELECT m.seq,MAX(COALESCE(unixepoch(json_extract(e.body,'$.occurred_at')),?))
			OVER (ORDER BY m.seq ROWS UNBOUNDED PRECEDING),m.bytes
		FROM missing m LEFT JOIN events e ON e.seq=m.seq`, now.Unix())
	return err
}

func recordSyncBatch(tx *sql.Tx, seq int64, now time.Time) error {
	// Preserve temporal ordering when the host clock moves backward.
	_, err := tx.Exec(`INSERT INTO sync_change_batches(seq,recorded_at,bytes)
		SELECT ?,MAX(?,COALESCE((SELECT recorded_at FROM sync_change_batches ORDER BY seq DESC LIMIT 1),0)),
			SUM(`+syncChangeBytes+`) FROM sync_changes WHERE seq=? HAVING COUNT(*)>0`, seq, now.Unix(), seq)
	return err
}

func migrateHistoryReplay(tx *sql.Tx) error {
	_, err := tx.Exec(`INSERT INTO sync_snapshot_replay(snapshot,bytes)
		SELECT h.id,COALESCE((SELECT SUM(` + syncChangeBytes + `) FROM sync_changes
			WHERE conversation=h.conversation AND seq>h.sequence
			AND (h.through=0 OR seq<=h.through) AND (kind='message' OR (h.files AND kind='file'))),0)
		FROM sync_snapshots h
		WHERE h.id NOT IN (SELECT snapshot FROM sync_history_views)
		AND h.id NOT IN (SELECT snapshot FROM sync_snapshot_replay)`)
	return err
}

// Each download holds at most historyReplayLimit bytes of changes, including tombstones.
// The download count bounds retention even when snapshots pin disjoint ranges.
func accountHistoryReplay(tx *sql.Tx, seq, limit int64) error {
	if _, err := tx.Exec(`WITH batch AS MATERIALIZED (
		SELECT conversation,kind,SUM(`+syncChangeBytes+`) AS bytes FROM sync_changes
		WHERE seq=? AND kind IN ('message','file') GROUP BY conversation,kind
	)
	UPDATE sync_snapshot_replay AS r SET bytes=r.bytes+(SELECT SUM(b.bytes) FROM batch b
		WHERE b.conversation=h.conversation AND (b.kind='message' OR h.files))
	FROM sync_snapshots h WHERE r.snapshot=h.id AND h.through=0 AND h.sequence<?
	AND EXISTS (SELECT 1 FROM batch b WHERE b.conversation=h.conversation AND (b.kind='message' OR h.files))`, seq, seq); err != nil {
		return err
	}
	result, err := tx.Exec(`DELETE FROM sync_snapshots WHERE id IN (
		SELECT snapshot FROM sync_snapshot_replay WHERE bytes>?
	)`, limit)
	if err != nil {
		return err
	}
	removed, err := result.RowsAffected()
	if err != nil || removed == 0 {
		return err
	}
	return pruneHistoryReferences(tx)
}

const syncLogTimeFloor = `COALESCE((SELECT MAX(seq) FROM sync_change_batches WHERE recorded_at<=?),0)`

func trimSyncLog(tx *sql.Tx, sequence int64, now time.Time, byteLimit int64) error {
	var floor, ageFloor int64
	if err := tx.QueryRow(`SELECT floor,`+syncLogTimeFloor+` FROM sync_window WHERE id=1`, now.Add(-syncLogAge).Unix()).Scan(&floor, &ageFloor); err != nil {
		return err
	}
	floor = max(floor, ageFloor, sequence-syncLogSequences)
	var totalBytes int64
	if err := tx.QueryRow(`SELECT COALESCE(SUM(bytes),0) FROM sync_change_batches WHERE seq>?`, floor).Scan(&totalBytes); err != nil {
		return err
	}
	if totalBytes > byteLimit {
		if err := tx.QueryRow(`SELECT seq FROM (
			SELECT seq,SUM(bytes) OVER (ORDER BY seq ROWS UNBOUNDED PRECEDING) AS removed
			FROM sync_change_batches WHERE seq>?
		) WHERE removed>=? ORDER BY seq LIMIT 1`, floor, totalBytes-byteLimit).Scan(&floor); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE sync_window SET floor=? WHERE id=1 AND floor<?`, floor, floor); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM sync_change_batches WHERE seq<=?`, floor); err != nil {
		return err
	}
	// The ordinary replay cursor advances independently of each download's pinned range.
	_, err := tx.Exec(`DELETE FROM sync_changes AS c WHERE c.seq<=? AND NOT EXISTS (
		SELECT 1 FROM sync_snapshots h WHERE h.conversation=c.conversation AND h.sequence<c.seq
		AND (h.through=0 OR c.seq<=h.through) AND (c.kind='message' OR (h.files AND c.kind='file'))
		AND h.id NOT IN (SELECT snapshot FROM sync_history_views)
	)`, floor)
	return err
}

func maintainSyncLog(tx *sql.Tx, st *State, sequence int64, now time.Time) error {
	if err := cleanupSyncHistory(tx, st, now); err != nil {
		return err
	}
	return trimSyncLog(tx, sequence, now, syncLogBytes)
}

func (s *Store) MaintainSyncLog(now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.checkpointErr != nil {
		return s.checkpointErr
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = maintainSyncLog(tx, &s.state, s.sequence, now); err != nil {
		return err
	}
	return tx.Commit()
}
