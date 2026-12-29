package migration

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"yobo/server/internal/bots"
	"yobo/server/internal/chat"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/productcopy"
	"yobo/server/internal/routines"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
	"yobo/server/internal/workspace"
)

const MaxBytes = 4 << 30
const MaxManifest = 64 << 20
const ChunkBytes = 1 << 20

type Bundle struct {
	Bot             bots.Bot
	Conversation    chat.Conversation
	Messages        []chat.Message
	Runs            []state.Run
	Work            []work.WorkItem
	Deliveries      []work.Delivery
	Routines        []routines.Routine
	Occurrences     []routines.RoutineOccurrence
	Files           []state.StoredFile
	Handoffs        []state.SyncHandoff
	Aliases         map[string]string
	DingTalk        *dingtalk.Account              `json:"dingTalk,omitempty"`
	DingTalkChats   []chat.Conversation            `json:"dingTalkChats,omitempty"`
	DingTalkHistory []dingtalk.ConversationHistory `json:"dingTalkHistory,omitempty"`
}

func MappedID(migration, kind, id string) string {
	sum := sha256.Sum256([]byte(migration + "/" + kind + "/" + id))
	return hex.EncodeToString(sum[:16])
}

func migrationFileRefs(ids []string, resolve func(string, string) string) []string {
	var out []string
	for _, id := range ids {
		if mapped := resolve("file", id); mapped != "" {
			out = append(out, mapped)
		}
	}
	return out
}

