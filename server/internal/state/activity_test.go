package state

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"yobo/server/internal/work"
)

func TestApprovalClockExcludesWaitingAndRejectsOldAttempts(t *testing.T) {
	dir := t.TempDir()
	s := historyFixture(t, dir)
	defer func() { s.Close() }()
	allowed := func(*State) bool { return true }
	now := time.Now().UTC()
	if stopped, err := s.Tick("r", "epoch", 700, now, 1000, allowed); err != nil || stopped {
		t.Fatal(stopped, err)
	}
	deadline := now.Add(2 * time.Second)
	if err := s.Update("approval.requested", "c", "r", func(st *State) error {
		st.Runs[0].Status = "waiting_approval"
		st.Approvals = []Approval{
			{ID: "one", RunID: "r", Status: "deferred", Expires: deadline.Format(time.RFC3339Nano)},
			{ID: "other", RunID: "other", Status: "pending", Expires: deadline.Format(time.RFC3339Nano)},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	s = reopened
	_, seq := s.ReadOnly()
	if stop, err := s.Tick("r", "epoch", 1000, now.Add(time.Second), 1000, allowed); stop || err != nil {
		t.Fatal("waiting consumed the active budget", stop, err)
	}
	if stop, err := s.Tick("r", "old", 1000, deadline, 1000, allowed); stop || err != nil {
		t.Fatal("obsolete attempt affected the new one", stop, err)
	}
	if st, cursor := s.ReadOnly(); cursor != seq || st.Runs[0].ActiveElapsedMS != 700 || st.Approvals[0].Status != "deferred" {
		t.Fatal("unexpected write while waiting")
	}
	if stop, err := s.Tick("r", "epoch", 1000, deadline, 1000, allowed); !stop || err != nil {
		t.Fatal("deadline did not stop the attempt", stop, err)
	}
	st, cursor := s.ReadOnly()
	if cursor != seq+1 || st.Runs[0].ActiveElapsedMS != 700 || st.Runs[0].Error != "The approval deadline has expired." ||
		st.Approvals[0].Status != "expired" || st.Approvals[1].Status != "pending" {
		t.Fatal("deadline changed a different approval or charged the active budget")
	}
}

func TestActiveBudgetAcrossRunsSharingWork(t *testing.T) {
	s := historyFixture(t, t.TempDir())
	defer s.Close()
	if err := s.Update("work", "c", "r", func(st *State) error {
		st.Runs[0].WorkItemID = "work"
		st.Runs = append(st.Runs, Run{ID: "second", BotID: "b", ConversationID: "c", WorkItemID: "work", Status: "running", AttemptEpoch: "next"})
		st.WorkItems = []work.WorkItem{{ID: "work", ActiveElapsedMS: 100}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	allowed := func(*State) bool { return true }
	_, base := s.ReadOnly()
	if stop, err := s.Tick("r", "epoch", 600, time.Now(), 1000, allowed); stop || err != nil {
		t.Fatal(stop, err)
	}
	if stop, err := s.Tick("second", "next", 300, time.Now(), 1000, allowed); !stop || err != nil {
		t.Fatal(stop, err)
	}
	st, seq := s.ReadOnly()
	if seq != base+1 || st.WorkItems[0].ActiveElapsedMS != 1000 || st.Runs[0].ActiveElapsedMS != 600 ||
		st.Runs[1].ActiveElapsedMS != 300 || st.Runs[1].Error == "" || st.Runs[0].Error != "" {
		t.Fatal("shared work did not exhaust its budget exactly once")
	}
}

func TestClockJournalAndWorkRootCommitTogether(t *testing.T) {
	for _, mode := range []string{"restart", "noop", "mark-read", "tool-update", "tool-insert", "run-update", "rollback", "commit-failed", "pending-watermark"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			s := historyFixture(t, dir)
			defer func() { s.Close() }()
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			must(s.Update("work", "c", "r", func(st *State) error {
				st.Runs[0].WorkItemID, st.Runs[0].ActiveElapsedMS = "work", 1000
				st.Runs = append(st.Runs,
					Run{ID: "second", BotID: "b", ConversationID: "c", WorkItemID: "work", Status: "running", AttemptEpoch: "epoch"},
					Run{ID: "third", BotID: "b", ConversationID: "c", WorkItemID: "other", Status: "running", AttemptEpoch: "epoch"})
				st.WorkItems = []work.WorkItem{
					{ID: "work", BotID: "b", ConversationID: "c", Status: "running", ActiveElapsedMS: 4000},
					{ID: "other", BotID: "b", ConversationID: "c", Status: "running", ActiveElapsedMS: 500},
				}
				st.Tools[0].Status = "running"
				return nil
			}))
			_, wantCursor := s.ReadOnly()
			ticks := map[string]int64{"r": 700, "second": 200, "third": 100}
			for id, elapsed := range ticks {
				stop, err := s.Tick(id, "epoch", elapsed, time.Now(), 60000, func(*State) bool { return true })
				must(err)
				if stop {
					t.Fatal("unexpected budget stop")
				}
			}
			complete := func(st *State) error {
				st.Tools[0].Status = "completed"
				return nil
			}
			wantJournal := 0
			switch mode {
			case "restart":
				wantJournal = len(ticks)
			case "noop":
				must(s.Update("noop", "", "", func(*State) error { return nil }))
				wantJournal = len(ticks)
			case "mark-read":
				must(s.MarkRead("c", []string{"a"}, nil))
				wantCursor++
				wantJournal = len(ticks)
			case "rollback":
				_, err := s.db.Exec("CREATE TRIGGER reject_event BEFORE INSERT ON events BEGIN SELECT RAISE(ABORT,'test rollback'); END")
				must(err)
				if err = s.Update("complete", "c", "r", complete); err == nil {
					t.Fatal("expected event insertion to fail")
				}
				_, err = s.db.Exec("DROP TRIGGER reject_event")
				must(err)
				wantJournal = len(ticks)
			case "commit-failed":
				// Fail COMMIT after staging the pending watermark, not the event INSERT.
				_, err := s.db.Exec(`PRAGMA foreign_keys=ON;
					CREATE TABLE reject_commit (parent INTEGER REFERENCES events(seq) DEFERRABLE INITIALLY DEFERRED);
					CREATE TRIGGER fail_complete AFTER INSERT ON events WHEN json_extract(NEW.body,'$.type')='complete'
					BEGIN INSERT INTO reject_commit VALUES(-1); END`)
				must(err)
				if err := s.Update("complete", "c", "r", complete); !errors.Is(err, ErrStoreCheckpoint) {
					t.Fatalf("expected unconfirmed commit, got %v", err)
				}
				wantJournal = len(ticks)
			case "pending-watermark":
				leaveCommittedCheckpointPending(t, s, complete)
				wantCursor++
			default:
				must(s.Update(mode, "c", "r", func(st *State) error {
					switch mode {
					case "tool-update":
						return complete(st)
					case "tool-insert":
						st.Tools = append(st.Tools, ToolRecord{ID: "new", RunID: "r", Status: "running"})
					case "run-update":
						st.Runs[0].Updated = Now()
					}
					return nil
				}))
				wantCursor++
			}
			for restart := range 3 {
				if restart > 0 {
					must(s.Close())
					reopened, err := openTestStore(dir)
					must(err)
					s = reopened
					wantCursor++
					wantJournal = 0
				}
				st, cursor := s.ReadOnly()
				var journal int
				durable, err := openRestoreReadOnly(filepath.Join(dir, "yobo.sqlite"))
				must(err)
				err = durable.QueryRow("SELECT COUNT(*) FROM run_activity").Scan(&journal)
				must(errors.Join(err, durable.Close()))
				if journal != wantJournal || cursor != wantCursor {
					t.Fatalf("restart %d: journal=%d cursor=%d, want %d/%d", restart, journal, cursor, wantJournal, wantCursor)
				}
				a, b, w := st.Run("r").ActiveElapsedMS, st.Run("second").ActiveElapsedMS, st.WorkItem("work").ActiveElapsedMS
				if a != 1700 || b != 200 || w != 4900 {
					t.Fatalf("restart %d: run clocks %d/%d, work clock %d, want 1700/200/4900", restart, a, b, w)
				}
				if st.Run("third").ActiveElapsedMS != 100 || st.WorkItem("other").ActiveElapsedMS != 600 {
					t.Fatalf("restart %d: independent work clock changed", restart)
				}
				if (mode == "rollback" || mode == "commit-failed") && st.Tools[0].Status != "running" {
					t.Fatal("failed transaction published a tool update")
				}
			}
		})
	}
}
