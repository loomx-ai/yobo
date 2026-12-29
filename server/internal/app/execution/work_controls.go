package execution

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"yobo/server/internal/app/connections"
	"yobo/server/internal/app/dingtalkchannel"
	"yobo/server/internal/chat"
	"yobo/server/internal/connectors"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/engine"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
	"yobo/server/internal/workspace"
)

const reportAcknowledgment = "Proposed report recorded. End the turn so the result can be published or the user's answer requested."

func reportWorkTool() engine.ToolSpec {
	return engine.ToolSpec{Name: "report_work", Description: "Submit result metadata or a question. Put the complete user-facing answer in the final reply when the summary alone is insufficient. It is published only after the executor exits successfully. Use needs_input with a specific question if more user input is required; justify any no_change outcome.", Schema: workReportSchema()}
}

func workReportSchema() object {
	mention := schema(object{
		"staffId":        field("Verified DingTalk staffId of one person to mention in the originating group"),
		"openDingtalkId": field("Use this verified DingTalk member ID when staffId is not available; provide only one ID"),
	})
	fields := object{
		"outcome":      object{"type": "string", "enum": []string{"result", "no_change", "needs_input"}},
		"artifactIds":  object{"type": "array", "items": field("IDs of artifacts registered for this work")},
		"evidenceRefs": object{"type": "array", "items": field("Verifiable evidence")},
		"question":     field("Required for needs_input; otherwise empty"),
		"dingTalkAt":   mention,
	}
	fields["summary"] = field("Summary of actual results; may be empty for an attachment-only result")
	return schema(fields, "outcome", "summary", "artifactIds", "evidenceRefs", "question")
}
func (a *Service) reportWork(r state.Run, raw json.RawMessage) (string, error) {
	err := a.store.Update("work.reported", r.ConversationID, r.ID, func(st *state.State) error {
		return recordWorkReport(st, st.Run(r.ID), raw)
	})
	return reportAcknowledgment, err
}

func recordWorkReport(st *state.State, r *state.Run, raw json.RawMessage) error {
	if r == nil || terminal(r.Status) || r.Status == "cancelling" || r.WorkItemID == "" {
		return errors.New("This work is no longer accepting reports.")
	}
	if r.DingTalkReceipt != "" && !dingtalkchannel.RunAllowed(st, *r) {
		return errors.New("The DingTalk request is no longer authorized.")
	}
	var p struct {
		work.WorkReport
		DingTalkAt *dingtalk.Mention `json:"dingTalkAt"`
	}
	e := json.Unmarshal(raw, &p)
	if e != nil || len(raw) > 32000 || (strings.TrimSpace(p.Summary) == "" && (p.Outcome != "result" || len(p.ArtifactIDs) == 0)) || (p.Outcome != "result" && p.Outcome != "no_change" && p.Outcome != "needs_input") || (p.Outcome == "needs_input" && strings.TrimSpace(p.Question) == "") {
		return errors.New("Invalid report: provide outcome, summary, and a question when input is needed.")
	}
	if p.DingTalkAt != nil && *p.DingTalkAt == (dingtalk.Mention{}) {
		p.DingTalkAt = nil
	}
	if p.DingTalkAt != nil {
		origin := dingtalkchannel.Receipt(st, r.DingTalkReceipt)
		if p.Outcome != "result" || origin == nil || origin.Target.Kind != "group" || !p.DingTalkAt.Valid() {
			return errors.New("Use one verified DingTalk member ID only for a completed group result.")
		}
	}
	for _, id := range p.ArtifactIDs {
		found := false
		for _, f := range st.Files {
			if f.ID == id && f.RunID == r.ID && f.Kind == "artifact" {
				found = true
				break
			}
		}
		if !found {
			return errors.New("A reported artifact does not belong to this Run.")
		}
	}
	r.Report, r.DingTalkAt = &p.WorkReport, p.DingTalkAt
	return nil
}
func settleWork(st *state.State, w *work.WorkItem, status, reason string) {
	settleWorkState(st, w, status, reason, "")
	st.Deliveries = append(st.Deliveries, newWorkDelivery(st, w))
	syncExchangeReplies(st)
}