func Build(st *state.State, m state.Migration, defaultWorkspace string) (Bundle, []state.StoredFile, error) {
	c, b := st.Conversation(m.Source.Conversation), st.Bot(m.Source.Bot)
	if c == nil || b == nil || c.BotID != b.ID || c.Source != "" {
		return Bundle{}, nil, state.ErrMigrationLocked
	}
	bundle := Bundle{Bot: *b, Conversation: *c, Aliases: map[string]string{}}
	conversations := map[string]string{c.ID: m.Target.Conversation}
	if m.DingTalk.Account != "" {
		account := slices.IndexFunc(st.DingTalkAccounts, func(a dingtalk.Account) bool { return a.ID == m.DingTalk.Account && a.ClientID == m.DingTalk.ClientID })
		if account < 0 || !st.DingTalkAvailable(&st.DingTalkAccounts[account]) {
			return Bundle{}, nil, state.ErrMigrationDingTalkCredentials
		}
		a := st.DingTalkAccounts[account]
		target := &dingtalk.Account{ID: DingTalkAccount(m), ClientID: a.ClientID, Name: a.Name,
			Owner: a.Owner, Org: a.Org, Access: a.Access, Members: a.Members, Groups: a.Groups, Reply: a.Reply}
		if a.DefaultBot == b.ID {
			target.DefaultBot = m.Target.Bot
		}
		for _, rule := range a.Rules {
			if rule.Bot == b.ID {
				rule.Bot = m.Target.Bot
			} else {
				rule.Bot = ""
			}
			target.Rules = append(target.Rules, rule)
		}
		bundle.DingTalk = target
		if m.DingTalkHistory {
			var channels map[string]string
			bundle.DingTalkChats, bundle.DingTalkHistory, channels = DingTalkHistory(st, m, a, *target)
			for source, target := range channels {
				conversations[source] = target
			}
		}
	}
	bundle.Bot.ID, bundle.Bot.GroupID, bundle.Bot.ApprovalMode = m.Target.Bot, "", ""
	bundle.Conversation.ID, bundle.Conversation.BotID, bundle.Conversation.Workdir = m.Target.Conversation, m.Target.Bot, ""
	resolvedDefault, _ := workspace.Directory(defaultWorkspace)
	needsLocalWorkspace := func(path string) bool {
		if path == "" || path == defaultWorkspace {
			return false
		}
		resolved, err := workspace.Directory(path)
		return err != nil || resolved != resolvedDefault
	}
	if needsLocalWorkspace(c.Workdir) {
		bundle.Conversation.NeedsWorkdir = true
	}
	ids := map[string]string{}
	add := func(kind, id string) {
		ids[kind+"/"+id] = MappedID(m.ID, kind, id)
	}
	resolve := func(kind, id string) string { return ids[kind+"/"+id] }
	messages := st.ChatMessages()
	if len(bundle.DingTalkChats) != 0 {
		var receipts []dingtalk.Receipt
		for _, p := range st.DingTalkReceipts {
			if p.Account == m.DingTalk.Account && p.Robot == m.DingTalk.ClientID && p.Bot == m.Source.Bot && conversations[p.Conversation] != "" {
				receipts = append(receipts, p)
			}
		}
		messages = dingtalk.ProjectChatMessages(messages, receipts, productcopy.Text(st.Settings.Locale(), "Group member"))
	}
	for _, v := range messages {
		if conversations[v.ConversationID] != "" {
			add("message", v.ID)
		}
		if v.ConversationID == c.ID {
			bundle.Aliases[m.Source.Environment+"/"+c.ID+"/"+v.ID] = resolve("message", v.ID)
		}
	}
	for address, localID := range st.Sync.MigrationAliases[c.ID] {
		if id := resolve("message", localID); id != "" {
			bundle.Aliases[address] = id
		}
	}
	for _, v := range st.Runs {
		if conversations[v.ConversationID] != "" && state.IsTerminal(v.Status) {
			add("run", v.ID)
		}
	}
	for _, v := range st.WorkItems {
		if conversations[v.ConversationID] != "" && state.IsTerminal(v.Status) {
			add("work", v.ID)
		}
	}
	for _, v := range st.Routines {
		if v.ConversationID == c.ID {
			add("routine", v.ID)
		}
	}
	routineByWork := map[string]string{}
	for _, w := range st.WorkItems {
		if w.ConversationID == c.ID && w.RoutineID != "" {
			routineByWork[w.ID] = w.RoutineID
		}
	}
	appsByRoutine := map[string]map[string][]string{}
	addApp := func(routine, app string, actions []string) {
		if routine == "" || app == "" {
			return
		}
		if appsByRoutine[routine] == nil {
			appsByRoutine[routine] = map[string][]string{}
		}
		all := append(appsByRoutine[routine][app], actions...)
		slices.Sort(all)
		appsByRoutine[routine][app] = slices.Compact(all)
	}
	for _, binding := range st.WorkBindings {
		if id := routineByWork[binding.WorkItemID]; id != "" {
			if connection := st.Connection(binding.ConnectionID); connection != nil {
				addApp(id, connection.AppID, binding.Actions)
			}
		}
	}
	for _, r := range st.Runs {
		for _, app := range r.AppRefs {
			addApp(routineByWork[r.WorkItemID], app.AppID, nil)
		}
	}
	files := map[string]state.StoredFile{}
	for _, v := range st.Files {
		files[v.ID] = v
	}
	var originals []state.StoredFile
	addFiles := func(refs []string, conversation string) error {
		for _, id := range refs {
			v, ok := files[id]
			if !ok || v.ConversationID != conversation {
				return fmt.Errorf("Migration file %s is unavailable.", id)
			}
			if resolve("file", id) != "" {
				continue
			}
			add("file", id)
			originals = append(originals, v)
			v.ID, v.ConversationID, v.RunID = resolve("file", id), conversations[conversation], resolve("run", v.RunID)
			v.LocalPath, v.Before, v.DingTalkVoice, v.DingTalkExcerpt = "", "", false, ""
			bundle.Files = append(bundle.Files, v)
		}
		return nil
	}
	for _, f := range st.Files {
		if conversations[f.ConversationID] != "" && f.Kind == "artifact" {
			if err := addFiles([]string{f.ID}, f.ConversationID); err != nil {
				return bundle, nil, err
			}
		}
	}
	for _, v := range messages {
		if id := resolve("message", v.ID); id != "" {
			if err := addFiles(v.Files, v.ConversationID); err != nil {
				return bundle, nil, err
			}
			v.ID, v.ConversationID, v.RunID, v.Historical = id, conversations[v.ConversationID], resolve("run", v.RunID), true
			v.Files = migrationFileRefs(v.Files, resolve)
			v.RoutineID = resolve("routine", v.RoutineID)
			v.AppRefs, v.Mentions, v.Reminder = nil, nil, nil
			if v.SenderName == "" && v.FromBotID != "" {
				if sender := st.Bot(v.FromBotID); sender != nil {
					v.SenderName = sender.Name
				}
			}
			v.FromBotID, v.ToBotID = "", ""
			if v.Quote != nil {
				quote := *v.Quote
				quote.MessageID = resolve("message", quote.MessageID)
				v.Quote = &quote
			}
			if v.Question != nil {
				question := *v.Question
				question.WorkItemID = resolve("work", question.WorkItemID)
				v.Question = &question
			}
			bundle.Messages = append(bundle.Messages, v)
		}
	}
	for _, v := range st.Routines {
		if id := resolve("routine", v.ID); id != "" {
			if !v.Deleted {
				if err := addFiles(v.InputRefs, c.ID); err != nil {
					return bundle, nil, err
				}
			}
			if v.MigrationIdentity == "" {
				v.MigrationIdentity = m.Source.Environment + "/" + v.ID
			}
			for app, actions := range v.MigrationConnectorApps {
				addApp(v.ID, app, actions)
			}
			v.MigrationConnectorApps = appsByRoutine[v.ID]
			for _, account := range st.DingTalkAccounts {
				if !account.Disabled && slices.Contains(account.NotifyRoutines, v.ID) {
					v.MigrationNotification = true
				}
			}
			v.ID, v.BotID, v.ConversationID = id, m.Target.Bot, m.Target.Conversation
			v.InputRefs = migrationFileRefs(v.InputRefs, resolve)
			if needsLocalWorkspace(v.Workdir) {
				v.MigrationDependency = "Choose a working directory on this device."
			}
			if v.MigrationNotification {
				v.HoldReason, v.RecheckDependencies = "Bind the routine notification on this device.", true
			} else if v.MigrationDependency != "" {
				v.HoldReason, v.RecheckDependencies = v.MigrationDependency, true
			} else if len(v.MigrationConnectorApps) != 0 {
				v.HoldReason, v.RecheckDependencies = "Authorize the routine apps on this device.", true
			}
			v.Workdir = ""
			if v.EventTrigger != nil {
				trigger := *v.EventTrigger
				trigger.Profile, trigger.Filter, trigger.LegacyRules, trigger.LegacyPreview = "", nil, nil, nil
				v.EventTrigger = &trigger
				v.Enabled, v.ListenerStatus, v.EventEnabledAt = false, "", ""
				v.MigrationDependency = "This automatic task is managed on its owning device."
				v.HoldReason = v.MigrationDependency
			}
			bundle.Routines = append(bundle.Routines, v)
		}
	}
	for _, v := range st.Runs {
		if id := resolve("run", v.ID); id != "" {
			conversation := v.ConversationID
			v.ID, v.BotID, v.ConversationID, v.Historical = id, m.Target.Bot, conversations[conversation], true
			v.ParentID, v.WorkItemID = resolve("run", v.ParentID), resolve("work", v.WorkItemID)
			v.RequestID, v.Digest, v.Workdir, v.Input, v.Instructions = "", "", "", "", ""
			v.TargetBotID, v.TargetBotIDs, v.NativeIDs, v.Inputs, v.AppRefs = "", nil, nil, nil, nil
			v.RecoveryDispatch, v.ApprovalMode, v.AttemptEpoch = nil, "", ""
			v.ChatThread, v.ChatTurn, v.ChatConfiguration, v.ChatHistoryDigest, v.ChatReplyDigest, v.RewindRunID = "", "", "", "", "", ""
			v.DingTalkDeliveryEpoch, v.DingTalkReplyMessage, v.DingTalkReceipt, v.DingTalkNotify, v.DingTalkAt = "", "", "", "", nil
			v.RetryOf, v.DeliveryID = resolve("run", v.RetryOf), ""
			if v.Report != nil {
				report := *v.Report
				if err := addFiles(report.ArtifactIDs, conversation); err != nil {
					return bundle, nil, err
				}
				report.ArtifactIDs = migrationFileRefs(report.ArtifactIDs, resolve)
				report.EvidenceRefs = nil
				v.Report = &report
			}
			v.Files = migrationFileRefs(v.Files, resolve)
			bundle.Runs = append(bundle.Runs, v)
		}
	}
	for _, v := range st.WorkItems {
		if id := resolve("work", v.ID); id != "" {
			v.ID, v.BotID, v.ConversationID, v.Historical = id, m.Target.Bot, conversations[v.ConversationID], true
			v.RoutineID, v.QuestionID, v.ActiveRunID = resolve("routine", v.RoutineID), resolve("message", v.QuestionID), resolve("run", v.ActiveRunID)
			v.SourceID, v.ConnectorPending, v.RecoveryReviewID = "", "", ""
			var runs []string
			for _, run := range v.RunIDs {
				if id := resolve("run", run); id != "" {
					runs = append(runs, id)
				}
			}
			v.RunIDs = runs
			v.Inputs = slices.Clone(v.Inputs)
			for i := range v.Inputs {
				input := &v.Inputs[i]
				input.RequestID, input.Digest = "", ""
				input.ReceivedRunID, input.AppliedRunID = resolve("run", input.ReceivedRunID), resolve("run", input.AppliedRunID)
			}
			bundle.Work = append(bundle.Work, v)
		}
	}
	for _, v := range st.Deliveries {
		if target := conversations[v.Destination]; target != "" && resolve("work", v.WorkItemID) != "" {
			if err := addFiles(v.Files, v.Destination); err != nil {
				return bundle, nil, err
			}
			v.ID, v.Destination, v.WorkItemID = MappedID(m.ID, "delivery", v.ID), target, resolve("work", v.WorkItemID)
			v.MessageID, v.SummaryRunID, v.RunID = resolve("message", v.MessageID), resolve("run", v.SummaryRunID), resolve("run", v.RunID)
			v.Files = migrationFileRefs(v.Files, resolve)
			bundle.Deliveries = append(bundle.Deliveries, v)
		}
	}
	for _, v := range st.Occurrences {
		if v.Event != nil {
			continue
		}
		if id := resolve("routine", v.RoutineID); id != "" {
			v.ID, v.RoutineID, v.WorkItemID = MappedID(m.ID, "occurrence", v.ID), id, resolve("work", v.WorkItemID)
			if v.Source == "schedule" {
				for _, r := range bundle.Routines {
					if r.ID == id {
						v.OccurrenceKey = routines.ScheduleOccurrenceKey(r.Identity(), v.ScheduleRevision, v.ScheduledFor)
						break
					}
				}
			}
			bundle.Occurrences = append(bundle.Occurrences, v)
		}
	}
	for _, v := range st.Sync.Handoffs {
		if v.BotID != b.ID || (v.Context == "" && len(v.Files) == 0) {
			continue
		}
		if err := addFiles(v.Files, c.ID); err != nil {
			return bundle, nil, err
		}
		v.ID, v.BotID = MappedID(m.ID, "handoff", v.ID), m.Target.Bot
		v.Reference, v.RemoteWorkspace, v.StartedBy, v.RecoveryReviewID = nil, nil, "", ""
		started := state.SyncReceipt{ConversationID: m.Target.Conversation, BotID: m.Target.Bot}
		if v.Started != nil {
			started.MessageID = resolve("message", v.Started.MessageID)
		}
		v.Started, v.Files = &started, migrationFileRefs(v.Files, resolve)
		bundle.Handoffs = append(bundle.Handoffs, v)
	}
	slices.SortFunc(bundle.Handoffs, func(a, b state.SyncHandoff) int { return strings.Compare(a.ID, b.ID) })
	return bundle, originals, nil
}

