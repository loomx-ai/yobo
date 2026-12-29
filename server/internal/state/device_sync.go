package state

import (
	"errors"
	"slices"
	"time"
)

const RestoreEnvironmentHold = "The database was restored. Check previous executions before resuming."

const (
	SyncView          = "view"
	SyncSend          = "send"
	SyncApprove       = "approve"
	SyncConfigure     = "configure"
	SyncManageBot     = "manage_bot_permissions"
	SyncFiles         = "files"
	SyncCreate        = "create_bot"
	SyncDeleteBot     = "delete_bot"
	SyncRenameGroup   = "rename_bot_group"
	SyncManageDevices = "manage_devices"
)

var (
	ErrSyncForbidden         = errors.New("access_revoked")
	ErrSyncEpoch             = errors.New("data_epoch_changed")
	ErrSyncConflict          = errors.New("command_conflict")
	ErrSyncContext           = errors.New("execution_context_changed")
	ErrHandoffRecoveryReview = errors.New("handoff_result_needs_review")
)

type SyncState struct {
	MigrationOwners      map[string]MigrationOwner     `json:"migrationOwners,omitempty"`
	Migrations           map[string]Migration          `json:"migrations,omitempty"`
	MigrationAliases     map[string]map[string]string  `json:"migrationAliases,omitempty"`
	References           map[string]SyncReference      `json:"references,omitempty"`
	PushReceipts         map[string]int64              `json:"pushReceipts,omitempty"`
	LANAddress           string                        `json:"lanAddress,omitempty"`
	LANName              string                        `json:"lanName,omitempty"`
	LANInterface         string                        `json:"lanInterface,omitempty"`
	LANPort              int                           `json:"lanPort,omitempty"`
	EnvironmentID        string                        `json:"environmentId"`
	DataEpoch            string                        `json:"dataEpoch"`
	WorkspaceKey         string                        `json:"workspaceKey"`
	HostPublicKey        string                        `json:"hostPublicKey,omitempty"`
	PeerEnabled          bool                          `json:"peerEnabled,omitempty"`
	PeerGroupID          string                        `json:"peerGroupId,omitempty"`
	PeerName             string                        `json:"peerName,omitempty"`
	PeerNames            map[string]string             `json:"peerNames,omitempty"`
	PeerRoutes           map[string]string             `json:"peerRoutes,omitempty"`
	Uploads              map[string]SyncUpload         `json:"uploads,omitempty"`
	ShareEpoch           string                        `json:"shareEpoch"`
	OwnerSubject         string                        `json:"ownerSubject,omitempty"`
	OwnerSession         string                        `json:"ownerSession,omitempty"`
	Name                 string                        `json:"name,omitempty"`
	Enabled              bool                          `json:"enabled"`
	SharedBots           []string                      `json:"sharedBots,omitempty"`
	AuthorizationVersion uint64                        `json:"authorizationVersion"`
	DeviceReapproval     *SyncDeviceReapproval         `json:"deviceReapproval,omitempty"`
	Devices              map[string]SyncDevice         `json:"devices,omitempty"`
	Receipts             map[string]SyncReceipt        `json:"receipts,omitempty"`
	BotConfigRevisions   map[string]BotConfigRevisions `json:"botConfigRevisions,omitempty"`
	ExecutionRevisions   map[string]uint64             `json:"executionRevisions,omitempty"`
	Handoffs             map[string]SyncHandoff        `json:"handoffs,omitempty"`
	MessagePositions     map[string]string             `json:"messagePositions,omitempty"`
	RecoveryID           string                        `json:"recoveryId,omitempty"`
	RelayRetirements     []SyncRelayRetirement         `json:"relayRetirements,omitempty"`
}

type SyncRelayRetirement struct {
	Epoch    string `json:"epoch"`
	QueuedAt int64  `json:"queuedAt"`
}

// SyncDeviceReapproval keeps only the proof identity of devices that had a
// live grant before a verified restore. It cannot grant access to any scope.
type SyncDeviceReapproval struct {
	OwnerSubject string                         `json:"ownerSubject,omitempty"`
	OwnerSession string                         `json:"ownerSession,omitempty"`
	Devices      map[string]SyncReapprovalProof `json:"devices"`
}

