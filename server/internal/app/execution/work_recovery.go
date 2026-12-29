package execution

import (
	"errors"
	"time"

	"yobo/server/internal/app/dingtalkchannel"
	"yobo/server/internal/chat"
	"yobo/server/internal/routines"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
)

func Recover(st *state.State, dir string) {
	recoverEventTasks(st)
	recoverWork(st)
	now := time.Now()
	recoverCodexShutdown(st, dir, now)
	recoverOutputHolds(st, dir, now)
	restoreExchangeReplyText(st)
	for i := range st.Approvals {
		if st.Approvals[i].Status == "pending" || st.Approvals[i].Status == "deferred" {
			st.Approvals[i].Status = "expired"
		}
	}
	syncExchangeReplies(st)
}

func recoverEventTasks(st *state.State) {
	restored := st.EnvironmentHold == state.RestoreEnvironmentHold
	retired := make(map[string]bool)
	for i := range st.Routines {
		r := &st.Routines[i]
		if r.EventTrigger == nil || r.Deleted {
			continue
		}
		if r.EventTrigger.Kind == routines.EventUnconfiguredKind {
			r.Enabled, r.ListenerStatus, r.EventEnabledAt = false, routines.EventNeedsSetupStatus, ""
			continue
		}
		if !r.EventTrigger.Supported() {
			retired[r.ID] = true
			if r.Enabled || r.ListenerStatus != "unavailable" {
				r.Enabled, r.ListenerStatus, r.EventEnabledAt = false, "unavailable", ""
				r.StateVersion++
				r.EventGeneration++
				r.Updated = state.Now()
			}
			cancelUnstarted(st, r.ID, routines.EventSourceUnavailable)
			continue
		}
		if !r.Enabled {
			continue
		}
		r.ListenerStatus = "connecting"
		if restored || r.EventTrigger.DeviceID != st.Sync.EnvironmentID {
			r.Enabled, r.ListenerStatus, r.EventEnabledAt = false, "", ""
			r.StateVersion++
			r.EventGeneration++
			cancelUnstarted(st, r.ID, "Automatic task restored without live source authority.")
		}
	}
	for _, w := range st.WorkItems {
		if retired[w.RoutineID] && w.Source == eventWorkSource {
			stopWorkState(st, w.ID, false)
		}
	}
	for i := range st.Occurrences {
		e := st.Occurrences[i].Event
		if e == nil {
			continue
		}
		if e.Action == "dispatching" {
			e.Action = "unknown"
		}
		if e.Reply == "dispatching" {
			e.Reply = "unknown"
		} else if e.Reply == "pending" {
			if restored || e.Trigger.DeviceID != st.Sync.EnvironmentID {
				e.Reply = "unknown"
			} else if !e.Trigger.Supported() {
				e.Reply = "cancelled"
			}
		}
	}
}

// Older versions held the entire routine after this specific completed Codex turn.
func recoverOutputHolds(st *state.State, dir string, now time.Time) {
	const reason = "Codex did not return the requested structured final answer."
	var calendar *routines.Calendar
	for i := range st.Routines {
		r := &st.Routines[i]
		if st.EnvironmentHold != "" || !r.Enabled || r.Deleted || r.HoldReason != "The last execution requires attention. "+reason {
			continue
		}
		var last *work.WorkItem
		for j := len(st.WorkItems) - 1; j >= 0; j-- {
			if st.WorkItems[j].RoutineID == r.ID {
				last = &st.WorkItems[j]
				break
			}
		}
		if last == nil || last.Status != "failed" || last.Error != reason || last.ConnectorPending != "" || unresolvedWrite(st, last.ID) {
			continue
		}
		run := st.Run(last.ActiveRunID)
		if run == nil || run.WorkItemID != last.ID || run.Source != "routine" || run.Engine != "codex" || run.Status != "failed" || run.Phase != "worker" || run.StartState != "ended" || run.Error != reason {
			continue
		}
		if calendar == nil {
			calendar = routines.NewCalendar(dir)
		}
		r.HoldReason = ""
		after := now
		if consumed := instant(r.ConsumedThrough); consumed.After(after) {
			after = consumed
		}
		calendar.SetNext(r, after)
		r.StateVersion++
		r.Updated = stamp(now)
	}
}

func unresolvedWrite(st *state.State, workID string) bool {
	for _, in := range st.ConnectorIntents {
		if in.WorkItemID == workID && (in.Status == "dispatching" || in.Status == "unknown") {
			return true
		}
	}
	return false
}

// Only records with affirmative proof of not having started are replayable.
// Legacy queued Runs predate start intents and are deliberately not inferred safe.
func recoverWork(st *state.State) {
	restoring := st.EnvironmentHold == state.RestoreEnvironmentHold
	for i := range st.Runs {
		r := &st.Runs[i]
		if terminal(r.Status) {
			continue
		}
		if (r.Status == "queued" || r.Status == "preparing" && r.DingTalkReceipt != "") && r.StartState == "not_started" {
			continue
		}
		if restoring {
			// Settle the restored Work separately without scheduling a delivery.
			r.SetState("interrupted", r.Phase, "", errors.New(work.RecoveryReviewMessage))
			r.Report, r.DingTalkAt = nil, nil
			continue
		}
		if r.StartState == "" || r.StartState == "intent_saved" || r.StartState == "acknowledged" {
			st.EnvironmentHold = "A previous native execution may still be running. Verify the environment before resuming execution."
		}
		setRunState(st, r, "interrupted", r.Phase, "", errors.New("Yobo restarted and cannot confirm the previous execution state. Check existing files before continuing."))
		if w := st.WorkItem(r.WorkItemID); w != nil && w.Source != eventWorkSource && w.RoutineID != "" {
			if v := routine(st, w.RoutineID); v != nil {
				v.HoldReason, v.RecheckDependencies = r.Error, false
				v.StateVersion++
			}
		}
	}
	if restoring {
		quarantineRestoredWork(st)
	}
}

func quarantineRestoredWork(st *state.State) {
	for i := range st.WorkItems {
		w := &st.WorkItems[i]
		if terminal(w.Status) {
			continue
		}
		if r := st.Run(w.ActiveRunID); r != nil && r.Status == "queued" && r.RecoveryDispatch != nil &&
			r.RecoveryDispatch.DataEpoch == st.Sync.DataEpoch {
			continue
		}
		// A Work can wait for a question or connection after its Run completed.
		// Keep the prior Run result and retire only the old point of continuation.
		w.RecoveryReviewID = st.Sync.RecoveryID
		settleWorkState(st, w, "interrupted", work.RecoveryReviewMessage, chat.QuestionRecovery)
	}
	for i := range st.Messages {
		m := &st.Messages[i]
		if m.Question == nil || m.Question.Answer != "" {
			continue
		}
		m.Question.Answer = "[interrupted]"
		dingtalkchannel.ResolveQuestion(st, m, chat.QuestionRecovery)
	}
}
