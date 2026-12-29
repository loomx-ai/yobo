package state

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"

	"yobo/server/internal/chat"
	"yobo/server/internal/platform"
)

const entityVersion = 8
const entitySchema = `
CREATE TABLE IF NOT EXISTS history_rows (
 kind TEXT NOT NULL CHECK(kind IN ('message','run','tool')),
 ordinal INTEGER NOT NULL CHECK(ordinal>=0), id TEXT NOT NULL, scope TEXT NOT NULL,
 position TEXT NOT NULL, body BLOB NOT NULL, checksum BLOB NOT NULL,
 PRIMARY KEY(kind,ordinal)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS history_id ON history_rows(kind,id);
CREATE INDEX IF NOT EXISTS history_scope ON history_rows(kind,scope,ordinal);
CREATE TRIGGER IF NOT EXISTS require_entity_schema BEFORE UPDATE OF body ON state
 WHEN json_extract(NEW.body,'$.history.version') IS NOT 8
 BEGIN SELECT RAISE(ABORT,'This database requires Yobo history schema version 8.'); END;`

type manifest struct {
	Version  int `json:"version"`
	Messages int `json:"messages"`
	Runs     int `json:"runs"`
	Tools    int `json:"tools"`
}
type storedRoot struct {
	State
	History *manifest `json:"history,omitempty"`
}

func rootOf(st State) storedRoot {
	m := manifest{entityVersion, len(st.Messages), len(st.Runs), len(st.Tools)}
	// Retain the distinction between null and an empty collection.
	st.Messages = st.Messages[:0]
	st.Runs = st.Runs[:0]
	st.Tools = st.Tools[:0]
	st.Sync.MessagePositions = nil
	return storedRoot{st, &m}
}

func copyPointer[T any](v *T) *T {
	if v == nil {
		return nil
	}
	out := *v
	return &out
}

// Give arbitrary domain callbacks their own mutable records. Large immutable
// strings share storage; no history text is encoded or parsed to clone it.
func cloneState(st State) (State, []byte, error) {
	b, err := json.Marshal(rootOf(st))
	if err != nil {
		return State{}, nil, err
	}
	var next State
	if err = json.Unmarshal(b, &next); err != nil {
		return State{}, nil, err
	}
	next.Sync.MessagePositions = maps.Clone(st.Sync.MessagePositions)
	next.Tools = slices.Clone(st.Tools)
	next.Messages = slices.Clone(st.Messages)
	for i := range next.Messages {
		m := &next.Messages[i]
		m.Files = slices.Clone(m.Files)
		m.Mentions = slices.Clone(m.Mentions)
		m.AppRefs = slices.Clone(m.AppRefs)
		m.Quote = copyPointer(m.Quote)
		m.Reminder = copyPointer(m.Reminder)
		m.RoutineNotice = copyPointer(m.RoutineNotice)
		m.Question = copyPointer(m.Question)
		if m.Question != nil {
			m.Question.Options = slices.Clone(m.Question.Options)
		}
	}
	next.Runs = slices.Clone(st.Runs)
	for i := range next.Runs {
		r := &next.Runs[i]
		r.Files = slices.Clone(r.Files)
		r.NativeIDs = slices.Clone(r.NativeIDs)
		r.TargetBotIDs = slices.Clone(r.TargetBotIDs)
		r.Inputs = slices.Clone(r.Inputs)
		r.AppRefs = slices.Clone(r.AppRefs)
		r.RecoveryDispatch = copyPointer(r.RecoveryDispatch)
		r.DingTalkAt = copyPointer(r.DingTalkAt)
		r.Report = copyPointer(r.Report)
		if r.Report != nil {
			r.Report.ArtifactIDs = slices.Clone(r.Report.ArtifactIDs)
			r.Report.EvidenceRefs = slices.Clone(r.Report.EvidenceRefs)
		}
	}
	return next, b, nil
}

type historyChange struct {
	kind                string
	ordinal             int
	id, scope, position string
	record              any
}

func changes(old, next *State) []historyChange {
	var out []historyChange
	for i := range next.Messages {
		m := &next.Messages[i]
		pos := next.Sync.MessagePositions[m.ID]
		if i < len(old.Messages) && old.Sync.MessagePositions[m.ID] == pos && reflect.DeepEqual(&old.Messages[i], m) {
			continue
		}
		out = append(out, historyChange{"message", i, m.ID, m.ConversationID, pos, m})
	}
	for i := range next.Runs {
		r := &next.Runs[i]
		if i >= len(old.Runs) || !reflect.DeepEqual(&old.Runs[i], r) {
			out = append(out, historyChange{"run", i, r.ID, r.ConversationID, "", r})
		}
	}
	for i := range next.Tools {
		v := &next.Tools[i]
		if i >= len(old.Tools) || old.Tools[i] != *v {
			out = append(out, historyChange{"tool", i, v.ID, v.RunID, "", v})
		}
	}
	return out
}

func rowDigest(row historyChange, body []byte) []byte {
	h := sha256.New()
	header, _ := json.Marshal([]any{row.kind, row.ordinal, row.id, row.scope, row.position})
	h.Write(header)
	h.Write(body)
	return h.Sum(nil)
}

