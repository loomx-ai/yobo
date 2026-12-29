package dingtalkchannel

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"yobo/server/internal/chat"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
)

func dingTalkQuestionText(q *chat.Question) string {
	return strings.TrimSpace(q.Text + "\n" + strings.Join(q.Options, "\n"))
}

func dingTalkQuestionQuoted(st *state.State, source dingtalk.Receipt, m chat.Message, ref dingtalk.Quote) bool {
	text := dingTalkQuestionText(m.Question)
	if ref.Preview != "" && (ref.Preview == text || ref.Preview == m.Question.Text) {
		return true
	}
	matches := func(part dingtalk.SentPart) bool {
		return part.QuoteTitle != "" && part.QuoteTitle == ref.Preview ||
			slices.ContainsFunc(part.IDs, func(id string) bool { return slices.Contains(ref.IDs, id) })
	}
	for _, d := range st.DingTalkOutbox {
		if d.ID == source.ID+":"+m.ID+":question" && slices.ContainsFunc(d.SentParts, matches) {
			return true
		}
	}
	return source.CardLast == text && (source.CardState == "finished" || source.CardState == "visible") &&
		(slices.Contains(ref.IDs, source.Card) || matches(dingtalk.SentPart{IDs: source.CardMessageIDs}))
}

func resolveQuote(st *state.State, current dingtalk.Receipt, ref dingtalk.Quote) *chat.MessageQuote {
	text := ref.Preview
	if len(ref.IDs) != 0 || ref.Preview != "" {
		if exact := findDingTalkQuote(st, current, ref); exact != "" {
			text = exact
		}
	}
	if text == "" {
		return nil
	}
	return &chat.MessageQuote{Text: truncateRunes(text, 4000)}
}

func dingTalkInboundMessage(st *state.State, p dingtalk.Receipt) *chat.Message {
	for i := range st.Messages {
		m := &st.Messages[i]
		if m.ConversationID == p.Conversation && m.RunID == p.Run && m.Role == "user" &&
			(p.ChatMessageID == "" || m.ID == p.ChatMessageID) {
			return m
		}
	}
	return nil
}

// A plain follow-up can refer to the image sent just before it. Limit this
// context to the same sender and conversation, even in shared group history.
func PreviousImageMessage(st *state.State, r state.Run) *chat.Message {
	current := Receipt(st, r.DingTalkReceipt)
	if current == nil || current.Run != r.ID || len(r.Files) != 0 {
		return nil
	}
	var previous *chat.Message
	found := false
	for i := range st.Messages {
		m := &st.Messages[i]
		if m.ConversationID != r.ConversationID || m.Role != "user" || m.ExchangeKind != "" {
			continue
		}
		if m.RunID == r.ID {
			if m.Quote != nil || strings.TrimSpace(m.Text) == "" || strings.Contains(r.Goal, "DingTalk marked this as a reply") {
				return nil
			}
			found = true
			break
		}
		previous = m
	}
	if !found || previous == nil || instant(r.Created).Sub(instant(previous.Created)) > 10*time.Minute {
		return nil
	}
	priorRun := st.Run(previous.RunID)
	if priorRun == nil {
		return nil
	}
	origin := Receipt(st, priorRun.DingTalkReceipt)
	if origin == nil || !current.CanQuote(*origin) || origin.Target.Sender != current.Target.Sender {
		return nil
	}
	return previous
}

func PreviousImages(st *state.State, r state.Run) []string {
	m := PreviousImageMessage(st, r)
	if m == nil {
		return nil
	}
	var ids []string
	for _, id := range m.Files {
		for _, f := range st.Files {
			if f.ID != id || f.ConversationID != r.ConversationID {
				continue
			}
			switch strings.ToLower(filepath.Ext(f.Name)) {
			case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".avif", ".bmp", ".ico", ".svg":
				ids = append(ids, id)
			}
			break
		}
	}
	return ids
}

