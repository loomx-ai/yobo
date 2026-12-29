package httpapi

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"time"

	"yobo/server/internal/assistant"
	"yobo/server/internal/bots"
	"yobo/server/internal/chat"
	"yobo/server/internal/connectors"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/engine"
	"yobo/server/internal/productcopy"
	"yobo/server/internal/routines"
	"yobo/server/internal/settings"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
	"yobo/server/internal/workspace"
)

// PublicState is the client view of persisted state. Storage-only fields never
// cross this projection; changing persistence does not change the wire format.
type PublicState struct {
	Assistant          *assistant.Settings               `json:"assistant,omitempty"`
	AppInstalls        []connectors.AppInstall           `json:"appInstalls"`
	AppLinks           []connectors.AppLinkStatus        `json:"appLinks,omitempty"`
	Connections        []connectors.Connection           `json:"connections"`
	ConnectionGrants   []connectors.ConnectionGrant      `json:"connectionGrants"`
	ConnectionRequests []connectors.ConnectionRequest    `json:"connectionRequests"`
	ConnectorIntents   []connectors.ConnectorIntent      `json:"connectorIntents"`
	ConnectorReceipts  []connectors.ConnectorReceipt     `json:"connectorReceipts"`
	Routines           []routines.Routine                `json:"routines"`
	WorkItems          []work.WorkItem                   `json:"workItems"`
	Deliveries         []work.Delivery                   `json:"deliveries"`
	RestoredQueue      *RestoredQueue                    `json:"restoredQueue,omitempty"`
	EnvironmentHold    string                            `json:"environmentHold"`
	HandoffBots        map[string]bool                   `json:"handoffBots,omitempty"`
	MigrationBots      map[string]state.MigrationSummary `json:"migrationBots,omitempty"`
	Bots               []bots.Bot                        `json:"bots"`
	BotGroups          []bots.BotGroup                   `json:"botGroups,omitempty"`
	UngroupedIndex     *int                              `json:"ungroupedIndex,omitempty"`
	Conversations      []chat.Conversation               `json:"conversations"`
	Messages           []chat.Message                    `json:"messages"`
	Runs               []PublicRun                       `json:"runs"`
	Approvals          []state.Approval                  `json:"approvals"`
	Tools              []state.ToolRecord                `json:"tools"`
	Files              []workspace.File                  `json:"files"`
	Settings           settings.Settings                 `json:"settings"`
}

type RestoredQueue struct {
	RecoveryID string `json:"recoveryId" required:"true"`
	Count      int    `json:"count" required:"true"`
}

type Snapshot struct {
	Page               *WorkspacePage                    `json:"page,omitempty"`
	ConversationViews  map[string]state.ConversationView `json:"conversationViews,omitempty"`
	State              PublicState                       `json:"state"`
	Sequence           int64                             `json:"sequence"`
	Runtimes           []engine.RuntimeInfo              `json:"runtimes"`
	Streams            map[string]string                 `json:"streams"`
	StreamPositions    map[string]chat.StreamPosition    `json:"streamPositions,omitempty"`
	ViewingImageRunIDs []string                          `json:"viewingImageRunIds,omitempty"`
	RunProgress        map[string][]chat.ProgressStep    `json:"runProgress,omitempty"`
}

type ResolveApprovalInput struct {
	Digest   string `json:"digest" required:"true"`
	Decision string `json:"decision" required:"true"`
}

// Wire collections are always arrays. Normalize at the public seam so stored
// records and request-digest encoding retain their original nil semantics.
func publicList[T any](values []T) []T {
	if values == nil {
		return []T{}
	}
	return values
}

