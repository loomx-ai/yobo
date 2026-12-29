package execution

import (
	"slices"

	"yobo/server/internal/chat"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
)

// Snapshot the committed result before a user can continue or retry the work.
// Delivery may run later; it must not read mutable work state as its payload.
func newWorkDelivery(st *state.State, w *work.WorkItem) work.Delivery {
	var report *work.WorkReport
	run := st.Run(w.ActiveRunID)
	if run != nil {
		report = run.Report
	}
	var files []string
	for _, f := range st.Files {
		if f.Kind != "artifact" || !slices.Contains(w.RunIDs, f.RunID) {
			continue
		}
		if report != nil && len(report.ArtifactIDs) > 0 && !slices.Contains(report.ArtifactIDs, f.ID) {
			continue
		}
		files = append(files, f.ID)
	}
	prev := previousRoutineDelivery(st, w)
	d := w.NewDelivery(state.ID(), state.Now(), report, files, prev)
	if run != nil && run.Phase == "shutdown" && w.Status == "cancelled" && w.Source == "routine" &&
		w.DeliveryPolicy == "on_change" && len(files) == 0 && d.Text == "" && d.WorkError == "" && !unresolvedWrite(st, w.ID) {
		if r := routine(st, w.RoutineID); r != nil && r.Schedule.Kind != "once" {
			d.Quiet = true
		}
	}
	if r := routine(st, w.RoutineID); r != nil && (w.Status == "failed" || w.Status == "interrupted") && r.Enabled && !r.Deleted {
		d.Held = st.EnvironmentHold != "" || r.HoldReason != ""
		if !d.Held {
			d.NextAt = r.NextAt
		}
	}
	if prev != nil && prev.WorkStatus == "failed" && prev.WorkError != "" {
		if d.Quiet {
			d.Quiet, d.Recovered = false, true
		} else if w.Status == "failed" && prev.WorkError == d.WorkError && prev.Held == d.Held && d.Text == "" && len(d.Files) == 0 {
			d.Quiet = true
		}
	}
	return d
}

// Use settlement order, not dispatch order or a mutable WorkItem.Result.
// Index the matching work once so interleaved tasks cost a single history scan.
func previousRoutineDelivery(st *state.State, w *work.WorkItem) *work.Delivery {
	if w.Source != "routine" || w.RoutineID == "" || (w.Status != "failed" && w.DeliveryPolicy != "on_change") {
		return nil
	}
	revisions := make(map[string]int)
	for i := range st.WorkItems {
		item := &st.WorkItems[i]
		if item.RoutineID == w.RoutineID {
			revisions[item.ID] = item.Revision
		}
	}
	for i := len(st.Deliveries) - 1; i >= 0; i-- {
		prev := &st.Deliveries[i]
		revision, ok := revisions[prev.WorkItemID]
		if !ok {
			continue
		}
		if revision != w.Revision || prev.Destination != w.ConversationID || prev.State == "failed" {
			return nil
		}
		// An orderly shutdown did not produce a new observation to compare.
		if prev.Quiet && prev.WorkStatus == "cancelled" {
			continue
		}
		return prev
	}
	return nil
}

// Posting the original, confirmed result is deliberately deterministic. It is
// safe to repeat after a crash: message identity and posted state commit together.
func (a *Service) flushDeliveries() {
	st := a.store.BusinessView()
	pending := false
	for _, d := range st.Deliveries {
		if d.State == "pending" {
			pending = true
			break
		}
	}
	if !pending {
		return
	}
	_ = a.store.Update("delivery.changed", "", "", func(st *state.State) error {
		for i := range st.Deliveries {
			d := &st.Deliveries[i]
			if d.State != "pending" {
				continue
			}
			if d.RunID == "" { // Restore an older pending delivery when still provable.
				w := st.WorkItem(d.WorkItemID)
				if w == nil || w.ResultVersion != d.ResultVersion {
					d.State, d.Error = "failed", "The result version is unavailable."
					continue
				}
				before := *st
				before.Deliveries = st.Deliveries[:i]
				saved := newWorkDelivery(&before, w)
				saved.ID, saved.Created = d.ID, d.Created
				*d = saved
			}
			if d.Quiet {
				d.State = "quiet"
				continue
			}
			// Cross-Bot exchange replies are already transactionally mirrored.
			mirrored := false
			for _, m := range st.Messages {
				if m.RunID == d.RunID && m.ConversationID == d.Destination && m.ExchangeKind == "reply" {
					d.MessageID = m.ID
					mirrored = true
					break
				}
			}
			if !mirrored {
				d.MessageID = state.ID()
				message := chat.Message{ID: d.MessageID, ConversationID: d.Destination, RunID: d.RunID, Role: "assistant", Text: d.MessageText(), Files: d.Files, Created: state.Now(), Unread: true}
				if w := st.WorkItem(d.WorkItemID); w != nil && w.Source == eventWorkSource {
					message.Source = eventWorkSource
				}
				st.Messages = append(st.Messages, message)
			}
			d.State = "posted"
		}
		return nil
	})
}