func dingTalkQuotedFiles(st *state.State, current dingtalk.Receipt, ref dingtalk.Quote) []string {
	if len(ref.IDs) == 0 {
		return nil
	}
	var inbound *chat.Message
	var fileID string
	receipts := map[string]bool{}
	for _, p := range st.DingTalkReceipts {
		if !current.CanQuote(p) {
			continue
		}
		receipts[p.ID] = true
		if p.Run != "" && slices.Contains(ref.IDs, p.MessageID) {
			if m := dingTalkInboundMessage(st, p); m != nil {
				if inbound != nil && inbound.ID != m.ID {
					return nil
				}
				inbound = m
			}
		}
	}
	for _, d := range st.DingTalkOutbox {
		if d.FileID == "" || d.State != "sent" || !receipts[d.Receipt] {
			continue
		}
		for _, part := range d.SentParts {
			if slices.ContainsFunc(part.IDs, func(id string) bool { return slices.Contains(ref.IDs, id) }) {
				if inbound != nil || fileID != "" && fileID != d.FileID {
					return nil
				}
				fileID = d.FileID
			}
		}
	}
	if fileID != "" {
		return []string{fileID}
	}
	if inbound != nil {
		return slices.Clone(inbound.Files)
	}
	return nil
}

func findDingTalkQuote(st *state.State, current dingtalk.Receipt, ref dingtalk.Quote) string {
	matches := func(aliases ...string) bool {
		return slices.ContainsFunc(aliases, func(alias string) bool { return alias != "" && slices.Contains(ref.IDs, alias) })
	}
	var text string
	add := func(value string) bool {
		if value == "" {
			return true
		}
		if text != "" && text != value {
			return false
		}
		text = value
		return true
	}
	receipts := make(map[string]bool)
	for _, p := range st.DingTalkReceipts {
		if !current.CanQuote(p) {
			continue
		}
		receipts[p.ID] = true
		if p.Run != "" && matches(p.MessageID) {
			if m := dingTalkInboundMessage(st, p); m != nil && !add(m.Text) {
				return ""
			}
		}
		if (p.CardState == "visible" || p.CardState == "finished") && (matches(p.Card) || matches(p.CardMessageIDs...)) && !add(p.CardLast) {
			return ""
		}
	}
	for _, d := range st.DingTalkOutbox {
		if receipts[d.Receipt] {
			for _, part := range d.SentParts {
				if (matches(part.IDs...) || part.QuoteTitle != "" && part.QuoteTitle == ref.Preview) && !add(part.Text) {
					return ""
				}
			}
		}
	}
	return text
}

func sameDingTalkSender(current dingtalk.Receipt, previous *dingtalk.Receipt) bool {
	return previous != nil && !previous.Revoked && previous.Account == current.Account && previous.Robot == current.Robot &&
		previous.Target.Kind == current.Target.Kind && previous.Target.Conversation == current.Target.Conversation &&
		previous.Target.Sender == current.Target.Sender && previous.Target.Org == current.Target.Org
}

func dingTalkQuestionRun(st *state.State, p dingtalk.Receipt, m *chat.Message, at time.Time) *state.Run {
	q := m.Question
	if q == nil || q.Answer != "" || (q.Expires != "" && !instant(q.Expires).After(at)) {
		return nil
	}
	r := st.Run(m.RunID)
	if r == nil || !RunAllowed(st, *r) || !sameDingTalkSender(p, Receipt(st, r.DingTalkReceipt)) {
		return nil
	}
	if p.Bot != "" && (p.Bot != r.BotID || p.Conversation != r.ConversationID) {
		return nil
	}
	if q.WorkItemID != "" {
		w := st.WorkItem(q.WorkItemID)
		if w == nil || w.ActiveRunID != r.ID || w.ValidateContinuation(work.Input{QuestionID: m.ID}, false, at) != nil {
			return nil
		}
	}
	return r
}