// PublicRun is the allowlist shared by snapshots, message sends and Work responses.
type PublicRun struct {
	Historical      bool                `json:"historical,omitempty"`
	Inputs          []state.RunInput    `json:"inputs,omitempty"`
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
	ID              string              `json:"id"`
	ConversationID  string              `json:"conversationId"`
	BotID           string              `json:"botId"`
	RequestID       string              `json:"requestId"`
	Digest          string              `json:"digest"`
	ParentID        string              `json:"parentId,omitempty"`
	TargetBotID     string              `json:"targetBotId,omitempty"`
	TargetBotIDs    []string            `json:"targetBotIds,omitempty"`
	Goal            string              `json:"goal"`
	Input           string              `json:"input"`
	Expected        string              `json:"expected,omitempty"`
	Workdir         string              `json:"workdir"`
	Engine          string              `json:"engine"`
	Model           string              `json:"model"`
	ReasoningEffort string              `json:"reasoningEffort,omitempty"`
	ServiceTier     string              `json:"serviceTier,omitempty"`
	Instructions    string              `json:"instructions"`
	Status          string              `json:"status"`
	Phase           string              `json:"phase"`
	Result          string              `json:"result"`
	Error           string              `json:"error,omitempty"`
	Files           []string            `json:"files"`
	NativeIDs       []string            `json:"nativeIds"`
	Created         string              `json:"created"`
	Updated         string              `json:"updated"`
}

func publicRun(run state.Run) PublicRun {
	return PublicRun{
		Historical:      run.Historical,
		Inputs:          run.Inputs,
		ApprovalMode:    run.ApprovalMode,
		AppRefs:         run.AppRefs,
		WorkItemID:      run.WorkItemID,
		Role:            run.Role,
		Source:          run.Source,
		RetryOf:         run.RetryOf,
		StartState:      run.StartState,
		AttemptEpoch:    run.AttemptEpoch,
		StartedAt:       run.StartedAt,
		FinishedAt:      run.FinishedAt,
		ActiveElapsedMS: run.ActiveElapsedMS,
		ReportError:     run.ReportError,
		Report:          run.Report,
		DeliveryID:      run.DeliveryID,
		ID:              run.ID,
		ConversationID:  run.ConversationID,
		BotID:           run.BotID,
		RequestID:       run.RequestID,
		Digest:          run.Digest,
		ParentID:        run.ParentID,
		TargetBotID:     run.TargetBotID,
		TargetBotIDs:    run.TargetBotIDs,
		Goal:            run.Goal,
		Input:           run.Input,
		Expected:        run.Expected,
		Workdir:         run.Workdir,
		Engine:          run.Engine,
		Model:           run.Model,
		ReasoningEffort: run.ReasoningEffort,
		ServiceTier:     run.ServiceTier,
		Instructions:    run.Instructions,
		Status:          run.Status,
		Phase:           run.Phase,
		Result:          run.Result,
		Error:           run.Error,
		Files:           publicList(run.Files),
		NativeIDs:       publicList(run.NativeIDs),
		Created:         run.Created,
		Updated:         run.Updated,
	}
}

func ProjectState(st state.State) PublicState {
	return projectStateAt(st, time.Now())
}

func projectStateAt(st state.State, now time.Time) PublicState {
	history := publicList(st.ChatMessages())
	return projectPage(st, now, history, history, nil)
}

