package state

import (
	"crypto/sha256"
	"encoding/hex"
)

// ConversationView is derived from one committed state, never from a page of
// messages. The owner checks every command again against the write transaction.
type ConversationView struct {
	StopVersion   string                     `json:"stopVersion,omitempty"`
	Stopping      bool                       `json:"stopping,omitempty"`
	EditMessageID string                     `json:"editMessageId,omitempty"`
	EditBlocked   bool                       `json:"editBlocked,omitempty"`
	EditHarness   string                     `json:"editHarness,omitempty"`
	ProgressRunID string                     `json:"progressRunId,omitempty"`
	Progress      map[string]RunPresentation `json:"progress,omitempty"`
}

type RunPresentation struct {
	Status       string `json:"status"`
	Worker       bool   `json:"worker,omitempty"`
	Nested       bool   `json:"nested,omitempty"`
	ChildWorking bool   `json:"childWorking,omitempty"`
}

type StopConversationInput struct {
	Version string `json:"version" required:"true"`
}

// A delegated request may be represented in several conversations. Propagate
// busy work back through its ancestors without exposing those other Runs.
func (st *State) EditBusy(active func(string) bool) map[string]bool {
	busy, runBusy := map[string]bool{}, map[string]bool{}
	parents := map[string]string{}
	for i := range st.Runs {
		r := &st.Runs[i]
		parents[r.ID] = r.ParentID
		if !IsTerminal(r.Status) || active != nil && active(r.ID) {
			runBusy[r.ID] = true
		}
	}
	for _, w := range st.WorkItems {
		if !IsTerminal(w.Status) {
			busy[w.ConversationID] = true
			if w.ActiveRunID != "" {
				runBusy[w.ActiveRunID] = true
			}
		}
	}
	for id := range runBusy {
		for parent := parents[id]; parent != "" && !runBusy[parent]; parent = parents[parent] {
			runBusy[parent] = true
		}
	}
	for i := range st.Runs {
		if r := &st.Runs[i]; runBusy[r.ID] {
			busy[r.ConversationID] = true
		}
	}
	for i := range st.Messages {
		if m := &st.Messages[i]; runBusy[m.RunID] {
			busy[m.ConversationID] = true
		}
	}
	for _, d := range st.Deliveries {
		if d.State == "pending" {
			busy[d.Destination] = true
		}
	}
	return busy
}