type SyncReapprovalProof struct {
	PublicKey string `json:"publicKey"`
	Origin    string `json:"origin"`
	Subject   string `json:"subject,omitempty"`
	Session   string `json:"session,omitempty"`
}

func (s *SyncState) ReapprovalProof(id string) (SyncReapprovalProof, bool) {
	proofs := s.DeviceReapproval
	if !s.Enabled || proofs == nil || proofs.OwnerSubject != s.OwnerSubject || proofs.OwnerSession != s.OwnerSession {
		return SyncReapprovalProof{}, false
	}
	proof, ok := proofs.Devices[id]
	return proof, ok
}

func (s *SyncState) ForgetDeviceReapproval(id string) {
	if s.DeviceReapproval == nil {
		return
	}
	delete(s.DeviceReapproval.Devices, id)
	if len(s.DeviceReapproval.Devices) == 0 {
		s.DeviceReapproval = nil
	}
}

func restoreDeviceReapproval(origin *State) *SyncDeviceReapproval {
	if origin == nil || !origin.Sync.Enabled {
		return nil
	}
	s := &origin.Sync
	proofs := make(map[string]SyncReapprovalProof, len(s.Devices))
	for id := range s.Devices {
		d, active := s.Device(id)
		if active && (d.Subject == "" || d.Subject == s.OwnerSubject) {
			proofs[id] = SyncReapprovalProof{d.PublicKey, d.Origin, d.Subject, d.Session}
		}
	}
	if len(proofs) == 0 {
		return nil
	}
	return &SyncDeviceReapproval{s.OwnerSubject, s.OwnerSession, proofs}
}

type SyncDevice struct {
	AuthorizationVersion uint64              `json:"authorizationVersion,omitempty"`
	ApprovedAt           string              `json:"approvedAt,omitempty"`
	ID                   string              `json:"id"`
	Name                 string              `json:"name"`
	PublicKey            string              `json:"publicKey"`
	Origin               string              `json:"origin"`
	Subject              string              `json:"subject,omitempty"`
	Session              string              `json:"session,omitempty"`
	PeerGroup            string              `json:"peerGroup,omitempty"`
	PeerEnvironment      string              `json:"peerEnvironment,omitempty"`
	ShareEpoch           string              `json:"shareEpoch"`
	Pending              bool                `json:"pending"`
	Environment          []string            `json:"environmentPermissions,omitempty"`
	Bots                 map[string][]string `json:"bots,omitempty"`
}

// AllowsBot applies the same share boundary to device APIs and to context
// supplied to a Router acting on behalf of a device.
func (st *State) AllowsBot(d SyncDevice, bot, permission string) bool {
	return bot != "" && st.Bot(bot) != nil && (d.PeerGroup != "" || slices.Contains(st.Sync.SharedBots, bot)) &&
		d.Has(bot, SyncView) && d.Has(bot, permission)
}

func (d SyncDevice) Has(botID, permission string) bool {
	if d.Pending {
		return false
	}
	return slices.Contains(d.Permissions(botID), permission)
}

func (d SyncDevice) Permissions(botID string) []string {
	if botID == "" {
		if d.PeerGroup != "" {
			return append(slices.Clone(d.Environment), SyncDeleteBot, SyncRenameGroup)
		}
		return d.Environment
	}
	if d.PeerGroup != "" {
		return []string{SyncView, SyncSend, SyncApprove, SyncConfigure, SyncFiles}
	}
	return d.Bots[botID]
}

type SyncReceipt struct {
	CommandID       string `json:"commandId"`
	Digest          string `json:"digest,omitempty"`
	OriginDeviceID  string `json:"originDeviceId,omitempty"`
	BotID           string `json:"botId"`
	ConversationID  string `json:"conversationId,omitempty"`
	MessageID       string `json:"messageId,omitempty"`
	RunID           string `json:"runId,omitempty"`
	StartedRun      bool   `json:"startedRun,omitempty"`
	InputID         string `json:"inputId,omitempty"`
	WorkID          string `json:"workId,omitempty"`
	CommittedCursor int64  `json:"committedCursor"`
	Cancelled       bool   `json:"cancelled,omitempty"`
	DeviceID        string `json:"deviceId,omitempty"`
	GroupID         string `json:"groupId,omitempty"`
	BotDeleted      bool   `json:"botDeleted,omitempty"`
}

