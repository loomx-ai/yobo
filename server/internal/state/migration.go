package state

import (
	"errors"
	"maps"
	"reflect"
	"slices"
	"time"

	"yobo/server/internal/bots"
	"yobo/server/internal/chat"
	"yobo/server/internal/work"
)

var (
	ErrMigrationBusy   = errors.New("migration_busy")
	ErrMigrationLocked = errors.New("migration_read_only")
	ErrMigrationModel  = errors.New("migration_model_unavailable")
)

type MigrationAddress struct {
	Environment  string `json:"environmentId"`
	Conversation string `json:"conversationId"`
	Bot          string `json:"botId"`
}

type MigrationOwner struct {
	Identity    string              `json:"identity"`
	Version     uint64              `json:"version"`
	Address     MigrationAddress    `json:"address"`
	Phase       string              `json:"phase"`
	MigrationID string              `json:"migrationId,omitempty"`
	Proof       string              `json:"proof,omitempty"`
	DingTalk    []MigrationDingTalk `json:"dingTalk,omitempty" public:"-"`
}

type MigrationSummary struct {
	Owner    MigrationOwner `json:"owner"`
	Blocker  string         `json:"blocker,omitempty"`
	Routines int            `json:"routines"`
}

func (st *State) MigrationSummary(bot, conversation string) MigrationSummary {
	o := st.MigrationOwner(bot, conversation)
	o.DingTalk = nil
	out := MigrationSummary{Owner: o, Routines: st.MigrationRoutineCount(bot)}
	if err := st.MigrationBlocker(bot); err != nil {
		out.Blocker = err.Error()
	}
	return out
}

type MigrationDingTalk struct {
	Account  string `json:"accountId"`
	ClientID string `json:"clientId"`
}

type MigrationRuntime struct {
	Engine     string `json:"engine"`
	Model      string `json:"model,omitempty"`
	SetDefault bool   `json:"setDefault,omitempty"`
}

type Migration struct {
	ID              string            `json:"id"`
	Identity        string            `json:"identity"`
	Version         uint64            `json:"version"`
	Source          MigrationAddress  `json:"source"`
	Target          MigrationAddress  `json:"target"`
	Group           string            `json:"group"`
	SourceGrant     string            `json:"sourceGrant"`
	TargetGrant     string            `json:"targetGrant"`
	SourceEpoch     string            `json:"sourceEpoch"`
	TargetEpoch     string            `json:"targetEpoch"`
	PriorProof      string            `json:"priorProof,omitempty"`
	Phase           string            `json:"phase"`
	Checksum        string            `json:"checksum,omitempty"`
	Size            int64             `json:"size,omitempty"`
	Prepared        string            `json:"prepared,omitempty"`
	Decision        string            `json:"decision,omitempty"`
	Error           string            `json:"error,omitempty"`
	Updated         int64             `json:"updated"`
	DingTalk        MigrationDingTalk `json:"dingTalk,omitzero"`
	Online          string            `json:"online,omitempty" public:"-"`
	BotGroup        bots.BotGroup     `json:"botGroup,omitzero"`
	DingTalkHistory bool              `json:"dingTalkHistory,omitempty"`
	Runtime         *MigrationRuntime `json:"runtime,omitempty"`
}

func (st *State) MigrationOwner(bot, conversation string) MigrationOwner {
	if owner, ok := st.Sync.MigrationOwners[bot]; ok {
		return owner
	}
	return MigrationOwner{Identity: st.Sync.EnvironmentID + "/" + conversation, Address: MigrationAddress{
		Environment: st.Sync.EnvironmentID, Conversation: conversation, Bot: bot,
	}, Phase: "active"}
}

func (st *State) SetMigrationOwner(bot string, owner MigrationOwner) {
	if st.Sync.MigrationOwners == nil {
		st.Sync.MigrationOwners = map[string]MigrationOwner{}
	}
	st.Sync.MigrationOwners[bot] = owner
}

func (st *State) SaveMigration(m Migration) {
	if st.Sync.Migrations == nil {
		st.Sync.Migrations = map[string]Migration{}
	}
	m.Updated = time.Now().Unix()
	st.Sync.Migrations[m.ID] = m
}

func (st *State) MigrationLocked(bot string) bool {
	owner, ok := st.Sync.MigrationOwners[bot]
	return ok && owner.Phase != "active"
}

func (st *State) HasRetiredConversation(bot string) bool {
	owner, ok := st.Sync.MigrationOwners[bot]
	return ok && owner.Phase == "retired"
}

func (st *State) MigrationRoutineCount(bot string) int {
	count := 0
	for _, r := range st.Routines {
		if r.BotID == bot && !r.Deleted {
			count++
		}
	}
	return count
}

func MigrationRunRelated(r Run, bot string) bool {
	return r.BotID == bot || r.TargetBotID == bot || slices.Contains(r.TargetBotIDs, bot)
}

