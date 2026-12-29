package state

import (
	"errors"
	"testing"
	"time"

	"yobo/server/internal/chat"
)

func TestHistoryReplayQuotaExpiresOnlyDownloadsThatExceedIt(t *testing.T) {
	dir := t.TempDir()
	store, err := openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if err := store.Update("history.setup", "", "", func(st *State) error {
		st.Sync.Enabled = true
		st.Conversations = []chat.Conversation{{ID: "talk", BotID: "bot"}, {ID: "other", BotID: "bot"}}
		st.Messages = []chat.Message{{ID: "edited", ConversationID: "talk", Text: "baseline", Created: Now()}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var active, frozen, view, other SyncHistory
	if err := store.ReadSync(func(r SyncReader) error {
		var err error
		if active, err = r.CreateHistory("phone", "talk", false); err != nil {
			return err
		}
		if frozen, err = r.CreateHistory("laptop", "talk", false); err != nil {
			return err
		}
		if frozen, err = r.FinishHistory(frozen); err != nil {
			return err
		}
		if view, err = r.CreateHistoryView("phone", "talk", "", ""); err != nil {
			return err
		}
		other, err = r.CreateHistory("phone", "other", false)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Update("history.edit", "talk", "", func(st *State) error {
		st.Messages[0].Text = "edited after starting the download"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	editSequence := store.sequence
	var replayBytes int64
	if err := store.db.QueryRow(`SELECT SUM(`+syncChangeBytes+`) FROM sync_changes WHERE conversation='talk' AND seq=?`, editSequence).Scan(&replayBytes); err != nil {
		t.Fatal(err)
	}

	// Keep the edit below the ordinary floor and rebuild the quota as an older database would on upgrade.
	if _, err := store.db.Exec(`UPDATE sync_change_batches SET recorded_at=? WHERE seq<=?`,
		time.Now().Add(-syncLogAge-time.Hour).Unix(), editSequence); err != nil {
		t.Fatal(err)
	}
	if err := store.MaintainSyncLog(time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`DROP TABLE sync_snapshot_replay`); err != nil {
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
	var activeBytes, frozenBytes, otherBytes, viewEntries int64
	if err := store.db.QueryRow(`SELECT
		(SELECT bytes FROM sync_snapshot_replay WHERE snapshot=?),
		(SELECT bytes FROM sync_snapshot_replay WHERE snapshot=?),
		(SELECT bytes FROM sync_snapshot_replay WHERE snapshot=?),
		(SELECT COUNT(*) FROM sync_snapshot_replay WHERE snapshot=?)`, active.ID, frozen.ID, other.ID, view.ID).
		Scan(&activeBytes, &frozenBytes, &otherBytes, &viewEntries); err != nil {
		t.Fatal(err)
	}
	if activeBytes != replayBytes || replayBytes <= 0 || frozenBytes != 0 || otherBytes != 0 || viewEntries != 0 {
		t.Fatalf("replay bytes for active/frozen/other and view rows: %d/%d/%d/%d, want %d/0/0/0",
			activeBytes, frozenBytes, otherBytes, viewEntries, replayBytes)
	}

	// Simulate a download at its budget so the next tombstone crosses the real limit.
	if _, err := store.db.Exec(`UPDATE sync_snapshot_replay SET bytes=? WHERE snapshot=?`, historyReplayLimit, active.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.Update("history.delete", "talk", "", func(st *State) error {
		st.Messages = nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.ReadSync(func(r SyncReader) error {
		if _, err := r.History(active.ID, active.Device, active.Conversation); !errors.Is(err, ErrSyncSnapshotExpired) {
			t.Fatalf("over-budget download should expire, got %v", err)
		}
		for _, remaining := range []SyncHistory{frozen, view, other} {
			if _, err := r.History(remaining.ID, remaining.Device, remaining.Conversation); err != nil {
				t.Fatalf("unaffected snapshot %s expired: %v", remaining.ID, err)
			}
		}
		changes, err := readOrdinaryChanges(r, "talk", r.Sequence-1)
		if err != nil || len(changes) != 1 || changes[0].ID != "edited" || len(changes[0].Value) != 0 {
			t.Fatalf("ordinary replay should still contain the committed tombstone: %+v, %v", changes, err)
		}
		replacement, err := r.CreateHistory(active.Device, active.Conversation, false)
		if err != nil {
			return err
		}
		page, err := r.HistoryPage(replacement.ID, "", 51)
		if err != nil || len(page) != 0 {
			t.Fatalf("replacement download should see the deletion: %+v, %v", page, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var oldChanges, oldObjects, oldQuota int
	if err := store.db.QueryRow(`SELECT
		(SELECT COUNT(*) FROM sync_changes WHERE seq=?),
		(SELECT COUNT(*) FROM sync_snapshot_objects WHERE snapshot=?),
		(SELECT COUNT(*) FROM sync_snapshot_replay WHERE snapshot=?)`, editSequence, active.ID, active.ID).
		Scan(&oldChanges, &oldObjects, &oldQuota); err != nil {
		t.Fatal(err)
	}
	if oldChanges != 0 || oldObjects != 0 || oldQuota != 0 {
		t.Fatalf("expired download still holds changes/objects/quota: %d/%d/%d", oldChanges, oldObjects, oldQuota)
	}
}

func TestHistoryReplaySurvivesProjectionTrimming(t *testing.T) {
	store, err := openTestStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Update("history.setup", "talk", "", func(st *State) error {
		st.Sync.Enabled = true
		st.Conversations = append(st.Conversations, chat.Conversation{ID: "talk", BotID: "bot"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var history SyncHistory
	if err := store.ReadSync(func(r SyncReader) error {
		var err error
		history, err = r.CreateHistory("phone", "talk", false)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Update("history.message", "talk", "", func(st *State) error {
		st.Messages = append(st.Messages, chat.Message{ID: "message", ConversationID: "talk", Text: "after the snapshot", Created: Now()})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Advance beyond the retention window without writing thousands of intermediate events.
	store.sequence += 5000
	if err := store.Update("history.advance", "", "", func(st *State) error {
		st.Settings.Theme = "dark"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.ReadSync(func(r SyncReader) error {
		finished, err := r.FinishHistory(history)
		if err != nil {
			return err
		}
		changes, err := r.HistoryChanges(finished, history.Sequence, "")
		if err != nil {
			return err
		}
		if len(changes) != 1 || changes[0].ID != "message" || changes[0].Revision != history.Sequence+1 {
			t.Fatalf("lost pinned change: %+v", changes)
		}
		return r.ReleaseHistory(finished)
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Update("history.trim", "", "", func(st *State) error {
		st.Settings.Theme = "light"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var retained int
	if err := store.db.QueryRow("SELECT COUNT(*) FROM sync_changes WHERE kind='message' AND id='message'").Scan(&retained); err != nil {
		t.Fatal(err)
	}
	if retained != 0 {
		t.Fatal("released snapshot kept the old change past the retention window")
	}
}
