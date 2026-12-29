package routines

// Definition revisions snapshot execution inputs. StateVersion is separate so
// pause and rename participate in optimistic concurrency without moving time.
type Routine struct {
	MigrationIdentity      string              `json:"migrationIdentity,omitempty"`
	MigrationDependency    string              `json:"migrationDependency,omitempty"`
	MigrationNotification  bool                `json:"migrationNotification,omitempty"`
	MigrationConnectorApps map[string][]string `json:"migrationConnectorApps,omitempty"`
	ID                     string              `json:"id"`
	BotID                  string              `json:"botId"`
	ConversationID         string              `json:"conversationId"`
	Name                   string              `json:"name"`
	Instructions           string              `json:"instructions"`
	Schedule               RoutineSchedule     `json:"schedule"`
	EventTrigger           *EventTrigger       `json:"eventTrigger,omitempty"`
	ListenerStatus         string              `json:"listenerStatus,omitempty"`
	EventActionBlocked     bool                `json:"eventActionBlocked,omitempty"`
	EventGeneration        int                 `json:"eventGeneration,omitempty"`
	EventEnabledAt         string              `json:"eventEnabledAt,omitempty"`
	Workdir                string              `json:"workdir"`
	InputRefs              []string            `json:"inputRefs"`
	ContextNote            string              `json:"contextNote"`
	IncludeLastResult      bool                `json:"includeLastResult"`
	DeliveryPolicy         string              `json:"deliveryPolicy"`
	Enabled                bool                `json:"enabled"`
	Deleted                bool                `json:"deleted"`
	// RecheckDependencies distinguishes preflight holds from unresolved external effects.
	RecheckDependencies bool   `json:"recheckDependencies,omitempty"`
	HoldReason          string `json:"holdReason,omitempty"`
	StateVersion        int    `json:"stateVersion"`
	Revision            int    `json:"revision"`
	NameRevision        int    `json:"nameRevision,omitempty"`
	ScheduleRevision    int    `json:"scheduleRevision"`
	NextAt              string `json:"nextAt,omitempty"`
	ConsumedThrough     string `json:"consumedThrough,omitempty"`
	Created             string `json:"created"`
	Updated             string `json:"updated"`
}

func (r Routine) Identity() string {
	if r.MigrationIdentity != "" {
		return r.MigrationIdentity
	}
	return r.ID
}

type RoutineOccurrence struct {
	ID               string        `json:"id"`
	RoutineID        string        `json:"routineId"`
	Revision         int           `json:"revision"`
	ScheduleRevision int           `json:"scheduleRevision"`
	ScheduledFor     string        `json:"scheduledFor"`
	ObservedAt       string        `json:"observedAt"`
	Source           string        `json:"source"`
	OccurrenceKey    string        `json:"occurrenceKey"`
	Disposition      string        `json:"disposition"`
	Reason           string        `json:"reason,omitempty"`
	WorkItemID       string        `json:"workItemId,omitempty"`
	CoalescedFrom    string        `json:"coalescedFrom,omitempty"`
	CoalescedThrough string        `json:"coalescedThrough,omitempty"`
	Event            *EventReceipt `json:"event,omitempty"`
}
type RoutineCommandReceipt struct {
	Text       string   `json:"text"`
	RequestID  string   `json:"requestId"`
	Digest     string   `json:"digest"`
	ResultID   string   `json:"resultId"`
	Revision   int      `json:"revision"`
	Routine    *Routine `json:"routine,omitempty"`
	WorkItemID string   `json:"workItemId,omitempty"`
}
type SaveRoutineInput struct {
	RequestID         string          `json:"requestId" required:"true"`
	ID                string          `json:"id,omitempty"`
	BotID             string          `json:"botId" required:"true"`
	ExpectedVersion   int             `json:"expectedVersion"`
	Name              string          `json:"name" required:"true"`
	Instructions      string          `json:"instructions" required:"true"`
	Schedule          RoutineSchedule `json:"schedule" required:"true"`
	EventTrigger      *EventTrigger   `json:"eventTrigger,omitempty"`
	Workdir           string          `json:"workdir" required:"true"`
	InputRefs         []string        `json:"inputRefs"`
	ContextNote       string          `json:"contextNote"`
	IncludeLastResult bool            `json:"includeLastResult"`
	DeliveryPolicy    string          `json:"deliveryPolicy"`
	Enabled           bool            `json:"enabled"`
}
type RoutineControlInput struct {
	RequestID       string `json:"requestId" required:"true"`
	ExpectedVersion int    `json:"expectedVersion" required:"true"`
	Action          string `json:"action" required:"true"`
}
type MigratedRoutineDirectoryInput struct {
	Workdir         string `json:"workdir" required:"true"`
	ExpectedVersion int    `json:"expectedVersion" required:"true"`
}
type RoutineCommandResult struct {
	Routine    Routine `json:"routine"`
	WorkItemID string  `json:"workItemId,omitempty"`
	Receipt    string  `json:"receipt"`
}
