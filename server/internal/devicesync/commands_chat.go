package devicesync

import (
	"yobo/server/internal/chat"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
)

func (h *Host) prepareMessageSend(input commandRequest) *preparedCommand {
	op := &preparedCommand{}
	var args sendInput
	if !input.decodePayload(&args) || args.WorkspaceRef == "" ||
		args.EditMessageID != "" && (args.ExecutionRevision == 0 || len(args.MessageVersion) != 64 || len(args.TailVersion) != 64) {
		return nil
	}
	// Ordinary sends follow the live conversation, including outbox delivery
	// and retries after a missing receipt. Explicit targets keep their fences.
	onlineSend := input.http.URL.Query().Get("sendMode") == "online" && input.Type == "message.send" &&
		args.RunID == "" && args.QuestionID == "" && args.EditMessageID == ""
	op.payload = args
	op.authorize = func(st *state.State, d state.SyncDevice) (string, error) {
		bot, err := input.conversation(state.SyncSend)(st, d)
		if err != nil || len(args.Files) > 0 && !d.Has(bot, state.SyncFiles) {
			return "", state.ErrSyncForbidden
		}
		if args.HandoffID != "" {
			record, err := readableHandoff(st, d, args.HandoffID)
			if err != nil || record.BotID != bot {
				return "", state.ErrSyncForbidden
			}
		}
		return bot, nil
	}
	if args.EditMessageID != "" {
		op.visibleConflict = func(st *state.State, d state.SyncDevice) any {
			if !d.Has(st.Conversation(input.Target).BotID, state.SyncView) {
				return nil
			}
			base := conversationEditBase(st, input.Target)
			if base == nil {
				return nil
			}
			return map[string]any{"editBase": base, "messageText": st.Message(base.MessageID).Text,
				"executionRevision": st.Sync.Revision(input.Target)}
		}
	}
	op.validate = func(st *state.State) error {
		c := st.Conversation(input.Target)
		if args.HandoffID != "" && c.Source == "" && st.EnvironmentHold == "" {
			record := st.Sync.Handoffs[args.HandoffID]
			if record.Started != nil && record.Started.ConversationID == c.ID {
				return &state.HandoffAlreadyStarted{Receipt: *record.Started}
			}
			if err := record.CheckRecoveryReview(args.ReviewedRecoveryID); err != nil {
				return err
			}
		}
		ref, _ := workspaceTarget(st, c)
		matchesWorkspace := equalSecret(ref, args.WorkspaceRef)
		if !matchesWorkspace && args.HandoffID != "" && args.ExecutionRevision != 0 {
			ref, _, _ := currentHandoffWorkspace(st, st.Sync.Handoffs[args.HandoffID])
			matchesWorkspace = equalSecret(ref, args.WorkspaceRef)
		}
		contextChanged := st.EnvironmentHold != "" || c.Source != "" || !matchesWorkspace
		revisionChanged := !onlineSend && args.ExecutionRevision != 0 && args.ExecutionRevision != st.Sync.Revision(c.ID)
		if args.EditMessageID != "" {
			if contextChanged {
				return state.ErrSyncConflict
			}
			base := conversationEditBase(st, c.ID)
			if base == nil || base.MessageID != args.EditMessageID || base.MessageVersion != args.MessageVersion || base.TailVersion != args.TailVersion {
				return state.ErrSyncConflict
			}
			if err := st.Run(st.Message(base.MessageID).RunID).CheckEditHarness(st.Bot(c.BotID).Engine); err != nil {
				return err
			}
			if revisionChanged {
				return state.ErrSyncConflict
			}
		} else if contextChanged || revisionChanged {
			return state.ErrSyncContext
		}
		if args.RunID != "" {
			run := st.Run(args.RunID)
			if run == nil || run.ConversationID != c.ID || run.BotID != c.BotID || run.AttemptEpoch != args.Attempt || state.IsTerminal(run.Status) {
				return state.ErrSyncContext
			}
		}
		return nil
	}
	op.apply = func(guard state.SyncTransaction) error {
		if args.HandoffID != "" {
			record, err := h.handoffRecord(input.peer, args.HandoffID)
			if err != nil {
				return err
			}
			if record.Started == nil && record.Reference != nil {
				_, err = h.fetchReferencePage(input.http.Context(), *record.Reference, "")
				if err != nil {
					return err
				}
			}
		}
		if args.HandoffID != "" {
			guard.HandoffWorkdir = func(st *state.State) (string, error) {
				if ref, _ := workspaceTarget(st, st.Conversation(input.Target)); equalSecret(ref, args.WorkspaceRef) {
					return "", nil
				}
				ref, _, path := currentHandoffWorkspace(st, st.Sync.Handoffs[args.HandoffID])
				if !equalSecret(ref, args.WorkspaceRef) {
					return "", state.ErrSyncContext
				}
				return path, nil
			}
		}
		_, err := h.exec.SendSyncedMessage(input.Target, chat.SendMessageInput{RequestID: digest([]byte(input.Epoch + input.key)),
			Text: args.Text, Files: args.Files, EditMessageID: args.EditMessageID, QuestionID: args.QuestionID, Quote: args.Quote},
			guard, args.HandoffID, args.RunID, input.peer.Device.ID)
		return err
	}
	return op
}