func settleWorkState(st *state.State, w *work.WorkItem, status, reason, questionResolution string) {
	if w.ConnectorPending != "" {
		connections.Invalidate(st, func(in connectors.ConnectorIntent) bool { return in.WorkItemID == w.ID })
		for i := range st.ConnectionRequests {
			q := &st.ConnectionRequests[i]
			if q.WorkItemID == w.ID && (q.Status == "pending" || q.Status == "selected") {
				q.Status = "expired"
			}
		}
		w.ConnectorPending = ""
	}
	w.Status, w.Error, w.Updated = status, uiCopy(uiLanguage(st.Settings), reason), state.Now()
	w.AbandonPendingInstructions()
	if status == "interrupted" {
		if r := routine(st, w.RoutineID); r != nil {
			r.HoldReason, r.RecheckDependencies = "The last execution requires attention. "+reason, false
			r.StateVersion++
		}
	}
	releaseEventPayload(st, w)
	w.ResultVersion++
	for i := range st.Messages {
		m := &st.Messages[i]
		if m.Question != nil && m.Question.WorkItemID == w.ID && m.Question.Answer == "" {
			m.Question.Answer = "[" + status + "]"
			if questionResolution != "" {
				dingtalkchannel.ResolveQuestion(st, m, questionResolution)
			}
		}
	}
}

var errConnectorAlreadyDispatched = errors.New("This action has already been dispatched. Check its receipt.")

func (a *Service) CancelWork(id string) error {
	return a.cancelRun("", func(st *state.State) (string, error) {
		w := st.WorkItem(id)
		if w == nil {
			return "", errors.New("Work item not found.")
		}
		if terminal(w.Status) {
			return "", nil
		}
		if w.ConnectorPending != "" && connectorActionDispatched(st, w.ConnectorPending) {
			return "", errConnectorAlreadyDispatched
		}
		if w.Status == "waiting_input" {
			settleWork(st, w, "cancelled", "Cancelled while waiting for input.")
			presentQuestions(st, time.Now())
			return "", nil
		}
		if w.Status == "waiting_connection" || (w.Status == "waiting_approval" && w.ConnectorPending != "") {
			if r := st.Run(w.ActiveRunID); r == nil || terminal(r.Status) {
				settleWork(st, w, "cancelled", "Connector work canceled.")
				return "", nil
			}
		}
		if w.ActiveRunID == "" {
			return "", errors.New("Run not found.")
		}
		return w.ActiveRunID, nil
	}, nil)
}

func connectorActionDispatched(st *state.State, id string) bool {
	in := st.Intent(id)
	return in != nil && (in.Status == "dispatching" || in.Status == "unknown" || in.Status == "succeeded")
}

func (a *Service) ContinueWork(id string, p work.Input, retry bool) (out state.Run, err error) {
	return a.continueWork(id, p, retry, nil)
}

func (a *Service) AnswerSyncedWork(id string, p work.Input, guard state.SyncTransaction) (state.Run, error) {
	return a.continueWork(id, p, false, &guard)
}

