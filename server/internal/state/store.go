package state

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"yobo/server/internal/platform"
)

// ErrStoreCheckpoint halts writes when the last commit needs reconciliation on startup.
var ErrStoreCheckpoint = errors.New("Yobo could not confirm the last database write. Restart the service")

// KeepStagedResource protects files and credentials referenced by a possible
// commit. A halted store also returns ErrStoreCheckpoint on later writes,
// but never runs their callbacks, so those resources can be discarded.
func KeepStagedResource(recorded bool, err error) bool {
	return recorded && (err == nil || errors.Is(err, ErrStoreCheckpoint))
}

type Store struct {
	lock          *os.File
	mu            sync.Mutex
	db            *sql.DB
	state         State
	sequence      int64
	directory     checkpointDirectory
	listeners     map[chan struct{}]bool
	checkpointErr error
	schemaVersion int
	activity      map[string]activityDelta
	runIndex      map[string]int
	liveRuns      []int
	workIndex     map[string]int
	messageIndex  map[string]int
}

func ID() string {
	b := make([]byte, 16)
	if _, e := rand.Read(b); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b)
}
func Now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func Open(dir string, initial func() State, recover func(*State) error) (*Store, error) {
	return OpenWithRestore(dir, initial, recover, nil)
}

// OpenWithRestore reconciles domain state in the new recovery transaction.
// The second state passed to reconcile is the verified pre-restore database, if available.
func OpenWithRestore(dir string, initial func() State, recover func(*State) error, reconcile func(restored, origin *State)) (*Store, error) {
	if e := os.MkdirAll(dir, 0700); e != nil {
		return nil, e
	}
	lock, e := os.OpenFile(filepath.Join(dir, "service.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, e
	}
	if e = platform.TryLock(lock); e != nil {
		lock.Close()
		return nil, errors.New("This data directory is already open in another Yobo service.")
	}
	opened := false
	defer func() {
		if !opened {
			platform.Unlock(lock)
			lock.Close()
		}
	}()
	recoveryID, e := readRestoreMarker(dir)
	if e != nil {
		return nil, e
	}
	if recoveryID != "" {
		if e := resumePendingRestore(dir, recoveryID); e != nil {
			return nil, e
		}
	}
	db, e := sql.Open("sqlite", filepath.Join(dir, "yobo.sqlite"))
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(1)
	var version int
	if e = db.QueryRow("PRAGMA user_version").Scan(&version); e != nil {
		db.Close()
		return nil, e
	}
	if version > entityVersion {
		db.Close()
		return nil, fmt.Errorf("Database version %d requires a newer Yobo service.", version)
	}
	_, e = db.Exec(`PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL; PRAGMA busy_timeout=5000; CREATE TABLE IF NOT EXISTS state (id INTEGER PRIMARY KEY CHECK(id=1), body TEXT NOT NULL); CREATE TABLE IF NOT EXISTS events (seq INTEGER PRIMARY KEY AUTOINCREMENT, body TEXT NOT NULL); `)
	if e != nil {
		db.Close()
		return nil, e
	}
	if version > 0 && version < 3 {
		backup := filepath.Join(dir, "yobo.pre-connectors-"+ID()+".sqlite")
		if _, e = db.Exec("VACUUM INTO ?", backup); e != nil {
			db.Close()
			return nil, fmt.Errorf("Database backup failed: %w", e)
		}
	}
	if version > 0 && version < 5 {
		if _, e = db.Exec("VACUUM INTO ?", filepath.Join(dir, "yobo.pre-sync-"+ID()+".sqlite")); e != nil {
			db.Close()
			return nil, fmt.Errorf("Database backup failed: %w", e)
		}
	}
	s := &Store{lock: lock, db: db, listeners: map[chan struct{}]bool{}, schemaVersion: version}
	s.directory, e = identifyDirectory(dir)
	if e == nil {
		e = db.QueryRow("SELECT COALESCE(MAX(seq),0) FROM events").Scan(&s.sequence)
	}
	if e != nil {
		db.Close()
		return nil, e
	}
	var body []byte
	e = db.QueryRow("SELECT body FROM state WHERE id=1").Scan(&body)
	hasStoredState := !errors.Is(e, sql.ErrNoRows)
	if !hasStoredState {
		s.state = initial()
		e = nil
	} else if e != nil {
		db.Close()
		return nil, e
	} else if s.state, e = decodeStored(db, body, version); e != nil {
		db.Close()
		return nil, e
	}
	if hasStoredState && version < entityVersion {
		if e = backupHistory(db, dir, body); e != nil {
			db.Close()
			return nil, fmt.Errorf("History backup failed: %w", e)
		}
	}
	if version == entityVersion && !hasStoredState {
		db.Close()
		return nil, errors.New("Missing Yobo state root.")
	}
	if version == entityVersion {
		s.activity, e = readActivity(db)
	} else {
		s.activity = map[string]activityDelta{}
	}
	if e != nil {
		db.Close()
		return nil, e
	}

	previous, latestEventID, e := s.syncCheckpointForStartup(recoveryID)
	if e != nil {
		db.Close()
		return nil, e
	}
	e = s.Update("service.started", "", "", func(st *State) error {
		if !st.AccessDefaultsUpdated {
			if hasStoredState {
				for index := range st.Bots {
					if st.Bots[index].ApprovalMode == "full" {
						st.Bots[index].ApprovalMode = "ask"
					}
				}
				if st.Assistant.Introduced {
					st.Assistant.Introduced = false
					st.Assistant.Generation++
				}
			}
			st.AccessDefaultsUpdated = true
		}
		identity := st.Sync.EnvironmentID
		sameDirectory := previous.Location == s.directory.Location && (previous.Inode == 0 || previous.matches(s.directory))
		cloned := identity != "" && (previous.Environment != identity || !sameDirectory)
		differentEvent := previous.EventID != "" && (previous.EventID != latestEventID || previous.DataEpoch != st.Sync.DataEpoch)
		restored := cloned || hasStoredState && identity == "" || previous.Sequence > s.sequence ||
			identity != "" && (previous.Sequence != s.sequence || differentEvent) || recoveryID != "" && recoveryID != st.Sync.RecoveryID
		if identity == "" || cloned {
			st.Sync.EnvironmentID, st.Sync.ShareEpoch = ID(), ID()
			if !restored {
				st.Sync.DataEpoch = ID()
			}
			if identity == "" && previous.Environment != "" && sameDirectory {
				st.Sync.EnvironmentID = previous.Environment
			}
			st.Sync.HostPublicKey = ""
			st.Sync.RelayRetirements = nil
			st.Sync.LANAddress, st.Sync.LANName, st.Sync.LANPort, st.Sync.LANInterface = "", "", 0, ""
		}
		if st.Sync.WorkspaceKey == "" {
			st.Sync.WorkspaceKey = ID() + ID()
		}
		invalidateOldCursors := !restored && version == 5 && st.Sync.Enabled && len(st.Messages) != 0 && len(st.Sync.MessagePositions) == 0
		if invalidateOldCursors {
			// Older sync clients may still hold timestamp-based pagination cursors.
			st.Sync.AuthorizationVersion++
		}
		// Legacy clients and history manifests used the shared directory version.
		for id, d := range st.Sync.Devices {
			if d.AuthorizationVersion == 0 || invalidateOldCursors {
				d.AuthorizationVersion = st.Sync.AuthorizationVersion
				st.Sync.Devices[id] = d
			}
			for bot, scopes := range d.Bots {
				d.Bots[bot] = slices.DeleteFunc(scopes, func(scope string) bool {
					return scope == "export_history" || scope == "import_history"
				})
			}
		}
		for id, ref := range st.Sync.References {
			if ref.Before != "" && !ref.IncludeNew && ref.ThroughSequence == 0 {
				// Older bounded grants have no committed-history cutoff.
				delete(st.Sync.References, id)
			}
		}
		if restored {
			if !cloned && previous.Environment == st.Sync.EnvironmentID && sameDirectory {
				for _, retirement := range previous.Retirements {
					st.Sync.queueRelayRetirement(retirement.Epoch, retirement.QueuedAt)
				}
				st.Sync.queueRelayRetirement(previous.RelayEpoch, time.Now().Unix())
			}
			var origin *State
			var verifiedThrough int64
			if recoveryID == "" {
				recoveryID = ID()
				if hasStoredState {
					// Automatic recovery must retain its ID if startup dies before commit.
					if err := writePrivateFile(filepath.Join(s.directory.Location, restoreMarker), []byte(recoveryID)); err != nil {
						return err
					}
				}
			} else if !cloned && identity != "" && previous.Inode != 0 {
				origin, verifiedThrough = s.restoreEvidence(st, recoveryID, previous)
			}
			if reconcile != nil {
				reconcile(st, origin)
			}
			st.beginSyncRecovery(recoveryID, origin, verifiedThrough)
			for bot, owner := range st.Sync.MigrationOwners {
				owner.Phase = "recovery"
				st.SetMigrationOwner(bot, owner)
			}
			if sameDirectory {
				st.restoreMigrationWatermark(previous.MigrationOwners)
			}
		}
		return recover(st)
	})
	if e != nil {
		db.Close()
		return nil, e
	}
	if recoveryID != "" {
		_ = os.Remove(filepath.Join(s.directory.Location, restoreMarker))
	}
	opened = true
	return s, nil
}
func (s *Store) Close() error {
	e := s.db.Close()
	if s.lock != nil {
		platform.Unlock(s.lock)
		s.lock.Close()
		s.lock = nil
	}
	return e
}

// ReadOnly returns the committed version. Updates replace it atomically. Callers
// must not modify any referenced slice, map or pointer; use Snapshot for edits.
func (s *Store) ReadOnly() (State, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// updateLocked validates recovered deltas before publishing the store.
	st, _ := s.withActivity()
	return st, s.sequence
}

// BusinessView returns the immutable state at the last business event.
// Scheduling and delivery use it when they do not display or charge clocks.
func (s *Store) BusinessView() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

func (s *Store) Snapshot() (State, int64) {
	st, sequence, _ := s.SnapshotAfter(0)
	return st, sequence
}

// SnapshotAfter skips copying the state if the caller has the current event sequence.
func (s *Store) SnapshotAfter(previous int64) (State, int64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if previous > 0 && s.sequence == previous {
		return State{}, s.sequence, false
	}
	st, _, _ := cloneState(s.state)
	_ = applyActivity(&st, s.activity)
	return st, s.sequence, true
}

func (s *Store) RunAttemptCurrent(id, epoch string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.checkpointErr != nil {
		return false
	}
	i, ok := s.runIndex[id]
	if !ok {
		return false
	}
	r := &s.state.Runs[i]
	return r.AttemptEpoch == epoch && !IsTerminal(r.Status) && r.Status != "cancelling"
}

func (s *Store) Update(kind, conversation, run string, fn func(*State) error) error {
	return s.UpdateWithSequence(kind, conversation, run, func(st *State, _ int64) error { return fn(st) })
}

// UpdateWithSequence gives the callback the committed sequence under the writer lock.
func (s *Store) UpdateWithSequence(kind, conversation, run string, fn func(*State, int64) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.updateLocked(kind, conversation, run, fn)
}

func (s *Store) updateLocked(kind, conversation, run string, fn func(*State, int64) error) error {
	if s.checkpointErr != nil {
		return s.checkpointErr
	}
	current, e := s.withActivity()
	if e != nil {
		return e
	}
	next, previous, e := cloneState(current)
	if e != nil {
		return e
	}
	if e = fn(&next, s.sequence); e != nil {
		return e
	}
	if kind != "service.started" {
		if e = current.guardMigrationWrites(&next); e != nil {
			return e
		}
	}
	if !sameObservationConfig(s.state, next) {
		next.Assistant.Generation++
		next.Assistant.ObservationStatus = ""
	}
	updateExecutionRevisions(&s.state, &next)
	updateTimelinePositions(&next)
	sequence := s.sequence + 1
	for key, receipt := range next.Sync.Receipts {
		if receipt.CommittedCursor == 0 {
			receipt.CommittedCursor = sequence
			next.Sync.Receipts[key] = receipt
		}
	}
	rows := changes(&current, &next)
	b, e := json.Marshal(rootOf(next))
	if e != nil {
		return e
	}
	writeRoot := kind == "service.started" || !bytes.Equal(previous, b)
	if !writeRoot && len(rows) == 0 {
		return nil
	}
	if len(s.activity) > 0 {
		// current and previous include pending clocks. Consolidating the journal
		// must update both the durable Run rows and any affected Work in the root.
		rows = changes(&s.state, &next)
		for _, delta := range s.activity {
			if delta.work != "" && delta.elapsed > 0 {
				writeRoot = true
				break
			}
		}
	}
	if !writeRoot {
		b = nil
	}
	return s.commitLocked(kind, conversation, run, next, rows, b, false)
}

// commitLocked is the only publisher of a new business cursor. A read
// acknowledgement cannot change attempts or consume pending clock deltas.
func (s *Store) commitLocked(kind, conversation, run string, next State, rows []historyChange, b []byte, readAck bool) error {
	sequence := s.sequence + 1
	now := time.Now().UTC()
	eventID := ID()
	ev, _ := json.Marshal(Event{Objects: eventObjects(s.state, next), EventID: eventID, SchemaVersion: 1, Type: kind, ConversationID: conversation, RunID: run, OccurredAt: now.Format(time.RFC3339Nano)})
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if s.schemaVersion < entityVersion {
		if _, e = tx.Exec(entitySchema + activitySchema); e != nil {
			return e
		}
		rows = changes(&State{}, &next)
	}
	if e = persistHistory(tx, &s.state, &next, rows); e != nil {
		return e
	}
	if !readAck && len(s.activity) > 0 {
		if _, e = tx.Exec("DELETE FROM run_activity"); e != nil {
			return e
		}
	}
	if _, e = tx.Exec(`CREATE TRIGGER IF NOT EXISTS require_work_schema BEFORE UPDATE OF body ON state WHEN json_type(NEW.body,'$.routines') IS NULL OR json_type(NEW.body,'$.workItems') IS NULL BEGIN SELECT RAISE(ABORT,'This database requires Yobo Routine schema version 2.'); END`); e != nil {
		return e
	}
	if _, e = tx.Exec(`CREATE TRIGGER IF NOT EXISTS require_connector_schema BEFORE UPDATE OF body ON state WHEN json_type(NEW.body,'$.appInstalls') IS NULL OR json_type(NEW.body,'$.connectorIntents') IS NULL BEGIN SELECT RAISE(ABORT,'This database requires Yobo connector schema version 3.'); END`); e != nil {
		return e
	}
	if _, e = tx.Exec(`CREATE TRIGGER IF NOT EXISTS require_dingtalk_schema BEFORE UPDATE OF body ON state WHEN json_array_length(OLD.body,'$.dingTalkAccounts') > 0 AND json_type(NEW.body,'$.dingTalkAccounts') IS NULL BEGIN SELECT RAISE(ABORT,'This database contains DingTalk channels and requires a newer Yobo service.'); END`); e != nil {
		return e
	}
	if _, e = tx.Exec(`CREATE TRIGGER IF NOT EXISTS require_assistant_schema BEFORE UPDATE OF body ON state WHEN json_type(OLD.body,'$.assistant') IS NOT NULL AND json_type(NEW.body,'$.assistant') IS NULL BEGIN SELECT RAISE(ABORT,'This database requires Yobo assistant schema version 4.'); END`); e != nil {
		return e
	}
	if _, e = tx.Exec(`CREATE TRIGGER IF NOT EXISTS require_device_sync_schema BEFORE UPDATE OF body ON state WHEN json_type(NEW.body,'$.deviceSync.environmentId') IS NULL BEGIN SELECT RAISE(ABORT,'This database requires Yobo device sync schema version 5.'); END`); e != nil {
		return e
	}
	if b != nil {
		if _, e = tx.Exec("INSERT INTO state(id,body) VALUES(1,?) ON CONFLICT(id) DO UPDATE SET body=excluded.body", string(b)); e != nil {
			return e
		}
	}
	if _, e = tx.Exec("INSERT INTO events(seq,body) VALUES(?,?)", sequence, string(ev)); e != nil {
		return e
	}
	if s.schemaVersion < entityVersion {
		if _, e = tx.Exec(fmt.Sprintf("PRAGMA user_version=%d", entityVersion)); e != nil {
			return e
		}
		if e = verifyConversion(tx, next); e != nil {
			return e
		}
	}
	if kind == "service.started" {
		if _, e = tx.Exec(syncSchema + syncHistorySchema); e != nil {
			return e
		}
		if e = migrateSyncProjection(tx, &s.state); e != nil {
			return e
		}
		if e = migrateSyncLog(tx, now); e != nil {
			return e
		}
		if e = migrateHistoryReplay(tx); e != nil {
			return e
		}
	}
	if readAck {
		e = persistReadSync(tx, &next, rows, sequence, now)
	} else {
		e = persistSyncObjects(tx, &s.state, &next, sequence, now, kind == "service.started", rows)
	}
	if e != nil {
		return e
	}
	// Keep the last acknowledged watermark in place until SQLite commits.
	if e = s.stageSyncCheckpoint(next.Sync, sequence, eventID); e != nil {
		return e
	}
	if e = tx.Commit(); e != nil {
		return s.stopAtUnconfirmedCheckpoint(e)
	}
	if e = s.confirmSyncCheckpoint(); e != nil {
		return s.stopAtUnconfirmedCheckpoint(e)
	}
	if !readAck && kind != "service.started" {
		observeCommit(&s.state, &next, rows)
	}
	next.directReply = ""
	next.inputObservation = nil
	if !readAck {
		clear(s.activity)
		s.messageIndex = make(map[string]int, len(next.Messages))
		for i := range next.Messages {
			s.messageIndex[next.Messages[i].ID] = i
		}
		s.runIndex = make(map[string]int, len(next.Runs))
		s.liveRuns = nil
		for i := range next.Runs {
			s.runIndex[next.Runs[i].ID] = i
			if !IsTerminal(next.Runs[i].Status) {
				s.liveRuns = append(s.liveRuns, i)
			}
		}
		s.workIndex = make(map[string]int, len(next.WorkItems))
		for i := range next.WorkItems {
			s.workIndex[next.WorkItems[i].ID] = i
		}
	}
	s.state, s.sequence = next, sequence
	s.schemaVersion = entityVersion
	s.wakeListeners()
	return nil
}

func (s *Store) stopAtUnconfirmedCheckpoint(err error) error {
	// Restart will resolve the pending watermark against the committed event.
	// Until then, sync cannot mix the new projection with old authorization.
	s.checkpointErr = fmt.Errorf("%w: %w", ErrStoreCheckpoint, err)
	s.wakeListeners()
	return s.checkpointErr
}

func (s *Store) wakeListeners() {
	for ch := range s.listeners {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}
func (s *Store) Events(after int64) ([]Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.checkpointErr != nil {
		return nil, s.checkpointErr
	}
	rows, e := s.db.Query("SELECT seq,body FROM events WHERE seq>? ORDER BY seq LIMIT 200", after)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	events := []Event{}
	for rows.Next() {
		var seq int64
		var body []byte
		if e = rows.Scan(&seq, &body); e != nil {
			return nil, e
		}
		var event Event
		if e = json.Unmarshal(body, &event); e != nil {
			return nil, e
		}
		event.Sequence = seq
		events = append(events, event)
	}
	return events, rows.Err()
}
func (s *Store) Subscribe() (chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	s.mu.Lock()
	s.listeners[ch] = true
	s.mu.Unlock()
	return ch, func() { s.mu.Lock(); delete(s.listeners, ch); s.mu.Unlock() }
}