func (st *State) MigrationRelatedRuns(bot string) map[string]bool {
	related := map[string]bool{}
	children := map[string][]string{}
	var pending []string
	for _, r := range st.Runs {
		if MigrationRunRelated(r, bot) {
			pending = append(pending, r.ID)
		}
		if r.ParentID != "" {
			children[r.ParentID] = append(children[r.ParentID], r.ID)
		}
	}
	for len(pending) > 0 {
		id := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if !related[id] {
			related[id] = true
			pending = append(pending, children[id]...)
		}
	}
	return related
}

func (st *State) MigrationBlocker(bot string) error {
	b := st.Bot(bot)
	if b == nil || bot == st.Assistant.BotID || b.Role == "housekeeper" || st.MainConversation(bot) == nil {
		return errors.New("migration_unavailable")
	}
	if st.MigrationLocked(bot) || st.EnvironmentHold != "" {
		return ErrMigrationLocked
	}
	if st.migratedDingTalkAwaitingOnline(st.Sync.MigrationOwners[bot]) {
		return ErrMigrationBusy
	}
	robot, err := st.MigrationDingTalk(bot)
	if err != nil {
		return err
	}
	channelReceipts := map[string]bool{}
	if robot.Account != "" {
		for _, receipt := range st.DingTalkReceipts {
			if receipt.Account == robot.Account {
				channelReceipts[receipt.ID] = true
			}
		}
	}
	related := st.MigrationRelatedRuns(bot)
	for _, r := range st.Runs {
		if !IsTerminal(r.Status) && (related[r.ID] || channelReceipts[r.DingTalkReceipt] || channelReceipts[r.DingTalkNotify]) {
			return ErrMigrationBusy
		}
	}
	for _, w := range st.WorkItems {
		if (w.BotID == bot || related[w.ActiveRunID]) && (!IsTerminal(w.Status) || w.ConnectorPending != "" || w.RecoveryReviewID != "") {
			return ErrMigrationBusy
		}
	}
	for _, a := range st.Approvals {
		if related[a.RunID] && (a.Status == "pending" || a.Status == "deferred") {
			return ErrMigrationBusy
		}
	}
	for _, c := range st.ConnectionRequests {
		if (c.BotID == bot || related[c.OriginRunID]) && c.Status == "pending" {
			return ErrMigrationBusy
		}
	}
	for _, c := range st.ConnectorIntents {
		if (c.BotID == bot || related[c.OriginRunID]) && slices.Contains([]string{"pending", "approved", "deferred", "dispatching", "unknown"}, c.Status) && !c.RecoveryReviewClosed {
			return ErrMigrationBusy
		}
	}
	for _, msg := range st.Messages {
		if msg.Question == nil || msg.Question.Answer != "" || msg.Question.Resolution != "" {
			continue
		}
		if c := st.Conversation(msg.ConversationID); c != nil && c.BotID == bot {
			return ErrMigrationBusy
		}
	}
	for _, u := range st.Sync.Uploads {
		if c := st.Conversation(u.Conversation); c != nil && c.BotID == bot && u.FileID == "" && u.Expires > time.Now().Unix() {
			return ErrMigrationBusy
		}
	}
	for _, d := range st.Deliveries {
		if c := st.Conversation(d.Destination); c != nil && c.BotID == bot && (d.Held || d.State == "pending" || d.State == "dispatching" || d.State == "unknown") {
			return ErrMigrationBusy
		}
	}
	for _, d := range st.DingTalkOutbox {
		// An unknown outcome stays in the source history and cannot be resent.
		if d.State != "pending" && d.State != "sending" {
			continue
		}
		for _, p := range st.DingTalkReceipts {
			if p.ID == d.Receipt && (p.Bot == bot || robot.Account != "" && p.Account == robot.Account) {
				return ErrMigrationBusy
			}
		}
	}
	return nil
}

