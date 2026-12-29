package execution

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"yobo/server/internal/app/connections"
	"yobo/server/internal/chat"
	"yobo/server/internal/state"
	"yobo/server/internal/workspace"
)

func (a *Service) SendMessage(id string, p chat.SendMessageInput) (state.Run, error) {
	return a.sendMessage(id, p, nil, "", "", "")
}

func (a *Service) SendSyncedMessage(id string, p chat.SendMessageInput, tx state.SyncTransaction, handoff, expectedRun, deviceID string) (state.Run, error) {
	return a.sendMessage(id, p, &tx, handoff, expectedRun, deviceID)
}

func (a *Service) sendMessage(id string, p chat.SendMessageInput, tx *state.SyncTransaction, handoff, expectedRun, deviceID string) (state.Run, error) {
	p.Text = strings.TrimSpace(p.Text)
	if p.RequestID == "" || len(p.RequestID) > 100 || (p.Text == "" && (p.QuestionID != "" || len(p.Files) == 0)) || len(p.Text) > 64000 || len(p.Files) > 10 {
		return state.Run{}, errors.New("The message is empty, too long, or has too many attachments.")
	}
	raw, _ := json.Marshal(p)
	digest := hash(id + string(raw))
	var result state.Run
	startedRun := false
	a.mu.Lock()
	defer a.mu.Unlock()
	e := a.commitChatMessage(id, func(st *state.State) (err error) {
		if tx != nil {
			proceed, err := tx.Before(st)
			if err != nil || !proceed {
				return err
			}
			defer func() {
				if err != nil {
					return
				}
				receipt := state.SyncReceipt{BotID: result.BotID, ConversationID: id, RunID: result.ID, WorkID: result.WorkItemID, StartedRun: startedRun}
				for _, input := range result.Inputs {
					if input.RequestID == p.RequestID {
						receipt.InputID, receipt.MessageID = input.MessageID, input.MessageID
						break
					}
				}
				if receipt.MessageID == "" {
					for i := len(st.Messages) - 1; i >= 0; i-- {
						if m := st.Messages[i]; m.RunID == result.ID && m.Role == "user" {
							receipt.MessageID = m.ID
							break
						}
					}
				}
				if handoff != "" {
					record := st.Sync.Handoffs[handoff]
					record.Started, record.StartedBy = &receipt, deviceID
					record.RecoveryReviewID = ""
					st.Sync.Handoffs[handoff] = record
				}
				err = tx.After(st, receipt)
			}()
		}
		if prior, err := st.ReplayRunRequest(p.RequestID, digest); err != nil {
			return err
		} else if prior != nil {
			result = *prior
			return nil
		}
		c := st.Conversation(id)
		if c == nil {
			return errors.New("Conversation not found.")
		}
		if st.MigrationLocked(c.BotID) {
			return state.ErrMigrationLocked
		}
		if strings.HasPrefix(c.Source, "dingtalk:") {
			return errors.New("Send new messages in the originating DingTalk conversation.")
		}
		b := st.Bot(c.BotID)
		if b == nil {
			return errors.New("Bot not found.")
		}
		if b.ModelNeedsSelection {
			return state.ErrMigrationModel
		}
		var transfer state.SyncHandoff
		if handoff != "" {
			transfer = st.Sync.Handoffs[handoff]
			if transfer.ID == "" || transfer.BotID != b.ID {
				return state.ErrSyncForbidden
			}
			if transfer.Started != nil {
				return &state.HandoffAlreadyStarted{Receipt: *transfer.Started}
			}
			p.Files = transfer.Files
			if tx != nil && tx.HandoffWorkdir != nil {
				p.Workdir, err = tx.HandoffWorkdir(st)
				if err != nil {
					return err
				}
			}
		}
		if p.ReminderID != "" {
			main := st.MainConversation(st.Assistant.BotID)
			if main == nil || c.ID != main.ID || p.QuestionID != "" || p.EditMessageID != "" || len(p.Files)+len(p.Mentions)+len(p.AppRefs)+len(p.TargetBotIDs) > 0 || p.TargetBotID != "" {
				return errors.New("Continue this reminder in the personal assistant conversation.")
			}
			var err error
			result, err = st.ContinueAssistantNotice(p.ReminderID, p.Text, p.RequestID, time.Now().UTC())
			return err
		}
		rewind := ""
		if p.EditMessageID != "" {
			if p.QuestionID != "" {
				return errors.New("An edited message cannot answer a question.")
			}
			var e error
			if rewind, e = a.rewindMessage(st, c.ID, p.EditMessageID, b.Engine); e != nil {
				return e
			}
		}
		path := p.Workdir
		if path == "" {
			path = c.Workdir
		}
		if path == "" && tx != nil && !c.NeedsWorkdir {
			path = st.Settings.Workdir
		}
		path, e := workspace.Directory(path)
		if e != nil {
			return e
		}
		for _, fid := range p.Files {
			found := false
			for _, f := range st.Files {
				if f.ID == fid && f.ConversationID == c.ID {
					found = true
				}
			}
			if !found {
				return errors.New("The attachment does not belong to this conversation.")
			}
		}
		if e := chat.ValidateQuote(st.Messages, c.ID, p.Quote); e != nil {
			return e
		}
		text := chat.WithQuote(p.Text, p.Quote)
		selected := p.TargetBotIDs
		// Synced messages have a plain-text composer and no delegation grant.
		// Do not apply the legacy local name lookup to answers, edits or sends.
		// Resolve this after hashing so existing request receipts stay valid.
		if tx != nil {
			if len(selected) != 0 || p.TargetBotID != "" || len(p.Mentions) != 0 {
				return state.ErrSyncForbidden
			}
			selected = []string{}
		}
		if p.TargetBotID != "" {
			selected = append(append([]string{}, selected...), p.TargetBotID)
		}
		targets, e := chat.ResolveMentions(p.Text, selected, b.ID, st.Bots)
		if e != nil {
			return e
		}
		if e := chat.ValidateMentionSpans(p.Text, p.Mentions, targets, st.Bots); e != nil {
			return e
		}
		if e := connections.ValidateAppRefs(st, p.AppRefs); e != nil {
			return e
		}
		for _, ref := range p.AppRefs {
			if ref.SkillID != "" && (len(targets) > 0 || p.QuestionID != "") {
				return errors.New("Send the skill directly to the current Bot.")
			}
		}
		if e := a.skills.Validate(&st.LocalState, b.ID, p.AppRefs); e != nil {
			return e
		}
		assistantReply := ""
		if handoff == "" && expectedRun == "" {
			assistantReply = st.AssistantUserInput(c, p)
		}
		if assistantReply == "" {
			if expectedRun != "" {
				current := st.Run(expectedRun)
				if current == nil || !a.canAppendRunInput(current, b.ID, c.ID, path) {
					return state.ErrSyncContext
				}
				if err := appendRunInput(st, current, p, digest, "live_input"); err != nil {
					return err
				}
				current.SyncedInput = current.SyncedInput || tx != nil
				st.MarkInput(current.ID, "", "followup", p.Text, tx != nil)
				result = *current
				return nil
			}
			if current, err := a.appendChatInput(st, b.ID, c.ID, path, p, digest, len(targets) > 0 || handoff != ""); err != nil {
				return err
			} else if current != nil {
				current.SyncedInput = current.SyncedInput || tx != nil
				st.MarkInput(current.ID, "", "followup", p.Text, tx != nil)
				result = *current
				return nil
			}
			if st.InteractiveQueueFull() {
				return state.ErrQueueFull
			}
		}
		messageText := p.Text
		for _, id := range targets {
			target := st.Bot(id)
			text += "\nSelected target Bot: " + target.Name + " (ID: " + target.ID + ")"
		}
		// Preserve the display of legacy chip-based clients without duplicating inline mentions.
		if p.TargetBotID != "" && p.TargetBotIDs == nil && !strings.Contains(messageText, "@"+st.Bot(p.TargetBotID).Name) {
			messageText = "@" + st.Bot(p.TargetBotID).Name + "\n" + messageText
		}
		result = state.Run{ApprovalMode: botApprovalMode(*b), TargetBotID: p.TargetBotID, ID: state.ID(), ConversationID: c.ID, BotID: b.ID, RequestID: p.RequestID, Digest: digest, Goal: text, Workdir: path, Engine: b.Engine, Model: st.BotModel(*b), ReasoningEffort: b.ReasoningEffort, ServiceTier: b.ServiceTier, Instructions: b.Instructions, Status: "queued", Phase: "router", Files: slices.Clone(p.Files), NativeIDs: []string{}, Created: state.Now(), Updated: state.Now()}
		result.TargetBotIDs = targets
		for i := range p.AppRefs {
			ref := &p.AppRefs[i]
			ref.Label = ""
			if skill := a.skills.Find(*ref); skill != nil {
				ref.Label = skill.Title
			} else if conn := st.Connection(ref.ConnectionID); conn != nil {
				ref.Label = conn.Alias + " · " + conn.Subject
			}
		}
		result.AppRefs = p.AppRefs
		result.StartState, result.Role, result.Source = "not_started", "router", "user"
		result.SyncedInput = tx != nil
		result.RewindRunID = rewind
		if assistantReply == "" {
			kind := "new"
			if p.EditMessageID != "" {
				kind = "edited"
			}
			st.MarkInput(result.ID, rewind, kind, p.Text, tx != nil)
		}
		if handoff != "" {
			result.Phase, result.Input = "worker", transfer.Context
			result.Input = boundedHistory(result.Input)
			attachWork(st, &result, "handoff", transfer.ID)
		}
		if p.QuestionID != "" {
			m := chat.OpenQuestion(st.Messages, p.QuestionID)
			if m == nil || m.ConversationID != c.ID || m.Question.WorkItemID != "" {
				return errors.New("This question has already been answered or belongs to another conversation. Refresh and try again.")
			}
			m.Question.Answer = p.Text
			st.MarkInput(result.ID, m.RunID, "question_answer", p.Text, tx != nil)
			if len(targets) == 0 && m.RunID != "" {
				// Use submitted attachments from the turn that asked this question.
				// Old Run records can already contain unrelated historical files.
				for _, prior := range st.Messages {
					if prior.RunID != m.RunID || prior.ConversationID != c.ID || prior.Role != "user" || prior.ExchangeKind != "" {
						continue
					}
					for _, fid := range prior.Files {
						if !slices.Contains(result.Files, fid) {
							result.Files = append(result.Files, fid)
						}
					}
				}
			}
			presentQuestions(st, time.Now())
		}
		st.Runs = append(st.Runs, result)
		startedRun = assistantReply == ""
		message := chat.Message{ID: state.ID(), ConversationID: c.ID, Role: "user", Text: messageText, Mentions: p.Mentions, AppRefs: p.AppRefs, Files: p.Files, RunID: result.ID, Created: state.Now(), Quote: p.Quote}
		if assistantReply != "" {
			message.Source = "assistant_control"
		}
		st.Messages = append(st.Messages, message)
		if assistantReply != "" {
			current := st.Run(result.ID)
			text := uiCopy(uiLanguage(st.Settings), assistantReply)
			recordChatMessage(st, current, chat.Message{ConversationID: c.ID, RunID: result.ID, Role: "assistant", Text: text}, chat.StreamPosition{})
			setRunState(st, current, "completed", "done", text, nil)
			result = *current
		}
		c.Workdir, c.NeedsWorkdir = path, false
		return nil
	})
	if e == nil {
		a.pumpRunInputs(result.ID)
		a.signal()
	}
	return result, e
}
