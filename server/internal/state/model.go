package state

import (
	"encoding/json"

	"yobo/server/internal/assistant"
	"yobo/server/internal/bots"
	"yobo/server/internal/chat"
	"yobo/server/internal/connectors"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/routines"
	"yobo/server/internal/settings"
	"yobo/server/internal/work"
	"yobo/server/internal/workspace"
)

type Run struct {
	SyncedInput           bool                 `json:"syncedInput,omitempty" public:"-"`
	Historical            bool                 `json:"historical,omitempty"`
	RecoveryDispatch      *RunRecoveryDispatch `json:"recoveryDispatch,omitempty" public:"-"`
	ChatThread            string               `json:"chatThread,omitempty" public:"-"`
	ChatTurn              string               `json:"chatTurn,omitempty" public:"-"`
	ChatConfiguration     string               `json:"chatConfiguration,omitempty" public:"-"`
	ChatHistoryDigest     string               `json:"chatHistoryDigest,omitempty" public:"-"`
	ChatReplyDigest       string               `json:"chatReplyDigest,omitempty" public:"-"`
	RewindRunID           string               `json:"rewindRunId,omitempty" public:"-"`
	DingTalkDeliveryEpoch string               `json:"dingTalkDeliveryEpoch,omitempty" public:"-"`
	DingTalkReplyMessage  string               `json:"dingTalkReplyMessage,omitempty" public:"-"`

	DingTalkReceipt string              `json:"dingTalkReceipt,omitempty" public:"-"`
	DingTalkNotify  string              `json:"dingTalkNotify,omitempty" public:"-"`
	DingTalkAt      *dingtalk.Mention   `json:"dingTalkAt,omitempty" public:"-"`
	Inputs          []RunInput          `json:"inputs,omitempty"`
	ApprovalMode    string              `json:"approvalMode,omitempty"`
	AppRefs         []connectors.AppRef `json:"appRefs,omitempty"`
	WorkItemID      string              `json:"workItemId,omitempty"`
	Role            string              `json:"role,omitempty"`
	Source          string              `json:"source,omitempty"`
	RetryOf         string              `json:"retryOf,omitempty"`
	StartState      string              `json:"startState,omitempty"`
	AttemptEpoch    string              `json:"attemptEpoch,omitempty"`
	StartedAt       string              `json:"startedAt,omitempty"`
	FinishedAt      string              `json:"finishedAt,omitempty"`
	ActiveElapsedMS int64               `json:"activeElapsedMs,omitempty"`
	ReportError     string              `json:"reportError,omitempty"`
	Report          *work.WorkReport    `json:"report,omitempty"`
	DeliveryID      string              `json:"deliveryId,omitempty"`

	ID              string   `json:"id"`
	ConversationID  string   `json:"conversationId"`
	BotID           string   `json:"botId"`
	RequestID       string   `json:"requestId"`
	Digest          string   `json:"digest"`
	ParentID        string   `json:"parentId,omitempty"`
	TargetBotID     string   `json:"targetBotId,omitempty"`
	TargetBotIDs    []string `json:"targetBotIds,omitempty"`
	Goal            string   `json:"goal"`
	Input           string   `json:"input"`
	Expected        string   `json:"expected,omitempty"`
	Workdir         string   `json:"workdir"`
	Engine          string   `json:"engine"`
	Model           string   `json:"model"`
	ReasoningEffort string   `json:"reasoningEffort,omitempty"`
	ServiceTier     string   `json:"serviceTier,omitempty"`
	Instructions    string   `json:"instructions"`
	Status          string   `json:"status"`
	Phase           string   `json:"phase"`
	Result          string   `json:"result"`
	Error           string   `json:"error,omitempty"`
	Files           []string `json:"files"`
	NativeIDs       []string `json:"nativeIds"`
	Created         string   `json:"created"`
	Updated         string   `json:"updated"`
}

