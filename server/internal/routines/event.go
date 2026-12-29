package routines

import (
	"encoding/json"

	dingevents "yobo/server/internal/eventapps/dingtalk"
)

const (
	EventSourceUnavailable = "This automatic task's event source is no longer supported."
	EventSourceNeedsSetup  = "Connect a supported event source before enabling this automatic task."
	EventNeedsSetupStatus  = "needs_configuration"
	EventUnconfiguredKind  = "unconfigured"
	EventWorkerKind        = "worker"
	EventDingTalkKind      = "dingtalk_event"
	EventAgentWorkflow     = "agent"
	LegacyDingTalkPreview  = "dingtalk_preview"
	EventDingTalkLogin     = "dingtalk_login"
	EventDingTalkInstall   = "dingtalk_install"
	EventDingTalkVersion   = "dingtalk_version"
	EventDingTalkAccount   = "dingtalk_account"
)

func DingTalkSetupRequired(status string) bool {
	switch status {
	case EventDingTalkLogin, EventDingTalkInstall, EventDingTalkVersion, EventDingTalkAccount:
		return true
	}
	return false
}

// EventTrigger is the user-saved configuration on the owning device.
type EventTrigger struct {
	Kind      string             `json:"kind"`
	Profile   string             `json:"profile,omitempty"`
	Scope     string             `json:"scope"`
	Workflow  string             `json:"workflow"`
	Condition string             `json:"condition,omitempty"`
	DeviceID  string             `json:"deviceId,omitempty"`
	Filter    *dingevents.Filter `json:"filter,omitempty"`

	// Retain retired definitions for inspection without interpreting or running them.
	LegacyRules   json.RawMessage `json:"approveRules,omitempty" public:"-"`
	LegacyPreview json.RawMessage `json:"preview,omitempty" public:"-"`
}

func (t EventTrigger) Supported() bool {
	if len(t.LegacyRules) != 0 || len(t.LegacyPreview) != 0 {
		return false
	}
	switch t.Kind {
	case EventWorkerKind:
		return t.Profile != "" && t.Workflow != "" && t.Filter == nil
	case EventDingTalkKind:
		return t.Workflow == EventAgentWorkflow && t.Filter.Valid()
	case "query":
		return t.Workflow == "mr_review" && t.Profile == "" && t.Filter == nil
	}
	return false
}

type EventAccountInput struct {
	Profile         string `json:"profile" required:"true"`
	ExpectedVersion int    `json:"expectedVersion" required:"true"`
}

// EventReceipt is local to the device that accepted the event.
type EventReceipt struct {
	Trigger         EventTrigger        `json:"trigger"`
	SourceID        string              `json:"sourceId"`
	MessageID       string              `json:"messageId,omitempty"`
	ConversationID  string              `json:"conversationId,omitempty"`
	SenderID        string              `json:"senderId,omitempty"`
	Group           bool                `json:"group,omitempty"`
	Subject         string              `json:"subject"`
	Payload         json.RawMessage     `json:"payload,omitempty" public:"-"`
	Message         *dingevents.Message `json:"message,omitempty" public:"-"`
	BusinessKey     string              `json:"businessKey,omitempty"`
	HeadSHA         string              `json:"headSha,omitempty"`
	BaseSHA         string              `json:"baseSha,omitempty"`
	ResolveAttempts int                 `json:"resolveAttempts,omitempty"`
	ResolveAfter    string              `json:"resolveAfter,omitempty"`
	// Historical receipts are never replayed.
	Action        string `json:"action,omitempty"`
	Reply         string `json:"reply,omitempty"`
	ReplyID       string `json:"replyId,omitempty"`
	ReplyAttempts int    `json:"replyAttempts,omitempty"`
	ReplyAfter    string `json:"replyAfter,omitempty"`
}