func WriteArchive(path string, b Bundle, files []state.StoredFile) error {
	manifest, err := json.Marshal(b)
	if err != nil {
		return err
	}
	if len(manifest) > MaxManifest {
		return errors.New("The conversation exceeds the migration history limit.")
	}
	out, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer out.Close()
	t := tar.NewWriter(out)
	if err := t.WriteHeader(&tar.Header{Name: "manifest", Size: int64(len(manifest)), Mode: 0600}); err != nil {
		return err
	}
	if _, err := t.Write(manifest); err != nil {
		return err
	}
	total := int64(len(manifest))
	for i, f := range files {
		if f.Size < 0 || f.Size > workspace.MaxAttachmentBytes || f.Size > MaxBytes-total {
			return fmt.Errorf("Migration file %s exceeds the transfer limit.", f.Name)
		}
		total += f.Size
		if err := t.WriteHeader(&tar.Header{Name: b.Files[i].ID, Size: f.Size, Mode: 0600}); err != nil {
			return err
		}
		if err := VerifyFile(f.LocalPath, f.Size, f.Checksum, t); err != nil {
			return fmt.Errorf("Migration file %s is missing or changed.", f.Name)
		}
	}
	if err := t.Close(); err != nil {
		return err
	}
	return out.Sync()
}

