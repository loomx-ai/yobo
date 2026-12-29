package devicesync

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"yobo/server/internal/telemetry"

	"yobo/server/internal/app/botconfig"
	"yobo/server/internal/chat"
	"yobo/server/internal/engine"
	"yobo/server/internal/state"
)

var (
	errModelCatalogChanged = errors.New("model_catalog_changed")
)

func validBotColor(color string) bool {
	return slices.Contains([]string{"red", "orange", "amber", "yellow", "green", "teal", "blue", "purple", "pink", "brown", "gray", "black"}, color)
}

type command struct {
	ID          string          `json:"commandId"`
	Environment string          `json:"environmentId"`
	Epoch       string          `json:"expectedDataEpoch"`
	Type        string          `json:"type"`
	Target      string          `json:"target"`
	Payload     json.RawMessage `json:"payload"`
}

type sendInput struct {
	Text               string             `json:"text"`
	WorkspaceRef       string             `json:"workspaceRef"`
	ExecutionRevision  uint64             `json:"executionRevision,omitempty"`
	RunID              string             `json:"runId,omitempty"`
	Attempt            string             `json:"attemptEpoch,omitempty"`
	QuestionID         string             `json:"questionId,omitempty"`
	EditMessageID      string             `json:"editMessageId,omitempty"`
	MessageVersion     string             `json:"messageVersion,omitempty"`
	TailVersion        string             `json:"tailVersion,omitempty"`
	Files              []string           `json:"files,omitempty"`
	HandoffID          string             `json:"handoffId,omitempty"`
	ReviewedRecoveryID string             `json:"reviewedRecoveryId,omitempty"`
	Quote              *chat.MessageQuote `json:"quote,omitempty"`
}

func receiptKey(p principal, commandID string) string {
	subject := p.Device.ID
	if p.Device.PeerGroup != "" {
		subject += "\n" + p.Device.PeerGroup + "\n" + p.Device.ShareEpoch
	}
	return digest([]byte(subject + "\n" + commandID))
}

func (h *Host) receipt(w http.ResponseWriter, r *http.Request, p principal, _ []byte) {
	var result state.SyncReceipt
	err := h.store.ReadSync(func(s state.SyncReader) error {
		d, ok := p.current(s.State)
		if !ok {
			return state.ErrSyncForbidden
		}
		if r.URL.Query().Get("expectedDataEpoch") != s.State.Sync.DataEpoch {
			return state.ErrSyncEpoch
		}
		result = s.State.Sync.Receipts[receiptKey(p, r.PathValue("id"))]
		if result.CommandID != "" && !receiptVisible(s.State, d, result) {
			return state.ErrSyncForbidden
		}
		return nil
	})
	if err != nil {
		commandError(w, err)
		return
	}
	if result.CommandID == "" {
		writeError(w, 404, "command_not_recorded")
		return
	}
	writeJSON(w, 200, publicReceipt(result))
}

func publicReceipt(receipt state.SyncReceipt) state.SyncReceipt {
	receipt.Digest = ""
	receipt.OriginDeviceID = ""
	return receipt
}

func receiptVisible(st *state.State, d state.SyncDevice, receipt state.SyncReceipt) bool {
	if receipt.DeviceID != "" {
		return d.Has("", state.SyncManageDevices)
	}
	if receipt.GroupID != "" && receipt.BotID == "" {
		return d.PeerGroup != ""
	}
	if receipt.BotDeleted {
		return d.Has("", state.SyncDeleteBot)
	}
	return allowedBot(st, d, receipt.BotID, state.SyncView)
}