func projectPage(st state.State, now time.Time, history, messages []chat.Message, keep map[string]bool) PublicState {
	messages = publicChatMessages(st, now, history, messages)
	var links []connectors.AppLinkStatus
	for _, l := range st.ConnectorLinks {
		if l.Status == "pending" {
			links = append(links, connectors.AppLinkStatus{ID: l.ID, AppID: l.AppID, Expires: l.Expires})
		}
	}
	connections := append([]connectors.Connection{}, st.Connections...)
	for i := range connections {
		connections[i].OwnerID = ""
		connections[i].RemoteID = ""
		connections[i].RemoteRevision = 0
		connections[i].RevokedLocally = false
		connections[i].RevocationConfirmed = false
	}
	intents := append([]connectors.ConnectorIntent{}, st.ConnectorIntents...)
	for i := range intents {
		intents[i].SealedPayload = ""
		intents[i].ApprovedBy = connectors.ApprovalActor{}
	}
	runs := []PublicRun{}
	for _, run := range st.Runs {
		if keep == nil || keep[run.ID] || !state.IsTerminal(run.Status) || run.RequestID == "introduction:"+run.BotID {
			runs = append(runs, publicRun(run))
			if keep != nil {
				keep[run.ID] = true
			}
		}
	}
	tools := st.Tools
	if keep != nil {
		tools = nil
		for _, t := range st.Tools {
			if keep[t.RunID] {
				tools = append(tools, t)
			}
		}
	}
	files := make([]workspace.File, len(st.Files))
	for i, stored := range st.Files {
		files[i] = stored.File
	}
	var assistantSettings *assistant.Settings
	if st.Assistant.BotID != "" {
		assistantSettings = &st.Assistant.Settings
	}
	var handoffBots map[string]bool
	if len(st.Sync.Handoffs) > 0 {
		handoffBots = make(map[string]bool)
		for _, record := range st.Sync.Handoffs {
			handoffBots[record.BotID] = true
		}
	}
	var restoredQueue *RestoredQueue
	if count := st.RestoredQueueCount(); st.EnvironmentHold == state.RestoreEnvironmentHold {
		restoredQueue = &RestoredQueue{RecoveryID: st.Sync.RecoveryID, Count: count}
	}
	var migrationBots map[string]state.MigrationSummary
	if st.Sync.PeerEnabled || len(st.Sync.MigrationOwners) > 0 {
		migrationBots = make(map[string]state.MigrationSummary, len(st.Bots))
		for _, bot := range st.Bots {
			if c := st.MainConversation(bot.ID); c != nil {
				migrationBots[bot.ID] = st.MigrationSummary(bot.ID, c.ID)
			}
		}
	}
	return PublicState{
		RestoredQueue: restoredQueue,
		Assistant:     assistantSettings,
		AppInstalls:   publicList(st.AppInstalls), AppLinks: links, Connections: connections, ConnectionGrants: publicList(st.ConnectionGrants), ConnectionRequests: publicList(st.ConnectionRequests), ConnectorIntents: intents, ConnectorReceipts: publicList(st.ConnectorReceipts),
		Routines: publicList(st.Routines), WorkItems: publicList(st.WorkItems), Deliveries: publicList(st.Deliveries), EnvironmentHold: st.EnvironmentHold, HandoffBots: handoffBots, MigrationBots: migrationBots,
		Bots: publicList(st.Bots), BotGroups: publicList(st.BotGroups), UngroupedIndex: st.UngroupedIndex, Conversations: publicList(st.Conversations), Messages: messages,
		Runs: runs, Approvals: publicList(st.Approvals), Tools: publicList(tools),
		Files: files, Settings: st.Settings,
	}
}

func publicChatMessages(st state.State, now time.Time, history, messages []chat.Message) []chat.Message {
	projected := false
	roles := chat.QuoteSourceRoles(history, messages)
	for i := range messages {
		if role := roles[messages[i].ID]; role != messages[i].QuoteSourceRole {
			if !projected {
				messages = slices.Clone(messages)
				projected = true
			}
			messages[i].QuoteSourceRole = role
		}
		if reminder := messages[i].Reminder; reminder != nil {
			r := *reminder
			r.Status = "inactive"
			if _, item := st.CurrentAssistantNotice(r.ID, now); item != nil {
				r.Status = string(item.Status)
				if w := st.WorkItem(item.WorkID); w != nil && w.RecoveryReviewID != "" {
					r.WorkNeedsReview = true
				}
			} else if item := st.Assistant.Item(r.ItemID); item != nil && item.Status != assistant.Notified {
				r.Status = string(item.Status)
				if item.Status == assistant.Snoozed {
					r.CheckAt = item.CheckAt.Format(time.RFC3339Nano)
				}
			}
			if evidence := st.AssistantEvidence(r.EvidenceMessageID); evidence == nil {
				r.EvidenceMessageID = ""
			} else if evidence.ConversationID != messages[i].ConversationID {
				r.EvidenceConversationID = evidence.ConversationID
			}
			if !projected {
				messages = slices.Clone(messages)
				projected = true
			}
			messages[i].Reminder = &r
		}
	}
	return dingtalk.ProjectChatMessages(messages, st.DingTalkReceipts, productcopy.Text(st.Settings.Locale(), "Group member"))
}