func (h *Host) prepareMessagesRead(input commandRequest) *preparedCommand {
	op := &preparedCommand{}
	var args chat.MarkMessagesReadInput
	if decode(input.Payload, &args) != nil || len(args.MessageIDs) > 500 {
		return nil
	}
	op.payload, op.authorize = args, input.conversation(state.SyncView)
	op.apply = func(guard state.SyncTransaction) error {
		return h.exec.MarkSyncedMessagesRead(input.Target, args, guard)
	}
	return op
}

func (h *Host) prepareConversationStop(input commandRequest) *preparedCommand {
	op := &preparedCommand{}
	var args state.StopConversationInput
	if decode(input.Payload, &args) != nil || !isHexID(args.Version, 32) {
		return nil
	}
	op.payload, op.authorize = args, input.conversation(state.SyncSend)
	op.apply = func(guard state.SyncTransaction) error { return h.exec.StopConversation(input.Target, args, &guard) }
	return op
}

func (h *Host) prepareRunStop(input commandRequest) *preparedCommand {
	op := &preparedCommand{}
	var args struct {
		Attempt string `json:"attemptEpoch"`
	}
	if decode(input.Payload, &args) != nil {
		return nil
	}
	op.payload = args
	op.authorize = func(st *state.State, d state.SyncDevice) (string, error) {
		run := st.Run(input.Target)
		if run == nil || !allowedBot(st, d, run.BotID, state.SyncSend) || run.DingTalkReceipt != "" {
			return "", state.ErrSyncForbidden
		}
		if c := st.Conversation(run.ConversationID); c == nil || c.BotID != run.BotID || run.ParentID != "" && run.WorkItemID == "" {
			return "", state.ErrSyncForbidden
		}
		return run.BotID, nil
	}
	op.validate = func(st *state.State) error {
		if st.Run(input.Target).AttemptEpoch != args.Attempt {
			return state.ErrSyncContext
		}
		return nil
	}
	op.apply = func(guard state.SyncTransaction) error { return h.exec.CancelSyncedRun(input.Target, guard) }
	return op
}

func (h *Host) prepareQuestionSelect(input commandRequest) *preparedCommand {
	op := &preparedCommand{}
	var args struct{}
	if decode(input.Payload, &args) != nil {
		return nil
	}
	op.payload = args
	op.authorize = func(st *state.State, d state.SyncDevice) (string, error) {
		for _, message := range st.Messages {
			if message.ID != input.Target || message.Question == nil {
				continue
			}
			c, err := conversationAccess(st, d, message.ConversationID, state.SyncSend)
			if err != nil || c.Source != "" || message.ExchangeKind != "" {
				return "", state.ErrSyncForbidden
			}
			if itemID := message.Question.WorkItemID; itemID != "" {
				item := st.WorkItem(itemID)
				if item == nil || item.BotID != c.BotID || item.ConversationID != c.ID ||
					(item.Source == work.SourceEventTask && (d.PeerGroup == "" || !d.Has(c.BotID, state.SyncApprove))) {
					return "", state.ErrSyncForbidden
				}
			}
			return c.BotID, nil
		}
		return "", state.ErrSyncForbidden
	}
	op.apply = func(guard state.SyncTransaction) error { return h.exec.SelectSyncedQuestion(input.Target, guard) }
	return op
}

func (h *Host) prepareWorkAnswer(input commandRequest) *preparedCommand {
	op := &preparedCommand{}
	var args work.Input
	if !input.decodePayload(&args) {
		return nil
	}
	op.payload = args
	op.authorize = func(st *state.State, d state.SyncDevice) (string, error) {
		item := st.WorkItem(input.Target)
		if item == nil || !allowedBot(st, d, item.BotID, state.SyncSend) {
			return "", state.ErrSyncForbidden
		}
		if item.Source == work.SourceEventTask && (d.PeerGroup == "" || !d.Has(item.BotID, state.SyncApprove)) {
			return "", state.ErrSyncForbidden
		}
		if c := st.Conversation(item.ConversationID); c == nil || c.Source != "" || c.BotID != item.BotID {
			return "", state.ErrSyncForbidden
		}
		return item.BotID, nil
	}
	op.apply = func(guard state.SyncTransaction) error {
		args.RequestID = digest([]byte(input.Epoch + input.key))
		_, err := h.exec.AnswerSyncedWork(input.Target, args, guard)
		return err
	}
	return op
}
