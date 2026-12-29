package state

import (
	"bytes"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"modernc.org/sqlite"

	"yobo/server/internal/bots"
	"yobo/server/internal/chat"
)

func historyFixture(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	err = s.Update("fixture", "", "", func(st *State) error {
		st.Sync.PeerEnabled = true
		st.Bots = []bots.Bot{{ID: "b", Name: "bot", Engine: "codex"}}
		st.Conversations = []chat.Conversation{{ID: "c", BotID: "b"}}
		st.Messages = []chat.Message{{ID: "z", Role: "user", Text: "original", Created: Now(), RunID: "r", ConversationID: "c", Files: []string{"ref"}},
			{ID: "a", Role: "assistant", Text: "answer", Created: Now(), RunID: "r", ConversationID: "c", Unread: true, Quote: &chat.MessageQuote{MessageID: "z", Text: "original"}}}
		st.Runs = []Run{{ID: "r", BotID: "b", ConversationID: "c", AttemptEpoch: "epoch", Status: "running", ChatHistoryDigest: "private", SyncedInput: true, Files: []string{"ref"}}}
		st.Tools = []ToolRecord{{ID: "t", RunID: "r", Input: "in", Output: "out"}}
		st.Sync.Receipts = map[string]SyncReceipt{"old": {CommandID: "old", BotID: "b", MessageID: "a"}}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func legacyHistory(t *testing.T, dir string) ([]byte, int64) {
	t.Helper()
	s := historyFixture(t, dir)
	st, seq := s.ReadOnly()
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("DROP TRIGGER require_entity_schema; DROP TABLE history_rows; DROP TABLE run_activity; PRAGMA user_version=5"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("UPDATE state SET body=? WHERE id=1", string(raw)); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	return raw, seq
}

func assertHistory(t *testing.T, db *sql.DB, want []byte, seq int64, version int) {
	t.Helper()
	var actual int
	var body []byte
	var cursor int64
	if err := db.QueryRow("PRAGMA user_version").Scan(&actual); err != nil || actual != version {
		t.Fatalf("schema %d, %v", actual, err)
	}
	if err := db.QueryRow("SELECT max(seq) FROM events").Scan(&cursor); err != nil || cursor != seq {
		t.Fatalf("cursor %d, %v", cursor, err)
	}
	if err := db.QueryRow("SELECT body FROM state WHERE id=1").Scan(&body); err != nil {
		t.Fatal(err)
	}
	if version == entityVersion && (bytes.Contains(body, []byte("original")) || bytes.Contains(body, []byte("private"))) {
		t.Fatal("history duplicated in root")
	}
	st, err := decodeStored(db, body, version)
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(st)
	if err != nil || !bytes.Equal(want, got) {
		t.Fatalf("history changed: %s\nwant %s", got, want)
	}
}

func TestEntityUpgradeBackupRollbackAndRestart(t *testing.T) {
	if dir := os.Getenv("YOBO_TEST_HISTORY_CRASH_DIR"); dir != "" {
		sqlite.MustRegisterScalarFunction("abort_upgrade", 0, func(*sqlite.FunctionContext, []driver.Value) (driver.Value, error) {
			os.Exit(72)
			return nil, nil
		})
		_, err := openTestStore(dir)
		t.Fatalf("did not reach the migration transaction: %v", err)
	}
	dir := t.TempDir()
	raw, seq := legacyHistory(t, dir)
	path := filepath.Join(dir, "yobo.sqlite")
	inject, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	// Exit with all history rows and the new root staged but not committed.
	if _, err = inject.Exec("CREATE TRIGGER exit_process BEFORE INSERT ON events BEGIN SELECT abort_upgrade(); END"); err != nil {
		t.Fatal(err)
	}
	inject.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^TestEntityUpgradeBackupRollbackAndRestart$")
	cmd.Env = append(os.Environ(), "YOBO_TEST_HISTORY_CRASH_DIR="+dir)
	var exit *exec.ExitError
	if err := cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() != 72 {
		t.Fatalf("crash helper: %v", err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	assertHistory(t, db, raw, seq, 5)
	if _, err = db.Exec("DROP TRIGGER exit_process; CREATE TRIGGER crash_on_event BEFORE INSERT ON events BEGIN SELECT RAISE(ABORT,'injected'); END"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if s, err := openTestStore(dir); err == nil {
		s.Close()
		t.Fatal("injected transaction succeeded")
	}
	db, err = sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	assertHistory(t, db, raw, seq, 5)
	if _, err = db.Exec("DROP TRIGGER crash_on_event"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	var count int
	for i := 1; i <= 2; i++ {
		s, err := openTestStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		assertHistory(t, s.db, raw, seq+int64(i), entityVersion)
		s.Close()
		backups, err := filepath.Glob(filepath.Join(dir, "yobo.pre-history-*.sqlite"))
		if err != nil || len(backups) == 0 || i > 1 && len(backups) != count {
			t.Fatalf("backup count %d: %v", len(backups), err)
		}
		count = len(backups)
		for _, file := range backups {
			info, err := os.Stat(file)
			if err != nil || !info.Mode().IsRegular() || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
				t.Fatal("backup permissions")
			}
			db, err := openRestoreReadOnly(file)
			if err != nil {
				t.Fatal(err)
			}
			assertHistory(t, db, raw, seq, 5)
			db.Close()
		}
	}
}

func TestEntityClockAndCommandAtomicity(t *testing.T) {
	dir := t.TempDir()
	s := historyFixture(t, dir)
	before, seq := s.ReadOnly()
	if done, err := s.Tick("r", "epoch", 1000, time.Now(), 3000, func(*State) bool { return true }); done || err != nil {
		t.Fatal(done, err)
	}
	if err := s.Update("noop", "", "", func(*State) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, cursor := s.ReadOnly(); cursor != seq {
		t.Fatal("clock caused a business event")
	}
	guard := &SyncTransaction{Before: func(st *State) (bool, error) { _, ok := st.Sync.Receipts["read"]; return !ok, nil },
		After: func(st *State, r SyncReceipt) error { r.CommandID = "read"; st.Sync.Receipts["read"] = r; return nil }}
	if _, err := s.db.Exec("CREATE TRIGGER reject_projection BEFORE INSERT ON sync_changes BEGIN SELECT RAISE(ABORT,'injected'); END"); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkRead("c", []string{"a"}, guard); err == nil {
		t.Fatal("expected failure")
	}
	raw, _ := json.Marshal(before)
	assertHistory(t, s.db, raw, seq, entityVersion)
	if _, err := s.db.Exec("DROP TRIGGER reject_projection"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.MarkRead("c", []string{"a"}, guard); err != nil {
			t.Fatal(err)
		}
	}
	after, cursor := s.ReadOnly()
	if !before.Messages[1].Unread || after.Messages[1].Unread || after.Sync.Receipts["read"].CommittedCursor != seq+1 || cursor != seq+1 || after.Runs[0].ActiveElapsedMS != 1000 {
		t.Fatal("read, clock or replay corrupted")
	}
	s.Close()
	for range 2 {
		s, err := openTestStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		restarted, _ := s.ReadOnly()
		if restarted.Runs[0].ActiveElapsedMS != 1000 || restarted.Messages[1].Unread || restarted.Sync.Receipts["read"].CommittedCursor != seq+1 {
			t.Fatal("restart lost a receipt or charged the clock twice")
		}
		s.Close()
	}
}

func TestEntityRejectsDamagedOrFutureHistory(t *testing.T) {
	for _, inject := range []string{"UPDATE history_rows SET body='{}' WHERE kind='message'", "DELETE FROM history_rows WHERE kind='tool'", "INSERT INTO run_activity VALUES('r','wrong-attempt','',1000)", "PRAGMA user_version=999"} {
		dir := t.TempDir()
		s := historyFixture(t, dir)
		if _, err := s.db.Exec(inject); err != nil {
			t.Fatal(err)
		}
		s.Close()
		if s, err := openTestStore(dir); err == nil {
			s.Close()
			t.Fatalf("opened %s", inject)
		}
	}
}

func TestIncrementalProjectionMatchesFullRebuild(t *testing.T) {
	s := historyFixture(t, t.TempDir())
	defer s.Close()
	check := func() {
		t.Helper()
		st, _ := s.ReadOnly()
		want := syncObjects(&st, nil)
		rows, err := s.db.Query("SELECT kind,id,bot,conversation,position,permission,revision,value FROM sync_objects")
		if err != nil {
			t.Fatal(err)
		}
		actual, err := readSyncObjects(rows)
		if err != nil {
			t.Fatal(err)
		}
		if len(actual) != len(want) {
			t.Fatalf("published %d objects, want %d", len(actual), len(want))
		}
		for _, row := range actual {
			key := row.Kind + "/" + row.ID
			full, ok := want[key]
			if !ok || row.BotID != full.BotID || row.ConversationID != full.ConversationID || row.Permission != full.Permission || row.Position != full.Position || !bytes.Equal(row.Value, full.Value) {
				t.Fatalf("changed incremental projection %s: %s, want %s", key, row.Value, full.Value)
			}
		}
	}
	check()
	if err := s.MarkRead("c", []string{"a", "a"}, nil); err != nil {
		t.Fatal(err)
	}
	check()
	updates := []func(*State){
		func(st *State) { st.Messages[0].Text = "edited"; st.Runs[0].Status = "completed" },
		func(st *State) {
			st.Messages = append(st.Messages, chat.Message{ID: "receipt", Source: "routine_receipt", RunID: "r", ConversationID: "c", Text: "receipt", Created: Now()})
		},
		func(st *State) { st.Messages = append(st.Messages[:1], st.Messages[2:]...) },
		func(st *State) {
			st.Messages = append(st.Messages, chat.Message{ID: "more", Role: "assistant", ConversationID: "c", Text: "more", RunID: "r", Created: Now()})
		},
		func(st *State) { st.Runs = nil; st.Messages = nil; st.Tools = nil },
	}
	for _, change := range updates {
		if err := s.Update("change", "", "", func(st *State) error { change(st); return nil }); err != nil {
			t.Fatal(err)
		}
		check()
	}
}

func TestHistoryMutationIsolationAndIndexedClocks(t *testing.T) {
	s := historyFixture(t, t.TempDir())
	defer s.Close()
	previous, seq := s.ReadOnly()
	sentinel := errors.New("cancelled")
	if err := s.Update("abort", "", "", func(st *State) error {
		st.Runs[0].Files[0] = "new"
		st.Messages[0].Files[0] = "new"
		st.Messages[1].Quote.Text = "new"
		return sentinel
	}); !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
	if previous.Messages[0].Files[0] != "ref" || previous.Runs[0].Files[0] != "ref" || previous.Messages[1].Quote.Text != "original" {
		t.Fatal("aborted update leaked")
	}
	if err := s.Update("fixture", "", "", func(st *State) error {
		for range 1000 {
			st.Runs = append(st.Runs, Run{ID: ID(), Status: "completed"})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, tick := range []int64{700, 300} {
		if stopped, err := s.Tick("r", "epoch", tick, time.Now(), 2000, func(*State) bool { return true }); err != nil || stopped {
			t.Fatal(stopped, err)
		}
	}
	live, cursor := s.LiveView()
	if cursor != seq+1 || len(live.Runs) != 1 || len(live.Messages) != 0 || len(live.Tools) != 0 || live.Runs[0].ActiveElapsedMS != 1000 {
		t.Fatal("live view included inactive history or missed clock")
	}
	if stopped, err := s.Tick("r", "epoch", 1000, time.Now(), 2000, func(*State) bool { return true }); err != nil || !stopped {
		t.Fatal(stopped, err)
	}
	ended, cursor := s.ReadOnly()
	if cursor != seq+2 || ended.Runs[0].Error == "" || ended.Runs[0].ActiveElapsedMS != 2000 {
		t.Fatal("budget expiration not published exactly once")
	}
}