type SyncHandoff struct {
	ID                 string                `json:"id"`
	BotID              string                `json:"botId"`
	SourceEnvironment  string                `json:"sourceEnvironment"`
	SourceConversation string                `json:"sourceConversation"`
	Context            string                `json:"context"`
	Files              []string              `json:"files,omitempty"`
	Started            *SyncReceipt          `json:"started,omitempty"`
	StartedBy          string                `json:"startedBy,omitempty"`
	RecoveryReviewID   string                `json:"recoveryReviewId,omitempty"`
	Reference          *SyncReference        `json:"reference,omitempty"`
	RemoteWorkspace    *SyncHandoffWorkspace `json:"remoteWorkspace,omitempty"`
}

func (h SyncHandoff) CheckRecoveryReview(reviewedID string) error {
	if h.RecoveryReviewID != reviewedID {
		return ErrHandoffRecoveryReview
	}
	return nil
}

type SyncHandoffWorkspace struct {
	Path     string `json:"path"`
	Identity string `json:"identity"`
	Epoch    string `json:"epoch"`
	Ref      string `json:"ref"`
}

type SyncReference struct {
	ID                string `json:"id"`
	SourceEnvironment string `json:"sourceEnvironmentId"`
	SourceKey         string `json:"sourceKey"`
	SourceRoute       string `json:"sourceRoute"`
	SourceCA          string `json:"sourceCertificate,omitempty"`
	Conversation      string `json:"conversationId"`
	TargetEnvironment string `json:"targetEnvironmentId"`
	TargetKey         string `json:"targetKey"`
	TargetDataEpoch   string `json:"targetDataEpoch,omitempty"`
	ShareEpoch        string `json:"shareEpoch"`
	DataEpoch         string `json:"dataEpoch"`
	From              string `json:"from,omitempty"`
	Before            string `json:"before,omitempty"`
	IncludeNew        bool   `json:"includeNew,omitempty"`
	ThroughSequence   int64  `json:"throughSequence,omitempty"`
	Files             bool   `json:"files,omitempty"`
	Expires           int64  `json:"expiresAt"`
}

type HandoffAlreadyStarted struct{ Receipt SyncReceipt }

func (*HandoffAlreadyStarted) Error() string { return "handoff_already_started" }

type SyncTransaction struct {
	Before         func(*State) (bool, error)
	After          func(*State, SyncReceipt) error
	HandoffWorkdir func(*State) (string, error)
}

type SyncUpload struct {
	ID            string `json:"id"`
	Device        string `json:"device"`
	Conversation  string `json:"conversation"`
	Epoch         string `json:"epoch"`
	ShareEpoch    string `json:"shareEpoch"`
	Authorization uint64 `json:"authorization"`
	Name          string `json:"name"`
	Checksum      string `json:"checksum"`
	Size          int64  `json:"size"`
	Expires       int64  `json:"expires"`
	ImportRequest string `json:"importRequestId,omitempty"` // Legacy staged import, rejected by normal upload endpoints.
	FileID        string `json:"fileId,omitempty"`
}

func (tx *SyncTransaction) Wrap(receipt SyncReceipt, apply func(*State) error) func(*State) error {
	if tx == nil {
		return apply
	}
	return func(st *State) error {
		proceed, err := tx.Before(st)
		if err != nil || !proceed {
			return err
		}
		if err := apply(st); err != nil {
			return err
		}
		return tx.After(st, receipt)
	}
}

func (s SyncState) relayEpoch() string {
	if s.Enabled && s.OwnerSubject != "" && s.HostPublicKey != "" {
		return s.ShareEpoch
	}
	return ""
}

