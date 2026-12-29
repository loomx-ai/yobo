package work

import "yobo/server/internal/chat"

const SourceEventTask = "event_task"

type Input struct {
	RequestID  string             `json:"requestId" required:"true"`
	QuestionID string             `json:"questionId"`
	IntentID   string             `json:"intentId,omitempty"`
	Text       string             `json:"text" required:"true"`
	Quote      *chat.MessageQuote `json:"quote,omitempty"`
}

// WorkItem survives individual model calls. Inputs and execution configuration
// are fixed on its first Run; follow-up calls explicitly reference that Run.
type WorkItem struct {
	Historical         bool              `json:"historical,omitempty"`
	ConnectorPending   string            `json:"connectorPending,omitempty"`
	RecoveryReviewID   string            `json:"recoveryReviewId,omitempty"`
	ID                 string            `json:"id"`
	BotID              string            `json:"botId"`
	ConversationID     string            `json:"conversationId"`
	Source             string            `json:"source"`
	SourceID           string            `json:"sourceId"`
	RoutineID          string            `json:"routineId,omitempty"`
	RoutineName        string            `json:"routineName,omitempty"`
	Revision           int               `json:"revision"`
	Goal               string            `json:"goal"`
	Status             string            `json:"status"`
	ActiveRunID        string            `json:"activeRunId"`
	RunIDs             []string          `json:"runIds"`
	Result             string            `json:"result"`
	ResultVersion      int               `json:"resultVersion"`
	Error              string            `json:"error,omitempty"`
	DeliveryPolicy     string            `json:"deliveryPolicy"`
	FirstStartDeadline string            `json:"firstStartDeadline"`
	QueueDeadline      string            `json:"queueDeadline,omitempty"`
	InputDeadline      string            `json:"inputDeadline,omitempty"`
	QuestionID         string            `json:"questionId,omitempty"`
	ActiveElapsedMS    int64             `json:"activeElapsedMs"`
	Created            string            `json:"created"`
	Updated            string            `json:"updated"`
	Inputs             []WorkInstruction `json:"inputs,omitempty"`
}

// An instruction is durable even while the current native call cannot steer.
// Included means supplied to a later Run, not proof that its goal was achieved.
type WorkInstruction struct {
	RequestID     string `json:"requestId"`
	Digest        string `json:"digest"`
	Text          string `json:"text"`
	State         string `json:"state"`
	ReceivedRunID string `json:"receivedRunId"`
	AppliedRunID  string `json:"appliedRunId,omitempty"`
	Created       string `json:"created"`
}

type WorkReport struct {
	Outcome      string   `json:"outcome"`
	Summary      string   `json:"summary"`
	ArtifactIDs  []string `json:"artifactIds"`
	EvidenceRefs []string `json:"evidenceRefs"`
	Question     string   `json:"question,omitempty"`
}

type Delivery struct {
	WorkStatus    string   `json:"workStatus,omitempty"`
	RoutineName   string   `json:"routineName,omitempty"`
	WorkError     string   `json:"workError,omitempty"`
	NextAt        string   `json:"nextAt,omitempty"`
	Held          bool     `json:"held,omitempty"`
	Recovered     bool     `json:"recovered,omitempty"`
	ID            string   `json:"id"`
	WorkItemID    string   `json:"workItemId"`
	ResultVersion int      `json:"resultVersion"`
	Destination   string   `json:"destination"`
	State         string   `json:"state"`
	MessageID     string   `json:"messageId,omitempty"`
	SummaryRunID  string   `json:"summaryRunId,omitempty"`
	Error         string   `json:"error,omitempty"`
	Created       string   `json:"created"`
	RunID         string   `json:"runId,omitempty"`
	Text          string   `json:"text,omitempty"`
	Files         []string `json:"files,omitempty"`
	Quiet         bool     `json:"quiet,omitempty"`
}
