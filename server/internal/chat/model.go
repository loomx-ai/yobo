package chat

import (
	"fmt"

	"yobo/server/internal/connectors"
)

type Conversation struct {
	NeedsWorkdir bool   `json:"needsWorkdir,omitempty"`
	ID           string `json:"id"`
	BotID        string `json:"botId"`
	Source       string `json:"source,omitempty"`
	Workdir      string `json:"workdir"`
	Created      string `json:"created"`
}
type RoutineNotice struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

type Message struct {
	Historical      bool                `json:"historical,omitempty"`
	RoutineNotice   *RoutineNotice      `json:"routineNotice,omitempty"`
	Unread          bool                `json:"unread,omitempty"`
	AppRefs         []connectors.AppRef `json:"appRefs,omitempty"`
	Source          string              `json:"source,omitempty"`
	RoutineID       string              `json:"routineId,omitempty"`
	ID              string              `json:"id"`
	ConversationID  string              `json:"conversationId"`
	Role            string              `json:"role"`
	Text            string              `json:"text"`
	SenderName      string              `json:"senderName,omitempty"`
	RunID           string              `json:"runId,omitempty"`
	Files           []string            `json:"files,omitempty"`
	Created         string              `json:"created"`
	Question        *Question           `json:"question,omitempty"`
	FromBotID       string              `json:"fromBotId,omitempty"`
	ToBotID         string              `json:"toBotId,omitempty"`
	ExchangeKind    string              `json:"exchangeKind,omitempty"`
	Mentions        []BotMention        `json:"mentions,omitempty"`
	QuoteSourceRole string              `json:"quoteSourceRole,omitempty"`
	Quote           *MessageQuote       `json:"quote,omitempty"`
	Reminder        *Reminder           `json:"reminder,omitempty"`
}

type Reminder struct {
	ID                     string `json:"id"`
	ItemID                 string `json:"itemId"`
	Version                int    `json:"version"`
	EvidenceMessageID      string `json:"evidenceMessageId,omitempty"`
	EvidenceConversationID string `json:"evidenceConversationId,omitempty"`
	ExpiresAt              string `json:"expiresAt"`
	Status                 string `json:"status,omitempty"`
	CheckAt                string `json:"checkAt,omitempty"`
	WorkNeedsReview        bool   `json:"workNeedsReview,omitempty"`
}

type MessageQuote struct {
	MessageID string `json:"messageId"`
	Text      string `json:"text"`
}

type MarkMessagesReadInput struct {
	MessageIDs []string `json:"messageIds" required:"true"`
}

// Keep field order and JSON encoding stable for persisted request digests.
type SendMessageInput struct {
	RequestID     string              `json:"requestId" required:"true"`
	Text          string              `json:"text" required:"true"`
	Workdir       string              `json:"workdir"`
	Files         []string            `json:"files"`
	TargetBotID   string              `json:"targetBotId"`
	TargetBotIDs  []string            `json:"targetBotIds"`
	Mentions      []BotMention        `json:"mentions"`
	QuestionID    string              `json:"questionId"`
	AppRefs       []connectors.AppRef `json:"appRefs,omitempty"`
	EditMessageID string              `json:"editMessageId,omitempty"`
	Quote         *MessageQuote       `json:"quote,omitempty"`
	ReminderID    string              `json:"reminderId,omitempty"`
}

// EditHarnessMismatch identifies the Harness that owns the original turn.
type EditHarnessMismatch struct {
	RequiredHarness string
}

func (e *EditHarnessMismatch) Error() string {
	return fmt.Sprintf("Switch back to %s to edit this message.", e.RequiredHarness)
}

// Offsets use UTF-16 code units, matching the desktop editor's string indexes.
type BotMention struct {
	BotID string `json:"botId"`
	Start int    `json:"start"`
	End   int    `json:"end"`
}
type Question struct {
	WorkItemID       string `json:"workItemId,omitempty"`
	PresentedAt      string `json:"presentedAt,omitempty"`
	FirstPresentedAt string `json:"firstPresentedAt,omitempty"`
	Expires          string `json:"expires,omitempty"`

	Text        string   `json:"text"`
	Options     []string `json:"options"`
	MultiSelect bool     `json:"multiSelect"`
	Answer      string   `json:"answer,omitempty"`
	Resolution  string   `json:"resolution,omitempty"`
}

const (
	QuestionExpired  = "expired"
	QuestionHandled  = "handled"
	QuestionRecovery = "recovery_review"
)