func (s *SyncState) queueRelayRetirement(epoch string, queuedAt int64) {
	if epoch == "" {
		return
	}
	for i, retirement := range s.RelayRetirements {
		if retirement.Epoch == epoch {
			s.RelayRetirements[i].QueuedAt = min(retirement.QueuedAt, queuedAt)
			return
		}
	}
	s.RelayRetirements = append(s.RelayRetirements, SyncRelayRetirement{Epoch: epoch, QueuedAt: queuedAt})
}

func (s *SyncState) CloseSharing() {
	s.queueRelayRetirement(s.relayEpoch(), time.Now().Unix())
	s.Enabled = false
	s.OwnerSubject, s.OwnerSession = "", ""
	s.ShareEpoch = ID()
	s.SharedBots = nil
	for id, device := range s.Devices {
		if device.PeerGroup == "" {
			delete(s.Devices, id)
		}
	}
	s.DeviceReapproval = nil
	s.References = nil
	s.PushReceipts = nil
	s.AuthorizationVersion++
}

// Device authorization fences the data plane. AuthorizationVersion on SyncState
// also orders changes to the shared device directory.
func (s *SyncState) SetDeviceGrant(d SyncDevice) {
	s.AuthorizationVersion++
	d.AuthorizationVersion = s.AuthorizationVersion
	s.Devices[d.ID] = d
	s.ForgetDeviceReapproval(d.ID)
}

func (s *SyncState) RemoveSharedBot(id string) {
	if !slices.Contains(s.SharedBots, id) {
		return
	}
	s.SharedBots = slices.DeleteFunc(s.SharedBots, func(bot string) bool { return bot == id })
	s.AuthorizationVersion++
	for key, d := range s.Devices {
		if _, ok := d.Bots[id]; ok {
			delete(d.Bots, id)
			d.AuthorizationVersion = s.AuthorizationVersion
			s.Devices[key] = d
		}
	}
}

func (s *SyncState) historyAuthorization(deviceID string) uint64 {
	d, ok := s.Device(deviceID)
	if !ok {
		return 0
	}
	return d.AuthorizationVersion
}

func (s *SyncState) Device(id string) (SyncDevice, bool) {
	d, ok := s.Devices[id]
	if d.PeerGroup != "" {
		return d, ok && s.PeerEnabled && d.PeerGroup == s.PeerGroupID && !d.Pending
	}
	return d, ok && s.Enabled && !d.Pending && d.ShareEpoch == s.ShareEpoch
}

func (s *SyncState) Revision(id string) uint64 {
	return s.ExecutionRevisions[id] + 1
}

type BotConfigRevisions struct {
	Execution    uint64 `json:"execution,omitempty"`
	Instructions uint64 `json:"instructions,omitempty"`
}

func (s *SyncState) BotConfigRevision(id string) BotConfigRevisions {
	revision := s.BotConfigRevisions[id]
	revision.Execution = max(revision.Execution, 1)
	revision.Instructions = max(revision.Instructions, 1)
	return revision
}

func updateExecutionRevisions(previous, next *State) {
	changed := map[string]bool{}
	if previous.Settings.Workdir != next.Settings.Workdir {
		for _, c := range next.Conversations {
			changed[c.ID] = true
		}
	}
	botChanged := map[string]bool{}
	for _, b := range next.Bots {
		if old := previous.Bot(b.ID); old != nil {
			executionChanged := old.Engine != b.Engine || old.Model != b.Model || old.ApprovalMode != b.ApprovalMode ||
				old.ReasoningEffort != b.ReasoningEffort || old.ServiceTier != b.ServiceTier
			instructionsChanged := old.Instructions != b.Instructions
			if !executionChanged && !instructionsChanged {
				continue
			}
			botChanged[b.ID] = true
			revision := previous.Sync.BotConfigRevision(b.ID)
			if executionChanged {
				revision.Execution++
			}
			if instructionsChanged {
				revision.Instructions++
			}
			if next.Sync.BotConfigRevisions == nil {
				next.Sync.BotConfigRevisions = map[string]BotConfigRevisions{}
			}
			next.Sync.BotConfigRevisions[b.ID] = revision
		}
	}
	directories := map[string]string{}
	for _, c := range previous.Conversations {
		directories[c.ID] = c.Workdir
	}
	for _, c := range next.Conversations {
		if botChanged[c.BotID] || directories[c.ID] != c.Workdir {
			changed[c.ID] = true
		}
	}
	runs := make(map[string]Run, len(previous.Runs))
	for _, r := range previous.Runs {
		runs[r.ID] = r
	}
	for _, r := range next.Runs {
		if old, exists := runs[r.ID]; !exists || old.AttemptEpoch != r.AttemptEpoch ||
			old.Workdir != r.Workdir || IsTerminal(old.Status) != IsTerminal(r.Status) {
			changed[r.ConversationID] = true
		}
	}
	if len(changed) > 0 && next.Sync.ExecutionRevisions == nil {
		next.Sync.ExecutionRevisions = map[string]uint64{}
	}
	for id := range changed {
		next.Sync.ExecutionRevisions[id]++
	}
}