func VerifyFile(path string, size int64, checksum string, dest io.Writer) error {
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != size {
		return errors.New("migration_file_size")
	}
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(dest, sum), in)
	if err != nil || n != size || hex.EncodeToString(sum.Sum(nil)) != checksum {
		return errors.New("migration_file_checksum")
	}
	return nil
}

func (b Bundle) matchesTarget(m state.Migration) bool {
	return b.Bot.ID == m.Target.Bot && b.Conversation.ID == m.Target.Conversation &&
		b.Conversation.BotID == b.Bot.ID && b.Conversation.Source == ""
}

func ReadArchive(path, filesDir string, m state.Migration) (Bundle, error) {
	var b Bundle
	in, err := os.Open(path)
	if err != nil {
		return b, err
	}
	defer in.Close()
	t := tar.NewReader(in)
	head, err := t.Next()
	if err != nil || head.Name != "manifest" || head.Size > MaxManifest || json.NewDecoder(t).Decode(&b) != nil {
		return b, errors.New("migration_invalid_manifest")
	}
	if !b.matchesTarget(m) {
		return b, errors.New("migration_invalid_manifest")
	}
	conversations := map[string]bool{m.Target.Conversation: true}
	for _, c := range b.DingTalkChats {
		conversations[c.ID] = true
	}
	for i := range b.Files {
		f := &b.Files[i]
		head, err := t.Next()
		if err != nil || !isHexID(f.ID, 16) || !conversations[f.ConversationID] || head.Name != f.ID || head.Size != f.Size || head.Typeflag != tar.TypeReg {
			return b, errors.New("migration_invalid_manifest")
		}
		written, dest, err := workspace.WriteAttachment(filesDir, f.ID, f.Name, t)
		if err != nil {
			return b, fmt.Errorf("Migration file %s could not be stored.", f.Name)
		}
		if written.Checksum != f.Checksum || written.Size != f.Size {
			return b, fmt.Errorf("Migration file %s failed verification.", f.Name)
		}
		f.LocalPath = dest
	}
	if _, err := t.Next(); err != io.EOF {
		return b, errors.New("migration_invalid_manifest")
	}
	return b, nil
}

