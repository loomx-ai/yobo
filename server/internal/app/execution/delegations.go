package execution

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"yobo/server/internal/app/connections"
	"yobo/server/internal/chat"
	"yobo/server/internal/state"
)

// Explicit mentions are known destinations: dispatch each once without relying
// on a model to remember every recipient. Workers still have no delegation tools.
func (a *Service) processDelegations(ctx context.Context, r state.Run, targets []string) {
	err := a.store.Update("delegations.created", r.ConversationID, r.ID, func(st *state.State) error {
		parent := st.Run(r.ID)
		if ctx.Err() != nil || parent == nil || terminal(parent.Status) || parent.Status == "cancelling" {
			return errors.New("The initiating Run has stopped.")
		}
		// An older build may have queued implicit targets from synchronized text.
		// Never expand those into child Runs, even after a restart.
		if parent.SyncedInput {
			return errors.New("The user has not authorized this delegation target. Ask the user to select a Bot with @.")
		}
		seen := map[string]bool{}
		source := r.BotID
		if b := st.Bot(r.BotID); b != nil {
			source = b.Name
		}
		goal := r.Goal
		var quote *chat.MessageQuote
		for _, m := range st.Messages {
			if m.RunID == r.ID && m.Role == "user" && m.ExchangeKind == "" {
				goal, quote = m.Text, m.Quote
				break
			}
		}
		for _, id := range targets {
			if seen[id] || id == r.BotID {
				continue
			}
			seen[id] = true
			child := state.Run{ID: state.ID(), ConversationID: r.ConversationID, BotID: id, ParentID: r.ID, RequestID: state.ID(), Goal: goal, Expected: "Complete the part of this request assigned to you and report actual results.", Workdir: r.Workdir, Status: "queued", Phase: "worker", Files: append([]string{}, r.Files...), NativeIDs: []string{}, Created: state.Now(), Updated: state.Now()}
			child.Input = fmt.Sprintf("From Bot %s (ID: %s). Complete only the part assigned to you. Your final reply will appear under your name in the originating conversation. Address the user directly.", source, r.BotID)
			child.Input = chat.WithQuote(child.Input, quote)
			b := st.Bot(id)
			if b != nil {
				child.Engine, child.Model, child.ReasoningEffort = b.Engine, st.BotModel(*b), b.ReasoningEffort
				child.ServiceTier = b.ServiceTier
				child.ApprovalMode = botApprovalMode(*b)
				child.Instructions = "Your name: " + b.Name + ". Role: " + b.Role + "\n" + b.Instructions
			}
			attachWork(st, &child, "message", r.RequestID)
			if b == nil {
				setRunState(st, &child, "failed", child.Phase, "", errors.New("The target Bot does not exist."))
			}
			child.AppRefs = connections.RefsForChild(r, child.BotID)
			st.Runs = append(st.Runs, child)
			recordExchangeRequest(st, r, child)
		}
		parent = st.Run(r.ID)
		setRunState(st, parent, "completed", "dispatched", "", nil)
		syncExchangeReplies(st)
		return nil
	})
	if err != nil {
		if ctx.Err() != nil {
			_ = a.status(r.ID, "cancelled", "stopped", "", nil)
		} else {
			_ = a.status(r.ID, "failed", "worker", "", err)
		}
		return
	}
	a.signal()
}

// Each side sees the same exchange, while the child keeps the originating
// conversation's execution scope. Exchange messages never enter private history.
func recordExchangeRequest(st *state.State, parent, child state.Run) {
	conversations := []string{parent.ConversationID}
	if st.Bot(child.BotID) != nil {
		c := st.EnsureBotConversation(child.BotID)
		conversations = append(conversations, c.ID)
	}
	for _, conversation := range conversations {
		st.Messages = append(st.Messages, chat.Message{ID: state.ID(), ConversationID: conversation, RunID: child.ID, Role: "bot", Text: child.Goal, Files: append([]string{}, child.Files...), FromBotID: parent.BotID, ToBotID: child.BotID, ExchangeKind: "request", Created: child.Created})
	}
}

// Run state and its visible reply are persisted together, including cancellation
// and restart recovery. Repeated status updates cannot duplicate a reply.
func syncExchangeReplies(st *state.State) {
	requests := []chat.Message{}
	replied := map[string]bool{}
	for _, m := range st.Messages {
		if m.ExchangeKind == "request" {
			requests = append(requests, m)
		}
		if m.ExchangeKind == "reply" {
			replied[m.ConversationID+":"+m.RunID] = true
		}
	}
	for _, request := range requests {
		r := st.Run(request.RunID)
		if r == nil {
			continue
		}
		w := st.WorkItem(r.WorkItemID)
		if w != nil {
			if !terminal(w.Status) {
				continue
			}
			r = st.Run(w.ActiveRunID)
		}
		if r == nil {
			continue
		}
		key := request.ConversationID + ":" + r.ID
		if !terminal(r.Status) || replied[key] {
			continue
		}
		text := r.Result
		status, failure := r.Status, r.Error
		runs := map[string]bool{r.ID: true}
		if w != nil {
			text, status, failure = w.Result, w.Status, w.Error
			if status == "completed" && strings.TrimSpace(r.Result) != "" {
				text = r.Result
			}
			for _, id := range w.RunIDs {
				runs[id] = true
			}
		}
		if failure != "" {
			text += "\n" + failure
		}
		if strings.TrimSpace(text) == "" {
			if status == "completed" {
				text = uiCopy(uiLanguage(st.Settings), "Completed without a text result.")
			} else {
				text = uiCopy(uiLanguage(st.Settings), "This request was not completed.")
			}
		}
		files := []string{}
		for _, f := range st.Files {
			if runs[f.RunID] && f.Kind == "artifact" {
				files = append(files, f.ID)
			}
		}
		st.Messages = append(st.Messages, chat.Message{ID: state.ID(), ConversationID: request.ConversationID, RunID: r.ID, Role: "bot", Text: strings.TrimSpace(text), Files: files, FromBotID: request.ToBotID, ToBotID: request.FromBotID, ExchangeKind: "reply", Created: r.Updated, Unread: true})
		replied[key] = true
	}
}

// Older completed exchanges saved the report summary in place of the Bot's
// final words. Restore only those exact matches; leave failure messages intact.
func restoreExchangeReplyText(st *state.State) {
	final := map[string]*state.Run{}
	for i := range st.Runs {
		r := &st.Runs[i]
		if r.Status == "completed" && r.Report != nil && r.Report.Outcome == "result" && strings.TrimSpace(r.Result) != "" {
			final[r.ID] = r
		}
	}
	for i := range st.Messages {
		m := &st.Messages[i]
		if r := final[m.RunID]; m.ExchangeKind == "reply" && r != nil && m.FromBotID == r.BotID && m.Text == strings.TrimSpace(r.Report.Summary) {
			m.Text = strings.TrimSpace(r.Result)
		}
	}
}

func delegationTargets(r state.Run) []string {
	if r.TargetBotIDs != nil {
		return r.TargetBotIDs
	}
	if r.TargetBotID != "" {
		return []string{r.TargetBotID}
	}
	return nil
}