func (st *State) BeginSyncRecovery(id string) {
	st.beginSyncRecovery(id, nil, 0)
}

func (st *State) beginSyncRecovery(id string, origin *State, verifiedThrough int64) {
	verifiedRuns := provenLocalQueue(st, origin, verifiedThrough)
	st.Sync.DataEpoch = id
	st.Sync.RecoveryID = id
	st.Sync.CloseSharing()
	st.Sync.DeviceReapproval = restoreDeviceReapproval(origin)
	st.Sync.Receipts = nil
	st.Sync.Uploads = nil
	for handoffID, handoff := range st.Sync.Handoffs {
		if handoff.Reference != nil {
			delete(st.Sync.Handoffs, handoffID)
			continue
		}
		// Committed copies and their Work links belong to the restored history.
		if handoff.Started == nil && !provenUnstartedHandoff(origin, handoff) {
			handoff.RecoveryReviewID = id
		}
		handoff.RemoteWorkspace = nil
		st.Sync.Handoffs[handoffID] = handoff
	}
	st.Sync.WorkspaceKey = ID() + ID()
	st.EnvironmentHold = RestoreEnvironmentHold
	for i := range st.Runs {
		r := &st.Runs[i]
		if IsTerminal(r.Status) {
			continue
		}
		if sequence, ok := verifiedRuns[r.ID]; ok {
			r.RecoveryDispatch = &RunRecoveryDispatch{DataEpoch: id, VerifiedThrough: sequence}
			continue
		}
		r.RecoveryDispatch = nil
		r.StartState = "intent_saved"
	}
	for i := range st.Routines {
		r := &st.Routines[i]
		if r.Enabled && !r.Deleted {
			if r.HoldReason == "" {
				r.HoldReason, r.RecheckDependencies = st.EnvironmentHold, false
			}
			r.StateVersion++
		}
	}
	for i := range st.Deliveries {
		if st.Deliveries[i].State == "pending" {
			st.Deliveries[i].State = "unknown"
		}
	}
	for i := range st.DingTalkOutbox {
		// Keep delivery history and quarantine records with uncertain effects.
		switch st.DingTalkOutbox[i].State {
		case "pending", "sending", "failed":
			st.DingTalkOutbox[i].State = "unknown"
		}
	}
	for i := range st.Assistant.Notices {
		n := &st.Assistant.Notices[i]
		if n.System == "pending" || n.System == "claimed" {
			n.System = "unknown"
		}
	}
	st.Assistant.SyncEnabled = false
	st.Assistant.LeaseUntil = time.Time{}
	for i := range st.ConnectorIntents {
		in := &st.ConnectorIntents[i]
		switch in.Status {
		case "approved", "awaiting_approval", "deferred", "dispatching":
			in.Status = "unknown"
		}
		if in.Status == "unknown" {
			in.RecoveryReviewID = id
		}
	}
}

func (s *Store) SyncRecoveryPending() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checkpointErr != nil || s.state.Sync.RecoveryID != "" && s.state.EnvironmentHold != ""
}