type RunInput struct {
	RequestID       string `json:"requestId"`
	Digest          string `json:"digest"`
	MessageID       string `json:"messageId"`
	State           string `json:"state"`
	Error           string `json:"error,omitempty"`
	Engine          string `json:"engine,omitempty"`
	Model           string `json:"model,omitempty"`
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
	ServiceTier     string `json:"serviceTier,omitempty"`
}
type Approval struct {
	IntentID  string          `json:"intentId,omitempty"`
	ID        string          `json:"id"`
	RunID     string          `json:"runId"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
	Digest    string          `json:"digest"`
	Baseline  string          `json:"baseline"`
	Status    string          `json:"status"`
	Created   string          `json:"created"`
	Expires   string          `json:"expires"`
}
type ToolRecord struct {
	ID      string `json:"id"`
	RunID   string `json:"runId"`
	Name    string `json:"name"`
	Input   string `json:"input"`
	Output  string `json:"output"`
	Status  string `json:"status"`
	Created string `json:"created"`
}

// StoredFile keeps the local path out of HTTP snapshots.
type StoredFile struct {
	workspace.File
	LocalPath       string `json:"localPath"`
	DingTalkVoice   bool   `json:"dingTalkVoice,omitempty"`
	DingTalkExcerpt string `json:"dingTalkExcerpt,omitempty"`
}
type State struct {
	inputObservation      *inputObservation
	directReply           string
	AccessDefaultsUpdated bool                           `json:"accessDefaultsUpdated,omitempty" public:"-"`
	Sync                  SyncState                      `json:"deviceSync"`
	Assistant             assistant.State                `json:"assistant"`
	DingTalkAccounts      []dingtalk.Account             `json:"dingTalkAccounts"`
	DingTalkReceipts      []dingtalk.Receipt             `json:"dingTalkReceipts"`
	DingTalkHistory       []dingtalk.ConversationHistory `json:"dingTalkHistory,omitempty" public:"-"`
	DingTalkOutbox        []dingtalk.Delivery            `json:"dingTalkOutbox"`
	connectors.LocalState
	Routines        []routines.Routine               `json:"routines"`
	Occurrences     []routines.RoutineOccurrence     `json:"occurrences"`
	RoutineReceipts []routines.RoutineCommandReceipt `json:"routineReceipts"`

	WorkItems       []work.WorkItem `json:"workItems"`
	Deliveries      []work.Delivery `json:"deliveries"`
	EnvironmentHold string          `json:"environmentHold,omitempty"`

	Bots               []bots.Bot          `json:"bots"`
	BotGroups          []bots.BotGroup     `json:"botGroups,omitempty"`
	UngroupedIndex     *int                `json:"ungroupedIndex,omitempty"`
	Conversations      []chat.Conversation `json:"conversations"`
	Messages           []chat.Message      `json:"messages"`
	Runs               []Run               `json:"runs"`
	Approvals          []Approval          `json:"approvals"`
	Tools              []ToolRecord        `json:"tools"`
	Files              []StoredFile        `json:"files"`
	Settings           settings.Settings   `json:"settings"`
	AgentDefaultModels map[string]string   `json:"agentDefaultModels,omitempty" public:"-"`
}

func (st *State) BotModel(b bots.Bot) string {
	if b.Model != "" {
		return b.Model
	}
	return st.AgentDefaultModels[b.Engine]
}

func (st *State) Run(id string) *Run {
	for i := range st.Runs {
		if st.Runs[i].ID == id {
			return &st.Runs[i]
		}
	}
	return nil
}

func (st *State) Approval(id string) *Approval {
	for i := range st.Approvals {
		if st.Approvals[i].ID == id {
			return &st.Approvals[i]
		}
	}
	return nil
}

type Event struct {
	Objects        []EventObject `json:"objects,omitempty"`
	Sequence       int64         `json:"sequence"`
	EventID        string        `json:"event_id"`
	SchemaVersion  int           `json:"schema_version"`
	Type           string        `json:"type"`
	ConversationID string        `json:"conversation_id"`
	RunID          string        `json:"run_id,omitempty"`
	OccurredAt     string        `json:"occurred_at"`
}