// Check every normal write at the point where it can still roll back, including
// writes by other Bots that would start a delegation to a frozen Bot.
func (st *State) guardMigrationWrites(next *State) error {
	for bot, owner := range st.Sync.MigrationOwners {
		if owner.Phase != "active" && !reflect.DeepEqual(st.migrationWriteScope(bot), next.migrationWriteScope(bot)) {
			return ErrMigrationLocked
		}
		if id := st.Sync.Migrations[owner.MigrationID].DingTalk.Account; owner.Phase == "frozen" && id != "" {
			if !reflect.DeepEqual(st.migrationDingTalkScope(id), next.migrationDingTalkScope(id)) {
				return ErrMigrationLocked
			}
		}
	}
	if len(st.Sync.MigrationOwners) == 0 {
		return nil
	}
	historicalWork := map[string]work.WorkItem{}
	for _, w := range st.WorkItems {
		if w.Historical {
			historicalWork[w.ID] = w
		}
	}
	historicalRuns := map[string]Run{}
	for _, r := range st.Runs {
		if r.Historical {
			historicalRuns[r.ID] = r
		}
	}
	seenWork := 0
	for _, w := range next.WorkItems {
		if historical, ok := historicalWork[w.ID]; ok {
			if !reflect.DeepEqual(historical, w) {
				return ErrMigrationLocked
			}
			seenWork++
		}
	}
	seenRuns := 0
	for _, r := range next.Runs {
		if historical, ok := historicalRuns[r.ID]; ok {
			if !reflect.DeepEqual(historical, r) {
				return ErrMigrationLocked
			}
			seenRuns++
		}
		if !r.Historical {
			if _, ok := historicalWork[r.WorkItemID]; ok {
				return ErrMigrationLocked
			}
			if _, ok := historicalRuns[r.RetryOf]; ok {
				return ErrMigrationLocked
			}
		}
	}
	if seenRuns != len(historicalRuns) || seenWork != len(historicalWork) {
		return ErrMigrationLocked
	}
	historicalMessages := map[string]chat.Message{}
	for _, m := range st.Messages {
		if m.Historical {
			historicalMessages[m.ID] = m
		}
	}
	for _, m := range next.Messages {
		if historical, ok := historicalMessages[m.ID]; ok {
			historical.Unread = m.Unread
			if !reflect.DeepEqual(historical, m) {
				return ErrMigrationLocked
			}
			delete(historicalMessages, m.ID)
		}
	}
	if len(historicalMessages) != 0 {
		return ErrMigrationLocked
	}
	return nil
}

func (st *State) migrationWriteScope(bot string) []any {
	conversations, routines, work, receipts := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	runs := st.MigrationRelatedRuns(bot)
	scope := []any{st.Bot(bot)}
	for _, c := range st.Conversations {
		if c.BotID == bot {
			conversations[c.ID] = true
			scope = append(scope, c)
		}
	}
	for _, r := range st.Runs {
		if runs[r.ID] || conversations[r.ConversationID] {
			runs[r.ID] = true
			scope = append(scope, r)
		}
	}
	for _, r := range st.Routines {
		if r.BotID == bot {
			routines[r.ID] = true
			scope = append(scope, r)
		}
	}
	for _, w := range st.WorkItems {
		if w.BotID == bot || runs[w.ActiveRunID] {
			work[w.ID] = true
			scope = append(scope, w)
		}
	}
	for _, m := range st.Messages {
		if conversations[m.ConversationID] {
			scope = append(scope, m)
		}
	}
	for _, f := range st.Files {
		if conversations[f.ConversationID] {
			scope = append(scope, f)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(st.Sync.Handoffs)) {
		if h := st.Sync.Handoffs[id]; h.BotID == bot {
			scope = append(scope, h)
		}
	}
	for _, o := range st.Occurrences {
		if routines[o.RoutineID] {
			scope = append(scope, o)
		}
	}
	for _, a := range st.Approvals {
		if runs[a.RunID] {
			scope = append(scope, a)
		}
	}
	for _, c := range st.ConnectionRequests {
		if c.BotID == bot || runs[c.OriginRunID] {
			scope = append(scope, c)
		}
	}
	for _, c := range st.ConnectorIntents {
		if c.BotID == bot || runs[c.OriginRunID] {
			scope = append(scope, c)
		}
	}
	for _, d := range st.Deliveries {
		if conversations[d.Destination] || work[d.WorkItemID] {
			scope = append(scope, d)
		}
	}
	for _, p := range st.DingTalkReceipts {
		if p.Bot == bot {
			receipts[p.ID] = true
			scope = append(scope, p)
		}
	}
	for _, d := range st.DingTalkOutbox {
		if receipts[d.Receipt] {
			scope = append(scope, d)
		}
	}
	uploads := map[string]SyncUpload{}
	for id, u := range st.Sync.Uploads {
		if conversations[u.Conversation] && u.FileID == "" && u.Expires > time.Now().Unix() {
			uploads[id] = u
		}
	}
	return append(scope, uploads, st.migrationBindings(bot, routines))
}

func (st *State) migrationBindings(bot string, routines map[string]bool) map[string][]string {
	bindings := map[string][]string{}
	for _, a := range st.DingTalkAccounts {
		if a.Disabled {
			continue
		}
		if a.DefaultBot == bot {
			bindings[a.ID] = append(bindings[a.ID], "default")
		}
		for _, rule := range a.Rules {
			if !rule.Disabled && rule.Bot == bot {
				bindings[a.ID] = append(bindings[a.ID], "rule")
			}
		}
		for _, id := range a.NotifyRoutines {
			if routines[id] {
				bindings[a.ID] = append(bindings[a.ID], id, a.NotifyReceipt)
			}
		}
	}
	return bindings
}

func (st *State) restoreMigrationWatermark(watermark map[string]MigrationOwner) {
	if len(watermark) == 0 {
		return
	}
	st.Sync.MigrationOwners = maps.Clone(st.Sync.MigrationOwners)
	for bot, floor := range watermark {
		// A restored database is a different data epoch. Even a matching version
		// must be reviewed before it can own execution again.
		floor.Phase = "recovery"
		st.SetMigrationOwner(bot, floor)
	}
}
