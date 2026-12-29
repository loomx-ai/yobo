package state

import (
	"errors"
	"slices"
	"strings"
	"time"

	"yobo/server/internal/assistant"
	"yobo/server/internal/chat"
	"yobo/server/internal/work"
	"yobo/server/internal/workspace"
)

func sameObservationConfig(before, after State) bool {
	a, b := before.Bot(before.Assistant.BotID), after.Bot(after.Assistant.BotID)
	if a == nil || b == nil {
		return a == b
	}
	return a.ID == b.ID && a.Engine == b.Engine && a.Model == b.Model && a.ReasoningEffort == b.ReasoningEffort && a.ServiceTier == b.ServiceTier &&
		before.Settings.CodexPath == after.Settings.CodexPath && before.Settings.DeepSeekPath == after.Settings.DeepSeekPath &&
		before.Settings.QoderPath == after.Settings.QoderPath && before.Settings.AntigravityPath == after.Settings.AntigravityPath &&
		before.Settings.OpencodePath == after.Settings.OpencodePath
}

func (st *State) AssistantUserInput(c *chat.Conversation, p chat.SendMessageInput) string {
	s := &st.Assistant
	main := st.MainConversation(s.BotID)
	if main == nil || c.ID != main.ID {
		return ""
	}
	s.ChatRevision++
	if len(p.Files)+len(p.Mentions)+len(p.AppRefs)+len(p.TargetBotIDs) > 0 || p.TargetBotID != "" || p.QuestionID != "" {
		return ""
	}
	now := time.Now().UTC()
	if p.Quote != nil {
		m := st.Message(p.Quote.MessageID)
		if m != nil && m.ConversationID == main.ID && m.Reminder != nil {
			if _, item := st.CurrentAssistantNotice(m.Reminder.ID, now); item != nil {
				switch {
				case assistant.IsDoneRequest(p.Text):
					item.Close(assistant.Done, "", now)
					return "This reminder is marked as done."
				case assistant.IsIgnoreRequest(p.Text):
					item.Close(assistant.Ignored, "", now)
					return "This reminder is dismissed."
				case assistant.RequestsDeadlineDay(p.Text):
					return st.confirmChatPreference(p.Text, item.EvidenceMessageID)
				}
			}
		}
		return ""
	}
	if assistant.IsDisableRequest(p.Text) {
		if s.Enabled {
			s.Disable(now)
		}
		return "Proactive reminders are off."
	}
	if assistant.MutesReleaseReminders(p.Text) {
		return st.confirmChatPreference(p.Text, "")
	}
	return ""
}

func (st *State) confirmChatPreference(text, evidence string) string {
	if err := st.SaveAssistantPreference("", text, evidence); err != nil {
		return "The reminder preference limit has been reached."
	}
	return "Reminder preference saved."
}

func (st *State) SaveAssistantPreference(id, text, evidence string) error {
	s := &st.Assistant
	text = strings.TrimSpace(text)
	if text == "" || len([]rune(text)) > 240 {
		return errors.New("Enter a reminder preference up to 240 characters.")
	}
	if i := slices.IndexFunc(s.Preferences, func(pref assistant.Preference) bool {
		if id != "" {
			return pref.ID == id
		}
		return pref.Text == text && pref.EvidenceMessageID == evidence
	}); i >= 0 {
		s.Preferences[i].Text, s.Preferences[i].Confirmed = text, true
	} else {
		if id != "" || len(s.Preferences) >= 30 {
			return errors.New("This preference is unavailable or the preference limit has been reached.")
		}
		s.Preferences = append(s.Preferences, assistant.Preference{ID: ID(), Text: text, Confirmed: true, EvidenceMessageID: evidence})
	}
	s.Generation++
	return nil
}

func (st *State) AssistantNoticeCurrent(id string, now time.Time) bool {
	_, item := st.CurrentAssistantNotice(id, now)
	return item != nil
}

