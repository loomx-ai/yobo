package state

import (
	"database/sql"
	"errors"
	"math"
	"slices"
	"time"
)

const activitySchema = `CREATE TABLE IF NOT EXISTS run_activity (
 run TEXT PRIMARY KEY, attempt TEXT NOT NULL, work TEXT NOT NULL, elapsed INTEGER NOT NULL CHECK(elapsed>=0))`

// Only elapsed time is outside the business cursor. The next business
// transaction folds every delta into its Run and Work, deleting the journal
// in the same commit. A crash can therefore never charge a second time.
type activityDelta struct {
	attempt, work string
	elapsed       int64
}

func readActivity(db *sql.DB) (map[string]activityDelta, error) {
	rows, err := db.Query("SELECT run, attempt, work, elapsed FROM run_activity")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	deltas := map[string]activityDelta{}
	for rows.Next() {
		var id string
		var d activityDelta
		if err := rows.Scan(&id, &d.attempt, &d.work, &d.elapsed); err != nil {
			return nil, err
		}
		deltas[id] = d
	}
	return deltas, rows.Err()
}

func applyActivity(st *State, deltas map[string]activityDelta) error {
	for id, d := range deltas {
		r := st.Run(id)
		if r == nil || IsTerminal(r.Status) || r.AttemptEpoch != d.attempt || r.WorkItemID != d.work || d.elapsed < 0 || r.ActiveElapsedMS > math.MaxInt64-d.elapsed {
			return errors.New("Invalid execution clock checkpoint.")
		}
		r.ActiveElapsedMS += d.elapsed
		if w := st.WorkItem(d.work); w != nil {
			if w.ActiveElapsedMS > math.MaxInt64-d.elapsed {
				return errors.New("Invalid work clock checkpoint.")
			}
			w.ActiveElapsedMS += d.elapsed
		}
	}
	return nil
}

func (s *Store) withActivity() (State, error) {
	st := s.state
	if len(s.activity) > 0 {
		st.Runs = slices.Clone(st.Runs)
		st.WorkItems = slices.Clone(st.WorkItems)
		if err := applyActivity(&st, s.activity); err != nil {
			return State{}, err
		}
	}
	return st, nil
}

// LiveView is only for revalidating a workspace base. Expose active clocks
// and notice validity without walking finished Runs or copying history.
func (s *Store) LiveView() (State, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.state
	st.Runs, st.WorkItems, st.Tools = nil, nil, nil
	st.Messages = nil
	for _, item := range st.Assistant.Items {
		if i, ok := s.messageIndex[item.EvidenceMessageID]; ok {
			st.Messages = append(st.Messages, s.state.Messages[i])
		}
	}
	seen := map[string]bool{}
	for _, i := range s.liveRuns {
		run := s.state.Runs[i]
		st.Runs = append(st.Runs, run)
		if j, ok := s.workIndex[run.WorkItemID]; ok && !seen[run.WorkItemID] {
			st.WorkItems = append(st.WorkItems, s.state.WorkItems[j])
			seen[run.WorkItemID] = true
		}
	}
	_ = applyActivity(&st, s.activity)
	return st, s.sequence
}

// Tick evaluates policy against the same locked version as the increment.
// Expiry, revocation and exhausted budgets remain business decisions. Only
// ordinary ticks bypass the event log and the full write path.
func (s *Store) Tick(id, epoch string, elapsed int64, now time.Time, budget int64, allowed func(*State) bool) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.checkpointErr != nil {
		return true, s.checkpointErr
	}
	index, ok := s.runIndex[id]
	if !ok {
		return false, nil
	}
	r := &s.state.Runs[index]
	if r.AttemptEpoch != epoch || IsTerminal(r.Status) {
		return false, nil
	}
	if elapsed < 0 || s.activity[id].elapsed > math.MaxInt64-elapsed {
		return true, errors.New("Invalid execution clock increment.")
	}
	if !allowed(&s.state) || r.Historical || s.state.MigrationLocked(r.BotID) {
		return true, nil
	}
	if r.Status == "waiting_approval" {
		expired := func(p Approval) bool {
			if p.RunID != id || (p.Status != "pending" && p.Status != "deferred" && p.Status != "expired") {
				return false
			}
			deadline, _ := time.Parse(time.RFC3339Nano, p.Expires)
			return !deadline.After(now)
		}
		if !slices.ContainsFunc(s.state.Approvals, expired) {
			return false, nil
		}
		return true, s.updateLocked("run.activity", r.ConversationID, id, func(st *State, _ int64) error {
			for i, p := range st.Approvals {
				if expired(p) {
					st.Approvals[i].Status = "expired"
				}
			}
			st.Run(id).Error = "The approval deadline has expired."
			return nil
		})
	}
	d := activityDelta{epoch, r.WorkItemID, s.activity[id].elapsed + elapsed}
	total := r.ActiveElapsedMS + d.elapsed
	if j, ok := s.workIndex[r.WorkItemID]; ok {
		w := &s.state.WorkItems[j]
		total = w.ActiveElapsedMS + elapsed
		for _, other := range s.activity {
			if other.work == w.ID {
				total += other.elapsed
			}
		}
	}
	if total >= budget {
		return true, s.updateLocked("run.activity", r.ConversationID, id, func(st *State, _ int64) error {
			current := st.Run(id)
			current.ActiveElapsedMS += elapsed
			if w := st.WorkItem(current.WorkItemID); w != nil {
				w.ActiveElapsedMS += elapsed
			}
			current.Error = "The active execution budget has been exhausted."
			return nil
		})
	}
	if _, err := s.db.Exec("INSERT OR REPLACE INTO run_activity VALUES(?,?,?,?)", id, epoch, d.work, d.elapsed); err != nil {
		return true, s.stopAtUnconfirmedCheckpoint(err)
	}
	s.activity[id] = d
	return false, nil
}