func (a *Service) continueWork(id string, p work.Input, retry bool, guard *state.SyncTransaction) (out state.Run, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	digest := commandDigest("continue:"+id+fmt.Sprint(retry), p)
	err = a.store.Update("work.changed", "", "", func(st *state.State) (updateErr error) {
		if guard != nil {
			next, err := guard.Before(st)
			if err != nil || !next {
				return err
			}
			defer func() {
				if updateErr == nil {
					updateErr = guard.After(st, state.SyncReceipt{BotID: out.BotID, ConversationID: out.ConversationID, WorkID: id, RunID: out.ID})
				}
			}()
		}
		if err := p.Validate(); err != nil {
			return err
		}
		for _, work := range st.WorkItems {
			for _, input := range work.Inputs {
				if input.RequestID == p.RequestID {
					if input.Digest != digest {
						return errors.New("Request ID conflict.")
					}
					out = *st.Run(input.ReceivedRunID)
					return nil
				}
			}
		}
		for _, r := range st.Runs {
			if r.RequestID == p.RequestID {
				if r.Digest != digest {
					return errors.New("Request ID conflict.")
				}
				out = r
				return nil
			}
		}
		w := st.WorkItem(id)
		if w == nil {
			return errors.New("Work item not found.")
		}
		if w.Source == eventWorkSource && !retry && p.QuestionID == "" {
			return errors.New("Answer the question for this automatic task in its Bot chat on the owning device.")
		}
		if w.RecoveryReviewID != "" {
			return errors.New(work.RecoveryReviewMessage)
		}
		if e := chat.ValidateQuote(st.Messages, w.ConversationID, p.Quote); e != nil {
			return e
		}
		if st.EnvironmentHold != "" {
			return errors.New(st.EnvironmentHold)
		}
		previous := st.Run(w.ActiveRunID)
		if previous == nil {
			return errors.New("Previous execution is missing.")
		}
		if w.Historical {
			return state.ErrMigrationLocked
		}
		if err := checkAttemptOwner(st, previous); err != nil {
			return err
		}
		// Check the target after receipt replay. Once a revision is accepted,
		// this Work can already have a new Run or a different approval.
		if p.IntentID != "" && (retry || p.QuestionID != "" || w.Status != "waiting_approval" || w.ConnectorPending != p.IntentID) {
			return errors.New("Approval expired or already handled")
		}
		if !retry && p.QuestionID == "" {
			if w.ConnectorPending != "" && (w.Status == "waiting_approval" || w.Status == "waiting_connection") {
				if connectorActionDispatched(st, w.ConnectorPending) {
					return errConnectorAlreadyDispatched
				}
				if w.Status == "waiting_approval" {
					in := st.Intent(w.ConnectorPending)
					if in == nil || in.ID != p.IntentID || in.WorkItemID != id || in.OriginRunID != previous.ID ||
						(in.Status != "awaiting_approval" && in.Status != "deferred" && in.Status != "approved") || time.Now().After(instant(in.Expires)) {
						return errors.New("Approval expired or already handled")
					}
				}
				if !terminal(previous.Status) || previous.Phase != "connector_handoff" {
					return errors.New("Wait for the current connector turn to finish before revising it")
				}
				connections.Invalidate(st, func(in connectors.ConnectorIntent) bool { return in.ID == w.ConnectorPending })
				for i := range st.ConnectionRequests {
					q := &st.ConnectionRequests[i]
					if q.ID == w.ConnectorPending && q.Status == "pending" {
						q.Status = "expired"
					}
				}
				w.ConnectorPending = ""
				out = continueWorkState(st, w, *previous, p.RequestID, digest, chat.WithQuote(p.Text, p.Quote))
				return nil
			}
			if len(previous.Inputs) >= maxRunInputs {
				return errors.New("This work has reached its additional instruction limit.")
			}
			if e := queueWorkInstruction(st, w, p, digest); e != nil {
				return e
			}
			m := st.Messages[len(st.Messages)-1]
			previous.Inputs = append(previous.Inputs, state.RunInput{RequestID: p.RequestID, Digest: digest, MessageID: m.ID, State: "pending"})
			out = *previous
			return nil
		}
		if err := w.ValidateContinuation(p, retry, time.Now()); err != nil {
			return err
		}
		if w.RoutineID != "" && w.Source != eventWorkSource {
			if other := activeRoutineWork(st, w.RoutineID); other != nil && other.ID != id {
				return errors.New("Another execution of this routine is still active.")
			}
		}
		if w.ActiveElapsedMS >= work.ActiveBudget.Milliseconds() {
			return errors.New("This work has exhausted its active time budget. Start a new occurrence.")
		}
		if _, e := workspace.Directory(previous.Workdir); e != nil {
			return e
		}
		if !retry {
			target := chat.OpenQuestion(st.Messages, p.QuestionID)
			if target == nil || target.ConversationID != w.ConversationID || target.Question.WorkItemID != id {
				return errors.New("The question is no longer waiting for this answer.")
			}
			target.Question.Answer = p.Text
		}
		out = continueWorkState(st, w, *previous, p.RequestID, digest, chat.WithQuote(p.Text, p.Quote))
		kind := "question_answer"
		if retry {
			kind = "retried"
		}
		st.MarkInput(out.ID, previous.ID, kind, p.Text, guard != nil)
		st.Messages = append(st.Messages, chat.Message{ID: state.ID(), ConversationID: w.ConversationID, RunID: out.ID, Role: "user", Text: p.Text, Source: "work_input", Created: state.Now(), Quote: p.Quote})
		presentQuestions(st, time.Now())
		return nil
	})
	if err == nil {
		a.pumpRunInputs(out.ID)
		a.signal()
	}
	return
}

func presentQuestions(st *state.State, t time.Time) {
	for _, q := range chat.PresentQuestions(st.Messages, t, work.InputWaitWindow) {
		if w := st.WorkItem(q.WorkItemID); w != nil {
			w.InputDeadline = q.Expires
		}
	}
}
func (a *Service) SelectQuestion(workID, questionID string) error {
	return a.selectQuestion(&workID, questionID, nil)
}

