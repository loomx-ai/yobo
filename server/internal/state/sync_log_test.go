package state

import (
	"errors"
	"strings"
	"testing"
	"time"

	"yobo/server/internal/chat"
)

func TestSyncLogByteLimitTrimsWholeBatchesAndKeepsSnapshotReplay(t *testing.T) {
	store, err := openTestStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Update("history.setup", "", "", func(st *State) error {
		st.Sync.Enabled = true
		st.Conversations = []chat.Conversation{{ID: "talk", BotID: "bot"}, {ID: "other", BotID: "bot"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var snapshot SyncHistory
	if err := store.ReadSync(func(r SyncReader) error {
		var err error
		snapshot, err = r.CreateHistory("phone", "talk", false)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Update("history.messages", "", "", func(st *State) error {
		st.Messages = []chat.Message{
			{ID: "needed", ConversationID: "talk", Text: strings.Repeat("first", 512), Created: Now()},
			{ID: "unrelated", ConversationID: "other", Text: strings.Repeat("second", 512), Created: Now()},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.ReadSync(func(r SyncReader) error {
		var err error
		snapshot, err = r.FinishHistory(snapshot)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Update("history.message", "talk", "", func(st *State) error {
		st.Messages = append(st.Messages, chat.Message{ID: "latest", ConversationID: "talk", Text: "latest", Created: Now()})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var budget int64
	if err := store.db.QueryRow(`SELECT bytes FROM sync_change_batches WHERE seq=?`, store.sequence).Scan(&budget); err != nil {
		t.Fatal(err)
	}
	tx, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := trimSyncLog(tx, store.sequence, time.Now(), budget); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := store.ReadSync(func(r SyncReader) error {
		if _, err := readOrdinaryChanges(r, "talk", snapshot.Sequence); !errors.Is(err, ErrSyncContext) {
			t.Fatalf("ordinary cursor should reset after byte trimming, got %v", err)
		}
		ordinary, err := readOrdinaryChanges(r, "talk", snapshot.Through)
		if err != nil || len(ordinary) != 1 || ordinary[0].ID != "latest" {
			t.Fatalf("latest complete batch was lost: %+v, %v", ordinary, err)
		}
		replay, err := r.HistoryChanges(snapshot, snapshot.Sequence, "")
		if err != nil || len(replay) != 1 || replay[0].ID != "needed" {
			t.Fatalf("saved replay was lost or moved past the completion waterline: %+v, %v", replay, err)
		}
		var rows int
		if err := r.db.QueryRow(`SELECT COUNT(*) FROM sync_changes WHERE seq<=?`, snapshot.Through).Scan(&rows); err != nil || rows != 1 {
			t.Fatalf("expected exactly one download-pinned row below the floor, got %d, %v", rows, err)
		}
		return r.ReleaseHistory(snapshot)
	}); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM sync_changes WHERE seq<=?`, snapshot.Through).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("released pins remained below the floor: %d, %v", rows, err)
	}
}

func TestSyncLogMigratesAgedBatchesAndTrimsWhileIdle(t *testing.T) {
	dir := t.TempDir()
	store, err := openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if err := store.Update("history.setup", "talk", "", func(st *State) error {
		st.Sync.Enabled = true
		st.Conversations = []chat.Conversation{{ID: "talk", BotID: "bot"}}
		st.Messages = []chat.Message{{ID: "original", ConversationID: "talk", Text: "original", Created: Now()}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	prior := store.sequence
	aged := time.Now().UTC().Add(-syncLogAge - time.Hour)
	if _, err := store.db.Exec(`DROP TABLE sync_change_batches;
		UPDATE events SET body=json_set(body,'$.occurred_at',?) WHERE seq=?`, aged.Format(time.RFC3339Nano), prior); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	store = reopened
	if err := store.ReadSync(func(r SyncReader) error {
		if _, err := readOrdinaryChanges(r, "talk", prior-1); !errors.Is(err, ErrSyncContext) {
			t.Fatalf("aged legacy cursor should reset on reopen, got %v", err)
		}
		current, err := r.Objects("talk", "message", "", 10)
		if err != nil || len(current) != 1 || current[0].ID != "original" {
			t.Fatalf("aging removed current data: %+v, %v", current, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Update("history.message", "talk", "", func(st *State) error {
		st.Messages = append(st.Messages, chat.Message{ID: "fresh", ConversationID: "talk", Text: "fresh", Created: Now()})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.MaintainSyncLog(time.Now().Add(syncLogAge + time.Hour)); err != nil {
		t.Fatal(err)
	}
	var logRows, currentRows int
	if err := store.db.QueryRow(`SELECT (SELECT COUNT(*) FROM sync_changes),
		(SELECT COUNT(*) FROM sync_objects WHERE kind='message')`).Scan(&logRows, &currentRows); err != nil {
		t.Fatal(err)
	}
	if logRows != 0 || currentRows != 2 {
		t.Fatalf("retention while idle left %d log rows and %d current rows", logRows, currentRows)
	}
}

func readOrdinaryChanges(reader SyncReader, conversation string, after int64) ([]SyncObject, error) {
	var changes []SyncObject
	err := reader.VisitChanges(conversation, after, reader.Sequence, func(change SyncObject) error {
		changes = append(changes, change)
		return nil
	})
	return changes, err
}