func (b Bundle) publish(st *state.State, group bots.BotGroup) {
	for i := range b.Routines {
		r := &b.Routines[i]
		if r.MigrationDependency == "" {
			r.Workdir = st.Settings.Workdir
		}
	}
	if !b.Conversation.NeedsWorkdir {
		b.Conversation.Workdir = st.Settings.Workdir
	}
	if group.ID != "" {
		i := bots.GroupIndex(st.BotGroups, group.ID)
		if i < 0 {
			i = slices.IndexFunc(st.BotGroups, func(g bots.BotGroup) bool { return g.Name == group.Name })
		}
		if i >= 0 {
			group = st.BotGroups[i]
		} else {
			st.BotGroups = append(st.BotGroups, group)
		}
		b.Bot.GroupID = group.ID
	}
	st.Bots = append(st.Bots, b.Bot)
	st.Conversations = append(st.Conversations, b.Conversation)
	st.Conversations = append(st.Conversations, b.DingTalkChats...)
	st.DingTalkHistory = append(st.DingTalkHistory, b.DingTalkHistory...)
	st.Messages = append(st.Messages, b.Messages...)
	st.Runs = append(st.Runs, b.Runs...)
	st.WorkItems = append(st.WorkItems, b.Work...)
	st.Deliveries = append(st.Deliveries, b.Deliveries...)
	st.Routines = append(st.Routines, b.Routines...)
	st.Occurrences = append(st.Occurrences, b.Occurrences...)
	st.Files = append(st.Files, b.Files...)
	if st.Sync.MigrationAliases == nil {
		st.Sync.MigrationAliases = map[string]map[string]string{}
	}
	st.Sync.MigrationAliases[b.Conversation.ID] = b.Aliases
	if len(b.Handoffs) > 0 && st.Sync.Handoffs == nil {
		st.Sync.Handoffs = map[string]state.SyncHandoff{}
	}
	for _, h := range b.Handoffs {
		st.Sync.Handoffs[h.ID] = h
	}
}