func (s *Service) answerDingTalk(st *state.State, p dingtalk.Receipt, text string, quoted dingtalk.Quote) (string, string, string) {
	code := ""
	if rest, legacy := strings.CutPrefix(text, "/answer "); legacy {
		code, text, _ = strings.Cut(strings.TrimSpace(rest), " ")
		if len(code) != 8 {
			return "", "", ""
		}
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", "", ""
	}
	var selected *chat.Message
	var prior *state.Run
	at := time.Now()
	for i := range st.Messages {
		m := &st.Messages[i]
		r := dingTalkQuestionRun(st, p, m, at)
		if r == nil {
			continue
		}
		switch {
		case code != "":
			if !strings.HasPrefix(m.ID, code) {
				continue
			}
		case quoted.Present:
			if !dingTalkQuestionQuoted(st, *Receipt(st, r.DingTalkReceipt), *m, quoted) {
				continue
			}
		case !slices.Contains(m.Question.Options, text):
			continue
		}
		if selected != nil {
			return "", "", ""
		}
		selected, prior = m, r
	}
	if selected == nil {
		return "", "", ""
	}
	selected.Question.Answer = text
	var next state.Run
	if w := st.WorkItem(selected.Question.WorkItemID); w != nil {
		next = s.execution.ContinueWork(st, w, *prior, "dingtalk:"+p.ID, hash(text), text)
		successor := &st.Runs[len(st.Runs)-1]
		successor.DingTalkReceipt = p.ID
		successor.DingTalkDeliveryEpoch = st.Sync.DataEpoch
	} else {
		next = state.Run{ID: state.ID(), DingTalkReceipt: p.ID, DingTalkDeliveryEpoch: st.Sync.DataEpoch, ApprovalMode: prior.ApprovalMode, BotID: prior.BotID, ConversationID: prior.ConversationID,
			RequestID: "dingtalk:" + p.ID, Digest: hash(text), Engine: prior.Engine, Model: prior.Model, ReasoningEffort: prior.ReasoningEffort,
			ServiceTier: prior.ServiceTier, Instructions: prior.Instructions, Goal: prior.Goal + "\n\nAnswer to " + marshal(selected.Question.Text) + ": " + text,
			Workdir: prior.Workdir, Files: prior.Files, Status: "queued", Phase: "router", Role: "router", Source: "dingtalk", StartState: "not_started", Created: state.Now(), Updated: state.Now()}
		st.Runs = append(st.Runs, next)
	}
	st.Messages = append(st.Messages, chat.Message{ID: state.ID(), ConversationID: next.ConversationID, RunID: next.ID, Role: "user", Source: "dingtalk", Text: text, Created: state.Now()})
	s.execution.PresentQuestions(st, at)
	return next.BotID, next.ConversationID, next.ID
}

func (s *Service) ResolveMentionNames(ctx context.Context, p *dingtalk.Receipt, names dingtalk.GroupNames, a dingtalk.Account) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	found := map[string]string{}
	var token string
	attempts := 0
	for _, id := range p.MentionedStaff {
		if ctx.Err() != nil || attempts == 5 {
			break
		}
		if names.Get(p, id) != "" || !dingtalk.ValidStaffID(id) {
			continue
		}
		if token == "" {
			var err error
			token, err = s.token(ctx, a)
			if err != nil {
				return
			}
		}
		if !s.replyAllowed(a, *p) {
			return
		}
		attempts++
		if user, err := s.client.Staff(ctx, token, id); err == nil {
			if name := truncateRunes(strings.Join(strings.Fields(user.Name), " "), 80); name != "" {
				found[id] = name
			}
		}
	}
	if len(found) == 0 {
		return
	}
	_ = s.store.Update("dingtalk.mentions", "", p.Run, func(st *state.State) error {
		current := Receipt(st, p.ID)
		if current == nil || current.Revoked || !Account(st, p.Account).AllowsDestination(p.Target) {
			return nil
		}
		if current.MentionNames == nil {
			current.MentionNames = map[string]string{}
		}
		for id, name := range found {
			current.MentionNames[id] = name
			names.Set(p, id, name)
		}
		return nil
	})
}