func (a *API) Snapshot() Snapshot {
	st, sequence, streams, positions, viewing, progress := a.execution.CaptureState()
	snap := Snapshot{Sequence: sequence, Runtimes: a.execution.RuntimeInfos(), Streams: streams,
		StreamPositions: positions, ViewingImageRunIDs: viewing, RunProgress: progress}
	return a.snapshots().projectSnapshot(st, snap, a.snapshotOwner(), time.Now())
}

func (a *API) snapshotOwner() string {
	if a.connections != nil {
		return a.connections.Account().Status().UserID
	}
	return ""
}

type snapshotHandler struct {
	execution snapshotReader
	owner     func() string
}

func (a *API) snapshots() snapshotHandler {
	h := snapshotHandler{execution: a.execution}
	if a.connections != nil {
		h.owner = a.snapshotOwner
	}
	return h
}

func (a snapshotHandler) serveSnapshot(w http.ResponseWriter, r *http.Request, instance string) {
	query := r.URL.Query()
	workspace := query.Get("view") == "workspace"
	capture := a.execution.CaptureStateView
	if workspace && query.Get("base") != "" {
		capture = a.execution.CaptureLiveView
	}
	st, sequence, streams, positions, viewing, progress := capture()
	snap := Snapshot{Sequence: sequence, Runtimes: a.execution.RuntimeInfos(), Streams: streams,
		StreamPositions: positions, ViewingImageRunIDs: viewing, RunProgress: progress}
	owner, now := "", time.Now()
	if a.owner != nil {
		owner = a.owner()
	}
	if workspace || len(streams)+len(positions)+len(viewing)+len(progress) == 0 {
		// Runtime detection, account switches and reminder expiry can change the
		// projection without a durable event. Keep these in the idle validator.
		var current []string
		for _, n := range st.Assistant.Notices {
			if _, item := st.CurrentAssistantNotice(n.ID, now); item != nil {
				current = append(current, n.ID)
			}
		}
		key, _ := json.Marshal([]any{instance, sequence, owner, snap.Runtimes, current})
		if workspace {
			if a.owner != nil {
				st.ConnectorLinks = slices.Clone(st.ConnectorLinks)
				st.KeepOwner(owner)
			}
			a.serveWorkspace(w, r, st, snap, instance, now, key)
			return
		}
		// The legacy snapshot includes clocks even between business events.
		for i := range st.Runs {
			if !state.IsTerminal(st.Runs[i].Status) {
				key = fmt.Appendf(key, "/%d", st.Runs[i].ActiveElapsedMS)
			}
		}
		tag := fmt.Sprintf(`"%x"`, sha256.Sum256(key))
		w.Header().Set("ETag", tag)
		w.Header().Set("Cache-Control", "no-store")
		if r.Header.Get("If-None-Match") == tag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	jsonResponse(w, http.StatusOK, a.projectSnapshot(st, snap, owner, now))
}

func (a snapshotHandler) projectSnapshot(st state.State, snap Snapshot, owner string, now time.Time) Snapshot {
	if a.owner != nil {
		// KeepOwner filters ConnectorLinks in place. Detach that slice first.
		st.ConnectorLinks = slices.Clone(st.ConnectorLinks)
		st.KeepOwner(owner)
	}
	snap.State = projectStateAt(st, now)
	snap.ConversationViews = st.ConversationViews()
	insertPositions(&snap)
	return snap
}
func insertPositions(snap *Snapshot) {
	for _, r := range snap.State.Runs {
		if position, ok := snap.StreamPositions[r.ID]; ok {
			if i := chat.ReplyInsertIndex(snap.State.Messages, r.ConversationID, position.Created); i < len(snap.State.Messages) {
				position.BeforeMessageID = snap.State.Messages[i].ID
				snap.StreamPositions[r.ID] = position
			}
		}
	}
}