func DingTalkAccount(m state.Migration) string {
	return MappedID(m.ID, "dingtalk", m.DingTalk.Account)
}
func (b Bundle) Validate(st *state.State, m state.Migration) error {
	if !b.matchesTarget(m) || b.Bot.GroupID != "" || bots.ValidateAvatar(b.Bot.Avatar) != nil {
		return state.ErrSyncConflict
	}
	if err := st.CheckMigrationDingTalkTarget(m); err != nil {
		return err
	}
	a := b.DingTalk
	if (a == nil) != (m.DingTalk.Account == "") {
		return state.ErrSyncConflict
	}
	if a != nil {
		if a.ID != DingTalkAccount(m) || a.ClientID != m.DingTalk.ClientID || a.Disabled ||
			a.CredentialVersion != "" || a.Workspace != "" || a.NotifyReceipt != "" || len(a.NotifyRoutines) != 0 ||
			a.LastInbound != "" || a.LastDecision != "" ||
			a.DefaultBot != "" && a.DefaultBot != m.Target.Bot ||
			slices.ContainsFunc(a.Rules, func(r dingtalk.Rule) bool { return r.Bot != m.Target.Bot && (!r.Disabled || r.Bot != "") }) ||
			a.DefaultBot == "" && !slices.ContainsFunc(a.Rules, func(r dingtalk.Rule) bool { return !r.Disabled }) {
			return state.ErrSyncConflict
		}
		if slices.ContainsFunc(st.DingTalkAccounts, func(existing dingtalk.Account) bool { return existing.ID == a.ID }) {
			return state.ErrMigrationDingTalkConflict
		}
	}
	if (!m.DingTalkHistory && len(b.DingTalkChats) != 0) || len(b.DingTalkChats) != len(b.DingTalkHistory) {
		return state.ErrSyncConflict
	}
	conversations := map[string]bool{m.Target.Conversation: true}
	channelSources := map[string]bool{}
	channelChats := map[string]chat.Conversation{}
	for _, c := range b.DingTalkChats {
		key, channel := strings.CutPrefix(c.Source, "dingtalk:")
		if !channel || !isHexID(key, 32) || !isHexID(c.ID, 16) || c.BotID != m.Target.Bot || c.Workdir != "" || c.NeedsWorkdir ||
			conversations[c.ID] || channelSources[c.Source] || st.Conversation(c.ID) != nil {
			return state.ErrSyncConflict
		}
		conversations[c.ID], channelSources[c.Source] = true, true
		channelChats[c.ID] = c
	}
	for _, c := range st.Conversations {
		if channelSources[c.Source] {
			return state.ErrSyncConflict
		}
	}
	channelMetadata := map[string]bool{}
	for _, history := range b.DingTalkHistory {
		c, ok := channelChats[history.ID]
		if a == nil || history.AccountID != a.ID || history.Bot != m.Target.Bot || !ok || channelMetadata[history.ID] ||
			history.Chat == "" || (history.Kind != "direct" && history.Kind != "group") || !ValidDingTalkSource(*a, c, history) {
			return state.ErrSyncConflict
		}
		channelMetadata[history.ID] = true
	}
	ids := map[string]bool{}
	valid := func(id, conversation string) bool {
		if !isHexID(id, 16) || !conversations[conversation] || ids[id] {
			return false
		}
		ids[id] = true
		return true
	}
	mainMessages := map[string]bool{}
	for _, msg := range b.Messages {
		if !valid(msg.ID, msg.ConversationID) || st.Message(msg.ID) != nil || !msg.Historical || len(msg.AppRefs) > 0 || len(msg.Mentions) > 0 {
			return state.ErrSyncConflict
		}
		if msg.ConversationID == m.Target.Conversation {
			mainMessages[msg.ID] = true
		}
	}
	for _, r := range b.Runs {
		if !valid(r.ID, r.ConversationID) || st.Run(r.ID) != nil || r.BotID != m.Target.Bot || !r.Historical || !state.IsTerminal(r.Status) ||
			r.DingTalkReceipt != "" || r.DingTalkNotify != "" || r.ChatThread != "" || r.RecoveryDispatch != nil {
			return state.ErrSyncConflict
		}
	}
	for _, w := range b.Work {
		if !valid(w.ID, w.ConversationID) || st.WorkItem(w.ID) != nil || w.BotID != m.Target.Bot || !w.Historical || !state.IsTerminal(w.Status) {
			return state.ErrSyncConflict
		}
	}
	for _, r := range b.Routines {
		environment, original, ok := strings.Cut(r.MigrationIdentity, "/")
		if r.ConversationID != m.Target.Conversation || !valid(r.ID, r.ConversationID) || r.BotID != m.Target.Bot || r.Workdir != "" ||
			!ok || !isHexID(environment, 16) || original == "" || !safeToken(original) {
			return state.ErrSyncConflict
		}
		for _, existing := range st.Routines {
			if existing.ID == r.ID || (!existing.Deleted && !st.MigrationLocked(existing.BotID) && existing.Identity() == r.Identity()) {
				return state.ErrSyncConflict
			}
		}
	}
	for _, d := range b.Deliveries {
		if !valid(d.ID, d.Destination) || d.Held || d.State == "pending" || d.State == "dispatching" || d.State == "unknown" {
			return state.ErrSyncConflict
		}
	}
	for _, f := range b.Files {
		if !valid(f.ID, f.ConversationID) {
			return state.ErrSyncConflict
		}
		for _, existing := range st.Files {
			if existing.ID == f.ID {
				return state.ErrSyncConflict
			}
		}
	}
	for key, id := range b.Aliases {
		parts := strings.Split(key, "/")
		if len(parts) != 3 || !isHexID(parts[0], 16) || !safeToken(parts[1]) || !safeToken(parts[2]) || !mainMessages[id] {
			return state.ErrSyncConflict
		}
	}
	return nil
}

func isHexID(value string, size int) bool {
	if len(value) != size*2 || strings.ToLower(value) != value {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}
func safeToken(id string) bool {
	return strings.Trim(id, "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ-_") == ""
}