func (a *Service) SelectSyncedQuestion(questionID string, guard state.SyncTransaction) error {
	return a.selectQuestion(nil, questionID, &guard)
}

func (a *Service) selectQuestion(expectedWorkID *string, questionID string, guard *state.SyncTransaction) error {
	return a.store.Update("work.changed", "", "", func(st *state.State) error {
		if guard != nil {
			next, err := guard.Before(st)
			if err != nil || !next {
				return err
			}
		}
		target := chat.OpenQuestion(st.Messages, questionID)
		if target == nil || (expectedWorkID != nil && target.Question.WorkItemID != *expectedWorkID) {
			return errors.New("Question unavailable.")
		}
		workID := target.Question.WorkItemID
		if workID != "" {
			w := st.WorkItem(workID)
			if w == nil || w.ConversationID != target.ConversationID || w.Status != "waiting_input" || w.QuestionID != questionID || time.Now().After(instant(w.InputDeadline)) {
				return errors.New("Question unavailable or expired.")
			}
		}
		if chat.FocusQuestion(st.Messages, *target, time.Now(), work.InputWaitWindow) {
			if w := st.WorkItem(target.Question.WorkItemID); w != nil {
				w.InputDeadline = target.Question.Expires
			}
		}
		if guard != nil {
			return guard.After(st, state.SyncReceipt{ConversationID: target.ConversationID, WorkID: workID})
		}
		return nil
	})
}
func (a *Service) SuperviseWork(t time.Time) {
	st := a.store.BusinessView()
	expired := false
	for _, w := range st.WorkItems {
		if status, _ := w.Expired(t); status != "" {
			expired = true
			break
		}
	}
	if !expired {
		return
	}
	_ = a.store.Update("work.changed", "", "", func(st *state.State) error {
		for i := range st.WorkItems {
			w := &st.WorkItems[i]
			status, reason := w.Expired(t)
			if status == "" {
				continue
			}
			if w.Status == "waiting_input" {
				if r := st.Run(w.ActiveRunID); r != nil && r.DingTalkReceipt != "" {
					settleWorkState(st, w, status, reason, chat.QuestionExpired)
				} else {
					settleWork(st, w, status, reason)
				}
			} else if r := st.Run(w.ActiveRunID); r != nil && r.Status == "queued" && r.StartState == "not_started" {
				setRunState(st, r, status, "expired", "", errors.New(reason))
			}
		}
		presentQuestions(st, t)
		return nil
	})
}
func (a *Service) ClearEnvironmentHold(confirmed bool, recoveryID string) error {
	if !confirmed {
		return errors.New("Confirm that previous native operations have stopped and their effects were checked.")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.active) > 0 {
		return errors.New("Wait for active executions to stop.")
	}
	e := a.store.Update("environment.checked", "", "", func(st *state.State) error {
		restoring := st.EnvironmentHold == state.RestoreEnvironmentHold
		if recoveryID != st.Sync.RecoveryID && (recoveryID != "" || restoring) {
			return errors.New("Refresh the environment check to review the current recovery.")
		}
		if restoring {
			now := time.Now()
			for i := range st.Routines {
				r := &st.Routines[i]
				if !r.Enabled || r.Deleted || st.MigrationLocked(r.BotID) {
					continue
				}
				if r.HoldReason == state.RestoreEnvironmentHold {
					r.HoldReason = ""
				}
				after := now
				if consumed := instant(r.ConsumedThrough); consumed.After(after) {
					after = consumed
				}
				a.holidays.SetNext(r, after)
				r.StateVersion++
				r.Updated = stamp(now)
			}
		}
		st.EnvironmentHold = ""
		return nil
	})
	if e == nil {
		a.signal()
	}
	return e
}

func stopWorkState(st *state.State, id string, active bool) {
	w := st.WorkItem(id)
	if w == nil || terminal(w.Status) {
		return
	}
	if w.Status == "waiting_input" {
		settleWork(st, w, "cancelled", "Cancelled while waiting for input.")
		presentQuestions(st, time.Now())
		return
	}
	r := st.Run(w.ActiveRunID)
	if r == nil || terminal(r.Status) {
		return
	}
	state := "cancelled"
	if active {
		state = "cancelling"
	}
	setRunState(st, r, state, r.Phase, "", nil)
	for i := range st.Approvals {
		p := &st.Approvals[i]
		if p.RunID == r.ID && (p.Status == "pending" || p.Status == "deferred") {
			p.Status = "expired"
		}
	}
}
