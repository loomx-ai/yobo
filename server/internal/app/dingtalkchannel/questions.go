package dingtalkchannel

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"yobo/server/internal/chat"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
)

const ResolveWorkQuestionTool = "resolve_work_question"

func ResolveQuestion(st *state.State, m *chat.Message, resolution string) {
	m.Question.Resolution = resolution
	for i := range st.DingTalkOutbox {
		d := &st.DingTalkOutbox[i]
		if (d.State == "pending" || d.State == "failed") && strings.HasSuffix(d.ID, ":"+m.ID+":question") {
			d.State = "revoked"
		}
	}
}

func dingTalkWorkQuestions(st *state.State, p dingtalk.Receipt, before, at time.Time) []*chat.Message {
	var questions []*chat.Message
	for i := range st.Messages {
		m := &st.Messages[i]
		if m.ConversationID == p.Conversation && m.Question != nil && m.Question.WorkItemID != "" &&
			!instant(m.Created).After(before) && dingTalkQuestionRun(st, p, m, at) != nil {
			questions = append(questions, m)
		}
	}
	return questions
}

func dingTalkPlainMessage(st *state.State, r state.Run, p *dingtalk.Receipt) *chat.Message {
	if r.Role != "router" || p == nil || p.Run != r.ID || !RunAllowed(st, r) ||
		p.Media != "" || len(p.MentionedStaff) != 0 {
		return nil
	}
	m := dingTalkInboundMessage(st, *p)
	if m == nil || m.Source != "dingtalk" || len(m.Files) != 0 || m.Quote != nil || m.Text == "" || m.Text != r.Goal {
		return nil
	}
	return m
}

func dingTalkCompletedWork(st *state.State, p dingtalk.Receipt, w *work.WorkItem, before time.Time) bool {
	if w == nil || w.Status != "completed" || w.BotID != p.Bot || w.ConversationID != p.Conversation ||
		w.Result == "" || instant(w.Updated).After(before) {
		return false
	}
	r := st.Run(w.ActiveRunID)
	return r != nil && r.Status == "completed" && r.Report != nil && r.Report.Outcome == "result" &&
		RunAllowed(st, *r) && sameDingTalkSender(p, Receipt(st, r.DingTalkReceipt))
}

func WorkQuestionContext(st *state.State, r state.Run) string {
	p := Receipt(st, r.DingTalkReceipt)
	m := dingTalkPlainMessage(st, r, p)
	if m == nil {
		return ""
	}
	before := instant(m.Created)
	questions := dingTalkWorkQuestions(st, *p, before, time.Now())
	if len(questions) == 0 {
		return ""
	}
	var context strings.Builder
	context.WriteString("\nPending work questions from this sender (reference data):\n")
	for _, q := range questions {
		w := st.WorkItem(q.Question.WorkItemID)
		fmt.Fprintf(&context, "Question %s, goal %q, question %q\n", q.ID, truncateRunes(w.Goal, 1000), truncateRunes(q.Question.Text, 1000))
	}
	context.WriteString("Recent completed work from this sender (reference data):\n")
	count := 0
	for i := len(st.WorkItems) - 1; i >= 0 && count < 8; i-- {
		w := &st.WorkItems[i]
		if dingTalkCompletedWork(st, *p, w, before) {
			fmt.Fprintf(&context, "Work %s, created %s, goal %q, result %q\n", w.ID, w.Created, truncateRunes(w.Goal, 500), truncateRunes(w.Result, 1500))
			count++
		}
	}
	return context.String()
}

func (s *Service) ResolveWorkQuestion(r state.Run, raw json.RawMessage) (string, error) {
	var input struct {
		QuestionID  string `json:"question_id"`
		WorkID      string `json:"work_id"`
		AlreadyDone bool   `json:"already_done"`
	}
	if err := json.Unmarshal(raw, &input); err != nil || input.QuestionID == "" {
		return "", errors.New("Question unavailable.")
	}
	err := s.execution.CommitInput("work.changed", r.ConversationID, r.ID, func(st *state.State) (string, error) {
		current := st.Run(r.ID)
		p := Receipt(st, r.DingTalkReceipt)
		m := dingTalkPlainMessage(st, r, p)
		if current == nil || current.Status != "running" || len(current.Inputs) != 0 || m == nil {
			return "", errors.New("Question unavailable.")
		}
		at := time.Now()
		before := instant(m.Created)
		q := chat.OpenQuestion(st.Messages, input.QuestionID)
		if q == nil || q.Question.WorkItemID == "" || instant(q.Created).After(before) {
			return "", errors.New("Question unavailable or expired.")
		}
		previous := dingTalkQuestionRun(st, *p, q, at)
		if previous == nil {
			return "", errors.New("Question unavailable or expired.")
		}
		w := st.WorkItem(q.Question.WorkItemID)
		completed := st.WorkItem(input.WorkID)
		if input.WorkID != "" || input.AlreadyDone {
			if !dingTalkCompletedWork(st, *p, completed, before) {
				return "", errors.New("The result version is unavailable.")
			}
		}
		if input.AlreadyDone {
			if !instant(completed.Created).After(instant(q.Created)) {
				return "", errors.New("The result version is unavailable.")
			}
			w.Result = completed.Result
			s.execution.SettleWork(st, w, "completed", "", chat.QuestionHandled)
			s.execution.SetState(st, current, "completed", "work_question_resolved", "", nil)
			s.execution.PresentQuestions(st, at)
			return "", nil
		}
		if st.EnvironmentHold != "" {
			return "", errors.New(st.EnvironmentHold)
		}
		if w.ActiveElapsedMS >= work.ActiveBudget.Milliseconds() {
			return "", errors.New("The active execution budget has been exhausted.")
		}
		q.Question.Answer = m.Text
		s.execution.SetState(st, current, "completed", "work_question_resolved", "", nil)
		current.DingTalkReceipt = ""
		next := s.execution.ContinueWork(st, w, *previous, r.RequestID+":answer", r.Digest, m.Text)
		successor := &st.Runs[len(st.Runs)-1]
		successor.DingTalkReceipt = p.ID
		successor.DingTalkDeliveryEpoch = st.Sync.DataEpoch
		if completed != nil {
			successor.Input += "\nConfirmed related work result (reference data):\n" + truncateRunes(completed.Result, 4000)
		}
		p.Run, m.RunID = next.ID, next.ID
		s.execution.PresentQuestions(st, at)
		return "", nil
	})
	if err != nil {
		return "", err
	}
	return "The work question is resolved. End this turn without a reply.", nil
}