func commandError(w http.ResponseWriter, err error) {
	var started *state.HandoffAlreadyStarted
	var editMismatch *chat.EditHarnessMismatch
	switch {
	case errors.Is(err, state.ErrStoreCheckpoint):
		writeError(w, http.StatusServiceUnavailable, "host_storage_unavailable")
	case errors.Is(err, state.ErrSyncForbidden):
		writeError(w, 403, err.Error())
	case errors.Is(err, botconfig.ErrBotNotFound):
		writeError(w, 404, "bot_not_found")
	case errors.Is(err, botconfig.ErrDeleteAssistant):
		writeError(w, 409, "bot_delete_assistant")
	case errors.Is(err, botconfig.ErrDeleteBotWhileBusy):
		writeError(w, 409, "bot_delete_busy")
	case errors.Is(err, state.ErrSyncEpoch), errors.Is(err, state.ErrSyncConflict), errors.Is(err, state.ErrSyncContext), errors.Is(err, errReset), errors.Is(err, state.ErrHandoffRecoveryReview),
		errors.Is(err, state.ErrMigrationBusy), errors.Is(err, state.ErrMigrationLocked), errors.Is(err, state.ErrMigrationModel), errors.Is(err, errModelCatalogChanged):
		writeError(w, 409, err.Error())
	case errors.As(err, &editMismatch) && engine.Supported(editMismatch.RequiredHarness):
		writeJSON(w, 409, map[string]any{"error": "edit_harness_mismatch", "current": map[string]string{
			"requiredHarness": editMismatch.RequiredHarness,
		}})
	case errors.As(err, &started):
		value := started.Receipt
		writeJSON(w, 409, map[string]any{"error": err.Error(), "receipt": map[string]string{
			"conversationId": value.ConversationID, "messageId": value.MessageID, "workId": value.WorkID, "runId": value.RunID,
		}})
	case errors.Is(err, errReferenceExpired):
		writeError(w, 410, err.Error())
	case errors.Is(err, errFileTransferBusy):
		fileTransferBusy(w)
	case errors.Is(err, errReferenceOffline):
		writeError(w, 503, err.Error())
	default:
		writeError(w, 400, "command_rejected")
	}
}

type commandRequest struct {
	command
	peer principal
	key  string
	http *http.Request
}

// Authorization and version checks run on preflight and again under the
// Store's writer lock. Only apply may perform the business operation.
type preparedCommand struct {
	payload         any
	authorize       func(*state.State, state.SyncDevice) (string, error)
	validate        func(*state.State) error
	visibleConflict func(*state.State, state.SyncDevice) any
	apply           func(state.SyncTransaction) error
}

func (input commandRequest) conversation(permission string) func(*state.State, state.SyncDevice) (string, error) {
	return func(st *state.State, d state.SyncDevice) (string, error) {
		c, err := conversationAccess(st, d, input.Target, permission)
		if err != nil {
			return "", err
		}
		return c.BotID, nil
	}
}