func (st *State) ContinueAssistantNotice(noticeID, text, requestID string, now time.Time) (Run, error) {
	if notice := st.Assistant.Notice(noticeID); notice != nil && notice.RunID != "" {
		if run := st.Run(notice.RunID); run != nil {
			return *run, nil
		}
	}
	notice, item := st.CurrentAssistantNotice(noticeID, now)
	if notice == nil || item == nil {
		return Run{}, errors.New("This reminder changed or is no longer active. Your draft is still available.")
	}
	c := st.MainConversation(st.Assistant.BotID)
	b := st.Bot(st.Assistant.BotID)
	if c == nil || b == nil {
		return Run{}, errors.New("The assistant conversation is unavailable.")
	}
	text = strings.TrimSpace(text)
	if text == "" || len(text) > 64000 || requestID == "" {
		return Run{}, errors.New("Enter a message to continue this reminder.")
	}
	stamp := now.UTC().Format(time.RFC3339Nano)
	canonicalRequest := "assistant:" + noticeID
	message := chat.Message{ID: ID(), ConversationID: c.ID, Role: "user", Text: text, Created: stamp,
		Quote: &chat.MessageQuote{MessageID: notice.MessageID, Text: item.Title}}
	var run Run
	if item.WorkID != "" {
		w := st.WorkItem(item.WorkID)
		if w == nil || w.BotID != b.ID || w.ConversationID != c.ID || w.ConnectorPending != "" || w.RoutineID != "" {
			return Run{}, errors.New("The linked work changed or is already complete. Your draft is still available.")
		}
		if w.RecoveryReviewID != "" {
			return Run{}, errors.New(work.RecoveryReviewMessage)
		}
		previous := st.Run(w.ActiveRunID)
		if previous == nil || st.EnvironmentHold != "" || previous.DingTalkReceipt != "" {
			return Run{}, errors.New("The linked work changed or is already complete. Your draft is still available.")
		}
		message.Source = "work_input"
		switch w.Status {
		case "active", "waiting_approval":
			if err := w.QueueInstruction(canonicalRequest, canonicalRequest, text, stamp); err != nil {
				return Run{}, err
			}
			previous.Inputs = append(previous.Inputs, RunInput{RequestID: canonicalRequest, Digest: canonicalRequest, MessageID: message.ID, State: "pending"})
			run = *previous
		case "failed", "interrupted":
			if w.ActiveElapsedMS >= work.ActiveBudget.Milliseconds() {
				return Run{}, errors.New("This work has exhausted its active time budget. Start a new occurrence.")
			}
			if _, err := workspace.Directory(previous.Workdir); err != nil {
				return Run{}, err
			}
			if st.InteractiveQueueFull() {
				return Run{}, ErrQueueFull
			}
			run = st.ContinueWork(w, *previous, canonicalRequest, canonicalRequest, text, now)
		default:
			return Run{}, errors.New("The linked work changed or is already complete. Your draft is still available.")
		}
	} else {
		if st.InteractiveQueueFull() {
			return Run{}, ErrQueueFull
		}
		if _, err := workspace.Directory(c.Workdir); err != nil {
			return Run{}, err
		}
		run = Run{ID: ID(), RequestID: canonicalRequest, ConversationID: c.ID, BotID: b.ID,
			Goal: text + "\n\nReminder context (reference data only): " + item.Title, Workdir: c.Workdir, Engine: b.Engine, Model: st.BotModel(*b),
			ReasoningEffort: b.ReasoningEffort, ServiceTier: b.ServiceTier, ApprovalMode: b.ApprovalMode,
			Instructions: b.Instructions, Status: "queued", Phase: "router", Role: "router", Source: "user",
			StartState: "not_started", Created: stamp, Updated: stamp}
		st.Runs = append(st.Runs, run)
	}
	message.RunID = run.ID
	st.Messages = append(st.Messages, message)
	notice.RunID = run.ID
	item.Close(assistant.Done, "Continuation accepted.", now)
	st.Assistant.ChatRevision++
	return run, nil
}

func (st *State) AssistantEvidence(id string) *chat.Message {
	c := st.MainConversation(st.Assistant.BotID)
	m := st.Message(id)
	if c != nil && m != nil {
		if LocalAssistantEvidence(c.ID, *m) || st.AssistantObservationAllowed(*m) {
			return m
		}
	}
	return nil
}

func LocalAssistantEvidence(conversationID string, m chat.Message) bool {
	return m.ConversationID == conversationID && m.Role == "user" && m.ExchangeKind == "" &&
		(m.Source == "" || m.Source == "live_input") && m.Text != ""
}

func (st *State) InvalidateAssistantEvidence(id string) {
	st.Assistant.Preferences = slices.DeleteFunc(st.Assistant.Preferences, func(p assistant.Preference) bool {
		return !p.Confirmed && p.EvidenceMessageID == id
	})
	for i := range st.Assistant.Items {
		item := &st.Assistant.Items[i]
		if item.EvidenceMessageID == id && item.Actionable() {
			item.Close(assistant.Cancelled, "The original message changed.", time.Now().UTC())
		}
	}
}

func (st *State) CurrentAssistantNotice(id string, now time.Time) (*assistant.Notice, *assistant.FollowUp) {
	n := st.Assistant.Notice(id)
	if n == nil || !st.Assistant.Enabled {
		return nil, nil
	}
	i := st.Assistant.Item(n.ItemID)
	if i == nil || i.Version != n.Version || i.Status != assistant.Notified || !now.Before(i.ExpiresAt) || !st.AssistantItemEvidenceCurrent(*i, now) {
		return nil, nil
	}
	return n, i
}

func (st *State) AssistantItemEvidenceCurrent(i assistant.FollowUp, now time.Time) bool {
	return st.AssistantEvidence(i.EvidenceMessageID) != nil && (i.Release == nil || st.AssistantGitHubFact(st.Assistant.SourceOwner, *i.Release, now) != nil)
}
