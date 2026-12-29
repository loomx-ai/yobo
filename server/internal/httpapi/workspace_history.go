package httpapi

import (
	"yobo/server/internal/connectors"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
	"yobo/server/internal/workspace"
)

// Projection slices can share the committed state. Never filter them in place.
func pageRows[T any](rows []T, include func(*T) bool) []T {
	out := []T{}
	for i := range rows {
		if include(&rows[i]) {
			out = append(out, rows[i])
		}
	}
	return out
}

// Include the dependency closure of the visible messages and ongoing work.
// Connector cards and unresolved reviews are actionable independently of the
// transcript. The files panel explicitly requests the conversation's artifacts.
func limitPageHistory(s *PublicState, runs map[string]bool, artifacts string, outbox []dingtalk.Delivery) {
	messages, works, files, deliveries := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	addFiles := func(ids []string) {
		for _, id := range ids {
			files[id] = true
		}
	}
	for i := range s.Messages {
		m := &s.Messages[i]
		messages[m.ID] = true
		addFiles(m.Files)
		if m.Question != nil {
			works[m.Question.WorkItemID] = true
		}
	}
	for i := range s.Runs {
		r := &s.Runs[i]
		works[r.WorkItemID] = true
		if r.DeliveryID != "" {
			deliveries[r.DeliveryID] = true
		}
		addFiles(r.Files)
		if r.Report != nil {
			addFiles(r.Report.ArtifactIDs)
		}
	}
	for _, d := range outbox {
		if d.State != "sent" && d.FileID != "" {
			files[d.FileID] = true
		}
	}
	for i := range s.WorkItems {
		w := &s.WorkItems[i]
		if !state.IsTerminal(w.Status) || w.RecoveryReviewID != "" || w.ConnectorPending != "" {
			works[w.ID] = true
		}
	}
	s.Deliveries = pageRows(s.Deliveries, func(d *work.Delivery) bool {
		if d.State == "pending" || d.Held || messages[d.MessageID] || deliveries[d.ID] || runs[d.RunID] || runs[d.SummaryRunID] {
			works[d.WorkItemID] = true
			addFiles(d.Files)
			return true
		}
		return false
	})
	// Unresolved cards remain actionable even if their originating Run ended.
	for _, q := range s.ConnectionRequests {
		if q.Status == "pending" {
			works[q.WorkItemID] = true
		}
	}
	for i := range s.ConnectorIntents {
		intent := &s.ConnectorIntents[i]
		switch intent.Status {
		case "approved", "awaiting_approval", "deferred", "dispatching", "unknown":
			works[intent.WorkItemID] = true
		}
	}
	s.WorkItems = pageRows(s.WorkItems, func(w *work.WorkItem) bool { return works[w.ID] })
	s.ConnectionRequests = pageRows(s.ConnectionRequests, func(q *connectors.ConnectionRequest) bool { return works[q.WorkItemID] })
	intents := map[string]bool{}
	s.ConnectorIntents = pageRows(s.ConnectorIntents, func(i *connectors.ConnectorIntent) bool {
		if !works[i.WorkItemID] {
			return false
		}
		intents[i.ID] = true
		return true
	})
	s.ConnectorReceipts = pageRows(s.ConnectorReceipts, func(r *connectors.ConnectorReceipt) bool { return intents[r.IntentID] })
	s.Approvals = pageRows(s.Approvals, func(a *state.Approval) bool {
		return a.Status == "pending" || a.Status == "deferred" || intents[a.IntentID] || runs[a.RunID]
	})
	s.Files = pageRows(s.Files, func(f *workspace.File) bool {
		return files[f.ID] || runs[f.RunID] || artifacts != "" && f.ConversationID == artifacts && f.Kind == "artifact"
	})
}
