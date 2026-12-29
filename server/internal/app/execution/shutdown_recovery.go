package execution

import (
	"time"

	"yobo/server/internal/engine"
	"yobo/server/internal/routines"
	"yobo/server/internal/state"
)

const nativeStopHold = "A native execution did not confirm its stop. Check previous commands and files before resuming."

// Older desktops cancelled the Codex transport together with the turn. The
// interrupt wait then reported a timeout even on an orderly exit. Only repair
// that exact persisted failure, before starting any new engine processes.
func recoverCodexShutdown(st *state.State, dir string, now time.Time) {
	const reason = "context canceled\nNative execution state is unknown: Codex interrupt confirmation timed out"
	if st.EnvironmentHold != "" && st.EnvironmentHold != nativeStopHold {
		return
	}
	held := map[string]*routines.Routine{}
	for i := range st.Routines {
		r := &st.Routines[i]
		if r.HoldReason == reason && !r.Deleted && !st.MigrationLocked(r.BotID) {
			held[r.ID] = r
		}
	}
	if len(held) == 0 {
		return
	}
	affected := map[string]bool{}
	verified := map[string]*routines.Routine{}
	for i := range st.Runs {
		run := &st.Runs[i]
		if run.Historical || run.Status != "interrupted" {
			continue
		}
		if run.Engine != "codex" || run.Error != reason || run.StartState != "ended" {
			return
		}
		w := st.WorkItem(run.WorkItemID)
		if w == nil || w.ActiveRunID != run.ID || w.Status != "interrupted" || w.Error != reason ||
			w.ConnectorPending != "" || unresolvedWrite(st, w.ID) {
			return
		}
		r := held[w.RoutineID]
		if r == nil || r.BotID != run.BotID || r.ConversationID != run.ConversationID {
			return
		}
		affected[run.ID] = true
		verified[r.ID] = r
	}
	if len(verified) != len(held) {
		return
	}
	for _, tool := range st.Tools {
		if affected[tool.RunID] && tool.Status != "completed" && tool.Status != "failed" {
			return
		}
	}
	if !engine.PreviousCodexStopped(dir) {
		return
	}
	st.EnvironmentHold = ""
	calendar := routines.NewCalendar(dir)
	for _, r := range held {
		r.HoldReason, r.RecheckDependencies = "", false
		if r.Enabled && r.EventTrigger == nil {
			after := now
			if consumed := instant(r.ConsumedThrough); consumed.After(after) {
				after = consumed
			}
			calendar.SetNext(r, after)
		}
		r.StateVersion++
		r.Updated = stamp(now)
	}
}
