package devicesync

import (
	"net/http"
	"sort"
	"strings"
	"time"

	"yobo/server/internal/chat"
	"yobo/server/internal/state"
)

const (
	notificationApproval = "approval"
	notificationQuestion = "question"
	notificationRun      = "run"
)

type notificationItem struct {
	Kind   string `json:"kind"`
	Status string `json:"status"`
}

func validNotificationItemID(id string) bool {
	return len(id) == 32 && strings.Trim(id, "0123456789abcdef") == ""
}

func (h *Host) readNotificationItem(w http.ResponseWriter, request *http.Request, p principal, _ []byte) {
	id := request.PathValue("item")
	var result notificationItem
	err := h.store.ReadSync(func(reader state.SyncReader) error {
		st := reader.State
		device, ok := p.current(st)
		if !ok {
			return state.ErrSyncForbidden
		}
		conversation, err := conversationAccess(st, device, request.PathValue("id"), state.SyncView)
		if err != nil {
			return err
		}
		if validNotificationItemID(id) {
			item, permission := findNotificationItem(st, conversation, id)
			if item.Status != "" && allowedBot(st, device, conversation.BotID, permission) {
				result = item
			}
		}
		return nil
	})
	if err != nil {
		commandError(w, err)
		return
	}
	if result.Kind == "" {
		writeError(w, http.StatusNotFound, "notification_item_not_found")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func findNotificationItem(st *state.State, conversation *chat.Conversation, id string) (notificationItem, string) {
	// An ambiguous ID stays unresolved regardless of which fields the device may read.
	var item notificationItem
	var permission string
	if approval := st.Approval(id); approval != nil {
		if run := st.Run(approval.RunID); run != nil && run.ConversationID == conversation.ID && run.BotID == conversation.BotID {
			item = notificationItem{notificationApproval, approval.Status}
			permission = state.SyncApprove
		}
	}
	if message := st.Message(id); message != nil && message.ConversationID == conversation.ID && message.Question != nil {
		if item.Kind != "" || conversation.Source != "" || message.ExchangeKind != "" {
			return notificationItem{}, ""
		}
		item = notificationItem{notificationQuestion, notificationQuestionStatus(message.Question)}
		permission = state.SyncSend
	}
	if run := st.Run(id); run != nil && run.ConversationID == conversation.ID && run.BotID == conversation.BotID {
		if item.Kind != "" {
			return notificationItem{}, ""
		}
		item = notificationItem{notificationRun, run.Status}
		permission = state.SyncView
	}
	return item, permission
}

func notificationQuestionStatus(question *chat.Question) string {
	switch question.Resolution {
	case chat.QuestionExpired, chat.QuestionHandled:
		return question.Resolution
	}
	if question.Answer != "" {
		return "answered"
	}
	return "pending"
}

// The LAN device reads the same persisted attention and failure state used by
// account push. It retains its own OS notification receipts.
func (h *Host) lanNotifications(w http.ResponseWriter, _ *http.Request, p principal, _ []byte) {
	type address struct {
		Conversation string `json:"conversation"`
		Item         string `json:"item"`
	}
	items := make([]address, 0)
	err := h.store.ReadSync(func(reader state.SyncReader) error {
		st := reader.State
		device, ok := p.current(st)
		approved, err := time.Parse(time.RFC3339Nano, device.ApprovedAt)
		if !ok || device.Subject != "" || err != nil {
			return state.ErrSyncForbidden
		}
		if st.Sync.RecoveryID != "" && st.EnvironmentHold != "" {
			return nil
		}
		oldest := time.Now().Add(-time.Hour)
		candidates := recentNotificationEvents(st, oldest)
		sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].at.After(candidates[j].at) })
		for _, event := range candidates {
			if len(items) == 50 {
				break
			}
			if event.at.After(approved) && validNotificationItemID(event.conversation) && event.visibleTo(st, device) {
				items = append(items, address{event.conversation, event.item})
			}
		}
		return nil
	})
	if err != nil {
		commandError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

type notificationEvent struct {
	objectKind, item, bot, conversation, kind string
	at                                        time.Time
}

func (e notificationEvent) visibleTo(st *state.State, d state.SyncDevice) bool {
	c, err := conversationAccess(st, d, e.conversation, state.SyncView)
	if err != nil || c.BotID != e.bot || !validNotificationItemID(e.item) {
		return false
	}
	item, permission := findNotificationItem(st, c, e.item)
	if item.Kind != e.objectKind || !allowedBot(st, d, c.BotID, permission) {
		return false
	}
	switch item.Kind {
	case notificationApproval:
		return item.Status == "pending" || item.Status == "deferred"
	case notificationQuestion:
		return item.Status == "pending"
	default:
		return item.Status == e.kind
	}
}

func recentNotificationEvents(st *state.State, oldest time.Time) []notificationEvent {
	var candidates []notificationEvent
	addRecent := func(event notificationEvent, at string) {
		parsed, err := time.Parse(time.RFC3339Nano, at)
		if err == nil && !parsed.Before(oldest) {
			event.at = parsed
			candidates = append(candidates, event)
		}
	}
	for _, approval := range st.Approvals {
		if approval.Status == "pending" || approval.Status == "deferred" {
			if run := st.Run(approval.RunID); run != nil {
				addRecent(notificationEvent{objectKind: notificationApproval, item: approval.ID, bot: run.BotID, conversation: run.ConversationID, kind: "attention"}, approval.Created)
			}
		}
	}
	for _, message := range st.Messages {
		if message.Question != nil && message.Question.Answer == "" && message.Question.Resolution == "" && message.ExchangeKind == "" {
			if c := st.Conversation(message.ConversationID); c != nil && c.Source == "" {
				addRecent(notificationEvent{objectKind: notificationQuestion, item: message.ID, bot: c.BotID, conversation: c.ID, kind: "attention"}, message.Created)
			}
		}
	}
	for _, run := range st.Runs {
		if run.Status == "failed" && run.Phase != "introduction" && run.DingTalkReceipt == "" {
			addRecent(notificationEvent{objectKind: notificationRun, item: run.ID, bot: run.BotID, conversation: run.ConversationID, kind: run.Status}, run.Updated)
		}
	}
	return candidates
}