func (h *Host) command(w http.ResponseWriter, r *http.Request, p principal, raw []byte) {
	var input command
	if decode(raw, &input) != nil || len(input.ID) < 16 || len(input.ID) > 100 || !safeToken(input.ID) ||
		len(input.Target) > 128 || !safeToken(input.Target) || len(input.Payload) == 0 || strings.EqualFold(string(input.Payload), "null") {
		writeError(w, 400, "invalid_request")
		return
	}
	key := receiptKey(p, input.ID)
	request := commandRequest{command: input, peer: p, key: key, http: r}
	var operation *preparedCommand
	switch input.Type {
	case "message.send", "handoff.start":
		operation = h.prepareMessageSend(request)
	case "messages.read":
		operation = h.prepareMessagesRead(request)
	case "conversation.stop":
		operation = h.prepareConversationStop(request)
	case "run.stop":
		operation = h.prepareRunStop(request)
	case "approval.decide":
		operation = h.prepareApprovalDecide(request)
	case "connection.decide":
		operation = h.prepareConnectionDecide(request)
	case "question.select":
		operation = h.prepareQuestionSelect(request)
	case "work.answer":
		operation = h.prepareWorkAnswer(request)
	case "routine.control":
		operation = h.prepareRoutineControl(request)
	case "routine.patch":
		operation = h.prepareRoutinePatch(request)
	case "bot.model.set":
		operation = h.prepareBotModelSet(request)
	case "bot.identity.patch":
		operation = h.prepareBotIdentityPatch(request)
	case "bot.sidebar.move", "bot.group.create":
		operation = h.prepareBotSidebarMove(request)
	case "bot.group.rename":
		operation = h.prepareBotGroupRename(request)
	case "bot.patch":
		operation = h.prepareBotPatch(request)
	case "bot.create":
		operation = h.prepareBotCreate(request)
	case "bot.delete":
		operation = h.prepareBotDelete(request)
	case "device.grant":
		operation = h.prepareDeviceGrant(request)
	case "command.cancel":
		operation = h.prepareCommandCancel(request)
	default:
		writeError(w, 400, "unknown_command")
		return
	}
	if operation == nil {
		writeError(w, 400, "invalid_request")
		return
	}
	normalized, _ := json.Marshal(operation.payload)
	digest := digest(append([]byte(input.Type+"\n"+input.Target+"\n"), normalized...))
	var botID string
	guard := state.SyncTransaction{
		Before: func(st *state.State) (bool, error) {
			d, ok := p.current(st)
			if !ok || input.Environment != st.Sync.EnvironmentID {
				return false, state.ErrSyncForbidden
			}
			var err error
			botID, err = operation.authorize(st, d)
			if err != nil {
				return false, err
			}
			if input.Epoch != st.Sync.DataEpoch {
				return false, state.ErrSyncEpoch
			}
			if prior, exists := st.Sync.Receipts[key]; exists {
				if prior.Cancelled || prior.Digest != digest {
					return false, state.ErrSyncConflict
				}
				return false, nil
			}
			if st.Sync.RecoveryID != "" && st.EnvironmentHold != "" && input.Type != "messages.read" {
				return false, state.ErrSyncContext
			}
			if operation.validate != nil {
				if err := operation.validate(st); err != nil {
					return false, err
				}
			}
			return true, nil
		},
		After: func(st *state.State, value state.SyncReceipt) error {
			if value.BotID == "" {
				value.BotID = botID
			}
			if input.Type == "bot.create" {
				if conversation := st.MainConversation(value.BotID); conversation != nil {
					value.ConversationID = conversation.ID
				}
				if p.Device.PeerGroup == "" {
					d := st.Sync.Devices[p.Device.ID]
					if d.Bots == nil {
						d.Bots = map[string][]string{}
					}
					d.Bots[value.BotID] = []string{state.SyncView}
					st.Sync.Devices[d.ID] = d
				}
			}
			value.CommandID, value.Digest = input.ID, digest
			if value.MessageID != "" && (input.Type == "message.send" || input.Type == "handoff.start") {
				value.OriginDeviceID = p.Device.ID
			}
			if st.Sync.Receipts == nil {
				st.Sync.Receipts = map[string]state.SyncReceipt{}
			}
			st.Sync.Receipts[key] = value
			return nil
		},
	}
	var proceed bool
	err := h.store.ReadSync(func(s state.SyncReader) error {
		var err error
		proceed, err = guard.Before(s.State)
		return err
	})
	if err == nil && proceed {
		err = operation.apply(guard)
	}
	if err != nil {
		if errors.Is(err, state.ErrSyncConflict) {
			h.metrics.commandConflicts.Add(1)
			telemetry.Count("sync", "", "command_conflicts")
			if operation.visibleConflict != nil {
				var current any
				readErr := h.store.ReadSync(func(r state.SyncReader) error {
					d, ok := p.current(r.State)
					if !ok {
						return state.ErrSyncForbidden
					}
					if _, err := operation.authorize(r.State, d); err != nil {
						return err
					}
					current = operation.visibleConflict(r.State, d)
					return nil
				})
				if readErr != nil {
					commandError(w, readErr)
					return
				}
				writeJSON(w, 409, map[string]any{"error": err.Error(), "current": current})
				return
			}
		}
		commandError(w, err)
		return
	}
	if !proceed {
		h.metrics.commandReplays.Add(1)
		telemetry.Count("sync", "", "command_replays")
	}
	var result state.SyncReceipt
	err = h.store.ReadSync(func(s state.SyncReader) error {
		d, ok := p.current(s.State)
		result = s.State.Sync.Receipts[key]
		if !ok || !receiptVisible(s.State, d, result) {
			return state.ErrSyncForbidden
		}
		return nil
	})
	if err != nil {
		commandError(w, err)
		return
	}
	writeJSON(w, 200, publicReceipt(result))
}

func botPermissions(bot string, permissions []string) func(*state.State, state.SyncDevice) (string, error) {
	return func(st *state.State, d state.SyncDevice) (string, error) {
		if slices.ContainsFunc(permissions, func(permission string) bool { return !allowedBot(st, d, bot, permission) }) {
			return "", state.ErrSyncForbidden
		}
		return bot, nil
	}
}