func persistHistory(tx *sql.Tx, old, next *State, rows []historyChange) error {
	for _, change := range []struct {
		kind          string
		before, after int
	}{
		{"message", len(old.Messages), len(next.Messages)}, {"run", len(old.Runs), len(next.Runs)}, {"tool", len(old.Tools), len(next.Tools)},
	} {
		if change.before > change.after {
			if _, err := tx.Exec("DELETE FROM history_rows WHERE kind=? AND ordinal>=?", change.kind, change.after); err != nil {
				return err
			}
		}
	}
	if len(rows) == 0 {
		return nil
	}
	stmt, err := tx.Prepare("INSERT OR REPLACE INTO history_rows(kind,ordinal,id,scope,position,body,checksum) VALUES(?,?,?,?,?,?,?)")
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, r := range rows {
		body, err := json.Marshal(r.record)
		if err != nil {
			return err
		}
		if _, err = stmt.Exec(r.kind, r.ordinal, r.id, r.scope, r.position, body, rowDigest(r, body)); err != nil {
			return err
		}
	}
	return nil
}

type historyReader interface {
	Query(string, ...any) (*sql.Rows, error)
}

func decodeStored(db historyReader, body []byte, version int) (State, error) {
	var root storedRoot
	if err := json.Unmarshal(body, &root); err != nil {
		return State{}, err
	}
	st := root.State
	if version < entityVersion && root.History == nil {
		return st, nil
	}
	invalid := errors.New("Yobo history does not match its database manifest.")
	if root.History == nil || root.History.Version != entityVersion || version != entityVersion || len(st.Messages)+len(st.Runs)+len(st.Tools)+len(st.Sync.MessagePositions) != 0 {
		return State{}, invalid
	}
	rows, err := db.Query("SELECT kind,ordinal,id,scope,position,body,checksum FROM history_rows ORDER BY kind,ordinal")
	if err != nil {
		return State{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var r historyChange
		var data, sum []byte
		if err = rows.Scan(&r.kind, &r.ordinal, &r.id, &r.scope, &r.position, &data, &sum); err != nil {
			return State{}, err
		}
		if !bytes.Equal(sum, rowDigest(r, data)) {
			return State{}, invalid
		}
		switch r.kind {
		case "message":
			var m chat.Message
			if r.ordinal != len(st.Messages) || json.Unmarshal(data, &m) != nil || m.ID != r.id || m.ConversationID != r.scope {
				return State{}, invalid
			}
			st.Messages = append(st.Messages, m)
			if r.position != "" {
				if st.Sync.MessagePositions == nil {
					st.Sync.MessagePositions = map[string]string{}
				}
				st.Sync.MessagePositions[m.ID] = r.position
			}
		case "run":
			var v Run
			if r.ordinal != len(st.Runs) || json.Unmarshal(data, &v) != nil || v.ID != r.id || v.ConversationID != r.scope {
				return State{}, invalid
			}
			st.Runs = append(st.Runs, v)
		case "tool":
			var v ToolRecord
			if r.ordinal != len(st.Tools) || json.Unmarshal(data, &v) != nil || v.ID != r.id || v.RunID != r.scope {
				return State{}, invalid
			}
			st.Tools = append(st.Tools, v)
		default:
			return State{}, invalid
		}
	}
	if err := rows.Err(); err != nil {
		return State{}, err
	}
	if *root.History != *rootOf(st).History {
		return State{}, invalid
	}
	return st, nil
}

// Verify the actual SQLite copy (including committed WAL frames) before
// attempting a conversion. Publish only a complete, private backup.
func backupHistory(db *sql.DB, dir string, original []byte) error {
	dirTemp, err := os.MkdirTemp(dir, ".history-backup-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dirTemp)
	path := filepath.Join(dirTemp, "backup.sqlite")
	if _, err = db.Exec("VACUUM INTO ?", path); err != nil {
		return err
	}
	if err = os.Chmod(path, 0600); err != nil {
		return err
	}
	if err := verifyHistoryBackup(path, original); err != nil {
		return err
	}
	if err = syncRestoreFile(path); err != nil {
		return err
	}
	// A database restored without its matching watermark is a recovery or
	// a clone. Preserve both checkpoint files before publishing the database.
	// These copies are never installed automatically on startup.
	destination := filepath.Join(dir, "yobo.pre-history-"+ID()+".sqlite")
	for _, name := range []string{syncCheckpointFile, pendingSyncCheckpointFile} {
		checkpoint := filepath.Join(dir, name)
		info, err := os.Lstat(checkpoint)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("Cannot back up a non-regular sync checkpoint.")
		}
		data, err := os.ReadFile(checkpoint)
		if err != nil {
			return err
		}
		if err := writePrivateFile(destination+"."+name, data); err != nil {
			return err
		}
	}
	if err = platform.Rename(path, destination); err != nil {
		return err
	}
	return syncDirectory(dir)
}

func verifyHistoryBackup(path string, original []byte) (err error) {
	copyDB, err := openRestoreReadOnly(path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, copyDB.Close()) }()
	if err := checkRestoreIntegrity(copyDB); err != nil {
		return err
	}
	var body []byte
	if err := copyDB.QueryRow("SELECT body FROM state WHERE id=1").Scan(&body); err != nil {
		return err
	}
	if !bytes.Equal(body, original) {
		return errors.New("History backup differs from the current database.")
	}
	return nil
}

func verifyConversion(tx *sql.Tx, want State) error {
	var body []byte
	if err := tx.QueryRow("SELECT body FROM state WHERE id=1").Scan(&body); err != nil {
		return err
	}
	got, err := decodeStored(tx, body, entityVersion)
	if err != nil {
		return err
	}
	a, err := json.Marshal(want)
	if err != nil {
		return err
	}
	b, err := json.Marshal(got)
	if err != nil {
		return err
	}
	if !bytes.Equal(a, b) {
		return fmt.Errorf("Yobo history verification failed (%d bytes expected, got %d).", len(a), len(b))
	}
	return nil
}