// The version covers membership and attempts, including dependent work.
// Streaming tokens and tool progress do not invalidate a click.
func stopVersion(runs []*Run) string {
	if len(runs) == 0 {
		return ""
	}
	h := sha256.New()
	for _, r := range runs {
		h.Write([]byte(r.ID + "\x00" + r.AttemptEpoch + "\x00"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (st *State) stopGroups() map[string][]*Run {
	groups := map[string][]*Run{}
	owners := map[string]string{}
	for _, c := range st.Conversations {
		if c.Source == "" && !st.MigrationLocked(c.BotID) {
			owners[c.ID] = c.BotID
		}
	}
	roots := map[string]string{}
	for i := range st.Runs {
		r := &st.Runs[i]
		// Dispatch can complete before its delegated work. Keep the owning
		// parent as an authorization anchor, but never cancel a terminal run.
		if r.DingTalkReceipt != "" || r.Historical || r.BotID == "" || owners[r.ConversationID] != r.BotID {
			continue
		}
		if r.ParentID == "" || r.WorkItemID != "" {
			roots[r.ID] = r.ConversationID
		}
	}
	for i := range st.Runs {
		r := &st.Runs[i]
		if IsTerminal(r.Status) || r.DingTalkReceipt != "" || r.Historical {
			continue
		}
		own, parent := roots[r.ID], roots[r.ParentID]
		if own != "" {
			groups[own] = append(groups[own], r)
		}
		if parent != "" && parent == r.ConversationID && parent != own {
			groups[parent] = append(groups[parent], r)
		}
	}
	return groups
}

func (st *State) StopTargets(id, version string) ([]*Run, error) {
	runs := st.stopGroups()[id]
	if version == "" || stopVersion(runs) != version {
		return nil, ErrSyncContext
	}
	return runs, nil
}

func (st *State) ConversationViews() map[string]ConversationView {
	views := make(map[string]ConversationView, len(st.Conversations))
	engines := map[string]string{}
	for _, b := range st.Bots {
		engines[b.ID] = b.Engine
	}
	users := map[string]bool{}
	lastUser := map[string]int{}
	for i := range st.Messages {
		m := &st.Messages[i]
		if m.Role == "user" && m.ExchangeKind == "" {
			users[m.RunID] = true
			lastUser[m.ConversationID] = i
		}
	}
	active := map[string][]*Run{}
	byID := map[string]*Run{}
	children := map[string][]*Run{}
	for i := range st.Runs {
		r := &st.Runs[i]
		byID[r.ID] = r
		if !IsTerminal(r.Status) {
			active[r.ConversationID] = append(active[r.ConversationID], r)
			if r.ParentID != "" {
				children[r.ParentID] = append(children[r.ParentID], r)
			}
		}
	}
	approval := map[string]bool{}
	for _, a := range st.Approvals {
		if a.Status == "pending" || a.Status == "deferred" {
			approval[a.RunID] = true
		}
	}
	busy, groups := st.EditBusy(nil), st.stopGroups()
	for _, c := range st.Conversations {
		var v ConversationView
		if targets := groups[c.ID]; len(targets) > 0 {
			v.StopVersion = stopVersion(targets)
			v.Stopping = true
			for _, r := range targets {
				if r.Status != "cancelling" {
					v.Stopping = false
					break
				}
			}
		}
		latest := ""
		if i, ok := lastUser[c.ID]; ok {
			m := &st.Messages[i]
			latest = m.RunID
			if c.Source == "" && !m.Historical && !st.MigrationLocked(c.BotID) {
				v.EditMessageID, v.EditBlocked = m.ID, busy[c.ID]
				if r := byID[latest]; r != nil && r.BotID == c.BotID && r.CheckEditHarness(engines[c.BotID]) != nil {
					v.EditHarness = r.Engine
				}
			}
		}
		best := -1
		for _, r := range active[c.ID] {
			if r.BotID != c.BotID {
				continue
			}
			p := RunPresentation{Status: r.Status, Worker: r.Role == "worker" || r.Phase == "worker"}
			parent := byID[r.ParentID]
			p.Nested = parent != nil && parent.BotID == c.BotID && parent.ConversationID == c.ID && !IsTerminal(parent.Status) && !users[r.ID]
			waitApproval, waitInput := approval[r.ID], false
			for _, child := range children[r.ID] {
				if child.ConversationID != c.ID || child.Status == "cancelling" {
					continue
				}
				p.ChildWorking = p.ChildWorking || child.BotID == c.BotID && child.Status == "running"
				waitApproval = waitApproval || approval[child.ID] || r.Status == "waiting_dependency" && child.Status == "waiting_approval"
				waitInput = waitInput || r.Status == "waiting_dependency" && child.Status == "waiting_input"
			}
			if waitApproval && r.Status != "cancelling" {
				p.Status = "waiting_approval"
			} else if waitInput {
				p.Status = "waiting_input"
			}
			if v.Progress == nil {
				v.Progress = map[string]RunPresentation{}
			}
			v.Progress[r.ID] = p
			if p.Nested {
				continue
			}
			// Prefer the router, then a running reply, then the latest user turn.
			score := 0
			if !p.Worker {
				score += 4
			}
			if r.Status != "queued" {
				score += 2
			}
			if r.ID == latest {
				score++
			}
			if score > best || score == best && r.Status != "queued" {
				best, v.ProgressRunID = score, r.ID
			}
		}
		views[c.ID] = v
	}
	return views
}
