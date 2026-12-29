package state

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"yobo/server/internal/bots"
	"yobo/server/internal/chat"
	"yobo/server/internal/routines"
	"yobo/server/internal/work"
)

type SyncMessageTextReference struct {
	Bytes    int    `json:"bytes"`
	Checksum string `json:"checksum"`
	Snapshot string `json:"snapshot,omitempty"`
	Replay   bool   `json:"replay,omitempty"`
}

// PeerBot is the part of a paired device's shell needed for Bot discovery.
// Conversation previews, messages and Bot instructions stay out of this view.
type PeerBot struct {
	ID, Name, Role, Engine, ConversationID string
	IsAssistant                            bool
	Migration                              MigrationSummary
	Position                               string `json:"-"`
}

type SyncObject struct {
	Kind           string                    `json:"kind"`
	ID             string                    `json:"id"`
	BotID          string                    `json:"botId"`
	ConversationID string                    `json:"conversationId,omitempty"`
	Position       string                    `json:"position,omitempty"`
	CommandID      string                    `json:"commandId,omitempty"` // Added to the response for the sending device only.
	Permission     string                    `json:"-"`
	Revision       int64                     `json:"revision"`
	Value          json.RawMessage           `json:"value,omitempty"`
	TextReference  *SyncMessageTextReference `json:"textReference,omitempty"`
	createdTime    string
}

func syncText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit]
}

func syncMessageText(message chat.Message) string {
	if message.Source != "routine_receipt" {
		return message.Text
	}
	return routines.ReceiptWithoutWorkdir(message.Text)
}

func syncWorkResult(m chat.Message, d work.Delivery, item work.WorkItem, run Run) map[string]any {
	if m.Role != "assistant" || m.ExchangeKind != "" || d.State != "posted" || d.Destination != m.ConversationID ||
		d.RunID != m.RunID || d.MessageText() != m.Text {
		return nil
	}
	if d.WorkStatus == "" {
		// Older hosts stored the delivery heading and result together. Use the linked work and run to identify them.
		prefix := item.RoutineName + " · "
		if item.RoutineName == "" || run.ID == "" || !strings.HasPrefix(d.Text, prefix) {
			return nil
		}
		status, result, _ := strings.Cut(d.Text[len(prefix):], "\n\n")
		switch status {
		case "completed", "failed", "missed", "interrupted", "cancelled":
		default:
			return nil
		}
		d.RoutineName, d.WorkStatus, d.Text = item.RoutineName, status, result
		if status == run.Status && run.Error != "" {
			if strings.TrimSpace(result) == run.Error {
				d.Text, d.WorkError = "", run.Error
			} else if body, found := strings.CutSuffix(result, "\n"+run.Error); found {
				d.Text, d.WorkError = body, run.Error
			}
		}
	}
	header := ""
	if d.RoutineName != "" {
		header = d.RoutineName + " · " + d.WorkStatus
	}
	start := 0
	if header != "" && strings.HasPrefix(m.Text, header) {
		start = len(header)
	}
	end := len(m.Text)
	if reason := strings.TrimSpace(d.WorkError); reason != "" && strings.HasSuffix(m.Text, reason) {
		end -= len(reason)
	}
	if start > end {
		return nil
	}
	// Keep the original text stream for old clients and index it in JS string units.
	return map[string]any{
		"routineName": d.RoutineName, "workStatus": d.WorkStatus, "held": d.Held, "recovered": d.Recovered, "nextAt": d.NextAt,
		"bodyStart": syncStringUnits(m.Text[:start]), "bodyEnd": syncStringUnits(m.Text[:end]),
		"hasError": end < len(m.Text), "hasResult": d.Text != "",
	}
}

func syncStringUnits(s string) int {
	units := 0
	for _, r := range s {
		units += utf16.RuneLen(r)
	}
	return units
}

func syncPosition(created, id string) string {
	at, _ := time.Parse(time.RFC3339Nano, created)
	return fmt.Sprintf("%020d/%s", at.UnixNano(), id)
}

func syncMessageTime(created string) string {
	at, err := time.Parse(time.RFC3339Nano, created)
	if err != nil {
		return ""
	}
	return at.UTC().Format("2006-01-02T15:04:05.000000000Z")
}

// Leave unchanged history out of both sides of the comparison. Revisit
// derived messages whenever their delivery, routine or linked Run can change.
func projectionKeys(old, next *State, rows []historyChange) map[string]bool {
	if old.Sync.Enabled != next.Sync.Enabled || old.Sync.PeerEnabled != next.Sync.PeerEnabled || !reflect.DeepEqual(old.Conversations, next.Conversations) {
		return nil
	}
	keys := map[string]bool{}
	for _, r := range rows {
		keys[r.kind+"/"+r.id] = true
		if r.kind == "message" && r.ordinal < len(old.Messages) {
			keys["message/"+old.Messages[r.ordinal].ID] = true
		}
		if r.kind == "run" && r.ordinal < len(old.Runs) {
			keys["run/"+old.Runs[r.ordinal].ID] = true
		}
	}
	for i := len(next.Messages); i < len(old.Messages); i++ {
		keys["message/"+old.Messages[i].ID] = true
	}
	for i := len(next.Runs); i < len(old.Runs); i++ {
		keys["run/"+old.Runs[i].ID] = true
	}
	for _, st := range []*State{old, next} {
		for _, d := range st.Deliveries {
			keys["message/"+d.MessageID] = true
		}
		for _, h := range st.Sync.Handoffs {
			if h.Started != nil {
				keys["message/"+h.Started.MessageID] = true
			}
		}
		for i := range st.Messages {
			m := &st.Messages[i]
			if m.Source == "routine_notice" || m.Source == "routine_receipt" {
				keys["message/"+m.ID] = true
			}
		}
	}
	// A source can disappear or change visibility independently of its quotes.
	for i := range next.Messages {
		m := &next.Messages[i]
		if m.Quote != nil && keys["message/"+m.Quote.MessageID] {
			keys["message/"+m.ID] = true
		}
	}
	return keys
}

func syncObjects(st *State, keys map[string]bool) map[string]SyncObject {
	out := map[string]SyncObject{}
	if !st.Sync.Enabled && !st.Sync.PeerEnabled {
		return out
	}
	put := func(kind, id, bot, conversation, position, permission string, body any) SyncObject {
		value, _ := json.Marshal(body)
		object := SyncObject{Kind: kind, ID: id, BotID: bot, ConversationID: conversation, Position: position, Permission: permission, Value: value}
		out[kind+"/"+id] = object
		return object
	}
	if st.Sync.PeerEnabled {
		put("botGroups", "sidebar", "", "", "", "", bots.OrderedGroups(st.BotGroups, st.UngroupedIndex))
	}
	conversations := map[string]string{}
	main := map[string]string{}
	dingTalkCounts := map[string]int{}
	for _, c := range st.Conversations {
		conversations[c.ID] = c.BotID
		if c.Source == "" {
			main[c.BotID] = c.ID
		} else if strings.HasPrefix(c.Source, "dingtalk:") {
			dingTalkCounts[c.BotID]++
		}
	}
	views := st.ConversationViews()
	for _, c := range st.Conversations {
		value := map[string]any{
			"view": views[c.ID],
			"id":   c.ID, "botId": c.BotID, "channel": strings.HasPrefix(c.Source, "dingtalk:"), "executionRevision": st.Sync.Revision(c.ID),
			"executionPaused": st.EnvironmentHold != "",
		}
		if count := dingTalkCounts[c.BotID]; count > 0 {
			value["dingTalkConversationCount"] = count
		}
		put("conversation", c.ID, c.BotID, c.ID, "", SyncView, value)
	}
	unread := map[string]int{}
	summary := map[string]string{}
	summaryPresentation := map[string]map[string]any{}
	runs := make(map[string]Run, len(st.Runs))
	for _, run := range st.Runs {
		if conversations[run.ConversationID] == run.BotID {
			runs[run.ID] = run
		}
	}
	works := make(map[string]work.WorkItem, len(st.WorkItems))
	for _, w := range st.WorkItems {
		works[w.ID] = w
	}
	deliveriesByMessage := make(map[string]work.Delivery, len(st.Deliveries))
	routineNames := make(map[string]string, len(st.Routines))
	for _, routine := range st.Routines {
		routineNames[routine.ID] = routine.Name
	}
	for _, d := range st.Deliveries {
		if d.MessageID != "" {
			deliveriesByMessage[d.MessageID] = d
		}
	}
	visible := st.ChatMessages()
	roles := chat.QuoteSourceRoles(visible, visible)
	last := map[string]int{}
	for i := range visible {
		if syncMessageText(visible[i]) != "" {
			last[visible[i].ConversationID] = i
		}
	}
	for i, m := range visible {
		bot := conversations[m.ConversationID]
		if bot == "" {
			continue
		}
		if m.Unread {
			unread[m.ConversationID]++
		}
		project := keys == nil || keys["message/"+m.ID]
		if !project && last[m.ConversationID] != i {
			continue
		}
		text := syncMessageText(m)
		position := st.Sync.MessagePositions[m.ID]
		if position == "" {
			position = syncPosition(m.Created, m.ID)
		}
		value := map[string]any{
			"id": m.ID, "role": m.Role, "text": text, "created": m.Created, "runId": m.RunID, "unread": m.Unread,
			"files": m.Files, "question": m.Question, "exchangeKind": m.ExchangeKind,
		}
		if d, ok := deliveriesByMessage[m.ID]; ok {
			if result := syncWorkResult(m, d, works[d.WorkItemID], runs[m.RunID]); result != nil {
				value["workResult"] = result
			}
		}
		if m.Source == "routine_notice" {
			name := routineNames[m.RoutineID]
			if m.RoutineNotice != nil {
				name = m.RoutineNotice.Name
			}
			if _, found := strings.CutPrefix(text, name+" · "); found && name != "" {
				value["routineNoticeName"] = name
			}
		}
		if len(m.AppRefs) != 0 {
			apps := make([]string, 0, len(m.AppRefs))
			for _, ref := range m.AppRefs {
				apps = append(apps, ref.AppID)
			}
			value["selectedApps"] = apps
		}
		if m.Historical {
			value["historical"] = true
		}
		if m.Question != nil && m.Source == work.SourceEventTask {
			value["source"] = m.Source
		}
		if m.SenderName != "" {
			value["senderName"] = m.SenderName
		}
		if m.Quote != nil {
			value["quote"] = m.Quote
			if role := roles[m.ID]; role != "" {
				value["quoteSourceRole"] = role
			}
		}
		if text != "" {
			summary[m.ConversationID] = syncText(text, 200)
			if result := value["workResult"]; result != nil {
				summaryPresentation[m.ConversationID] = map[string]any{"workResult": result}
			} else if notice := value["routineNoticeName"]; notice != nil {
				summaryPresentation[m.ConversationID] = map[string]any{"routineNoticeName": notice}
			} else {
				delete(summaryPresentation, m.ConversationID)
			}
		}
		if !project {
			continue
		}
		object := put("message", m.ID, bot, m.ConversationID, position, SyncView, value)
		object.createdTime = m.Created
		out["message/"+m.ID] = object
	}
	active := map[string]int{}
	for _, r := range st.Runs {
		if conversations[r.ConversationID] != r.BotID {
			continue
		}
		if !IsTerminal(r.Status) {
			active[r.ConversationID]++
		}
		if keys != nil && !keys["run/"+r.ID] {
			continue
		}
		value := map[string]any{
			"id": r.ID, "status": r.Status, "phase": r.Phase, "created": r.Created, "engine": r.Engine, "model": r.Model,
			"workId": r.WorkItemID, "attemptEpoch": r.AttemptEpoch,
		}
		if r.Historical {
			value["historical"] = true
		}
		put("run", r.ID, r.BotID, r.ConversationID, syncPosition(r.Created, r.ID), SyncView, value)
	}
	questions := map[string]int{}
	for _, message := range st.Messages {
		if message.Question != nil && message.Question.Answer == "" && message.ExchangeKind == "" {
			questions[message.ConversationID]++
		}
	}
	pending := map[string]int{}
	for _, a := range st.Approvals {
		r, ok := runs[a.RunID]
		if !ok {
			continue
		}
		if a.Status == "pending" || a.Status == "deferred" {
			pending[r.ConversationID]++
		}
		put("approval", a.ID, r.BotID, r.ConversationID, syncPosition(a.Created, a.ID), SyncApprove, map[string]any{
			"id": a.ID, "runId": a.RunID, "status": a.Status, "operation": a.Tool, "expires": a.Expires, "digest": a.Digest,
		})
	}
	for _, req := range st.ConnectionRequests {
		run, ok := runs[req.OriginRunID]
		w, hasWork := works[req.WorkItemID]
		if !ok || !hasWork || run.WorkItemID != w.ID || run.BotID != req.BotID || w.BotID != req.BotID || run.ConversationID != w.ConversationID {
			continue
		}
		status := req.Status
		if status == "pending" && (IsTerminal(w.Status) || w.Status == "cancelling" || w.ActiveRunID != run.ID) {
			status = "cancelled"
		}
		put("connectionRequest", req.ID, req.BotID, w.ConversationID, syncPosition(req.Expires, req.ID), SyncApprove, map[string]any{
			"workItemId": req.WorkItemID, "appId": req.AppID, "status": status, "expires": req.Expires,
		})
	}
	for i, b := range st.Bots {
		c := main[b.ID]
		group := ""
		for _, g := range st.BotGroups {
			if g.ID == b.GroupID {
				group = g.Name
				break
			}
		}
		value := map[string]any{
			"id": b.ID, "name": b.Name, "role": b.Role, "color": b.Color, "group": group, "groupId": b.GroupID, "pinned": b.Pinned,
			"engine": b.Engine, "model": b.Model, "conversationId": c, "unread": unread[c], "summary": summary[c],
			"activeRuns": active[c], "pendingApprovals": pending[c], "pendingQuestions": questions[c],
			"isAssistant": b.ID == st.Assistant.BotID,
		}
		if b.Avatar != "" {
			value["avatar"] = b.Avatar
		}
		if presentation := summaryPresentation[c]; presentation != nil {
			value["summaryPresentation"] = presentation
		}
		if st.Sync.PeerEnabled || len(st.Sync.MigrationOwners) > 0 {
			value["migration"] = st.MigrationSummary(b.ID, c)
		}
		if b.ModelNeedsSelection {
			value["modelNeedsSelection"] = true
		}
		put("bot", b.ID, b.ID, "", fmt.Sprintf("%06d", i), SyncView, value)
	}
	for _, f := range st.Files {
		bot := conversations[f.ConversationID]
		if bot != "" {
			value := map[string]any{
				"id": f.ID, "conversationId": f.ConversationID, "runId": f.RunID, "name": f.Name, "size": f.Size,
				"checksum": f.Checksum, "kind": f.Kind, "created": f.Created,
			}
			if f.WorkspacePath != "" {
				value["workspacePath"] = f.WorkspacePath
			}
			put("file", f.ID, bot, f.ConversationID, syncPosition(f.Created, f.ID), SyncFiles, value)
		}
	}
	for _, w := range st.WorkItems {
		if conversations[w.ConversationID] != w.BotID {
			continue
		}
		value := map[string]any{
			"id": w.ID, "status": w.Status, "runId": w.ActiveRunID, "questionId": w.QuestionID, "source": w.Source,
		}
		if w.Historical {
			value["historical"] = true
		}
		put("work", w.ID, w.BotID, w.ConversationID, syncPosition(w.Created, w.ID), SyncView, value)
	}
	for _, r := range st.Routines {
		if !r.Deleted && conversations[r.ConversationID] == r.BotID {
			value := map[string]any{
				"id": r.ID, "name": r.Name, "enabled": r.Enabled, "nextAt": r.NextAt, "stateVersion": r.StateVersion, "schedule": r.Schedule,
			}
			if t := r.EventTrigger; t != nil {
				trigger := map[string]string{"kind": t.Kind, "scope": t.Scope, "workflow": t.Workflow}
				if t.Condition != "" {
					trigger["condition"] = t.Condition
				}
				value["eventTrigger"] = trigger
				value["listenerStatus"] = r.ListenerStatus
				if r.EventActionBlocked {
					value["eventActionBlocked"] = true
				}
				delete(value, "schedule")
			}
			if r.HoldReason != "" {
				value["holdReason"] = r.HoldReason
			}
			if r.MigrationIdentity != "" {
				value["migrationIdentity"] = r.MigrationIdentity
			}
			put("routine", r.ID, r.BotID, r.ConversationID, syncPosition(r.Created, r.ID), SyncView, value)
		}
	}
	for _, d := range st.Deliveries {
		if bot := conversations[d.Destination]; bot != "" {
			put("delivery", d.ID, bot, d.Destination, "", SyncView, map[string]any{
				"id": d.ID, "status": d.State, "messageId": d.MessageID, "resultVersion": d.ResultVersion,
			})
		}
	}
	for _, h := range st.Sync.Handoffs {
		conversation := main[h.BotID]
		value := map[string]any{
			"id": h.ID, "sourceEnvironmentId": h.SourceEnvironment, "sourceConversationId": h.SourceConversation,
			"started": h.Started != nil, "reference": h.Reference != nil,
		}
		if h.RecoveryReviewID != "" && h.Started == nil {
			value["recoveryReviewId"] = h.RecoveryReviewID
		}
		if h.Started != nil && conversation != "" && h.Started.ConversationID == conversation &&
			out["message/"+h.Started.MessageID].ConversationID == conversation {
			value["startedMessageId"] = h.Started.MessageID
		}
		put("handoff", h.ID, h.BotID, conversation, "", SyncView, value)
	}
	return out
}

const syncSchema = `
CREATE TABLE IF NOT EXISTS sync_objects (
  kind TEXT NOT NULL, id TEXT NOT NULL, bot TEXT NOT NULL, conversation TEXT NOT NULL,
  position TEXT NOT NULL, permission TEXT NOT NULL, revision INTEGER NOT NULL, value BLOB NOT NULL,
  created_time TEXT NOT NULL DEFAULT '', first_revision INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(kind,id)
);
CREATE INDEX IF NOT EXISTS sync_objects_conversation ON sync_objects(conversation, kind, position);
CREATE TABLE IF NOT EXISTS sync_changes (
  seq INTEGER NOT NULL, kind TEXT NOT NULL, id TEXT NOT NULL, bot TEXT NOT NULL, conversation TEXT NOT NULL,
  position TEXT NOT NULL, permission TEXT NOT NULL, value BLOB,
  PRIMARY KEY(seq,kind,id)
);
CREATE INDEX IF NOT EXISTS sync_changes_conversation ON sync_changes(conversation,seq);
CREATE TABLE IF NOT EXISTS sync_window (id INTEGER PRIMARY KEY CHECK(id=1), floor INTEGER NOT NULL);
INSERT OR IGNORE INTO sync_window VALUES (1,0);
CREATE TABLE IF NOT EXISTS sync_change_batches (
  seq INTEGER PRIMARY KEY, recorded_at INTEGER NOT NULL, bytes INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS sync_change_batches_time ON sync_change_batches(recorded_at);
`

// Add columns for databases created by builds that already supported sharing.
func migrateSyncProjection(tx *sql.Tx, previous *State) error {
	var hasCreatedTime, hasFirstRevision bool
	if err := tx.QueryRow(`SELECT count(*) FILTER (WHERE name='created_time')>0,
		count(*) FILTER (WHERE name='first_revision')>0 FROM pragma_table_info('sync_objects')`).Scan(&hasCreatedTime, &hasFirstRevision); err != nil {
		return err
	}
	if !hasFirstRevision {
		if _, err := tx.Exec(`ALTER TABLE sync_objects ADD COLUMN first_revision INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	if !hasCreatedTime {
		if _, err := tx.Exec(`ALTER TABLE sync_objects ADD COLUMN created_time TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
		for _, message := range previous.Messages {
			if _, err := tx.Exec(`UPDATE sync_objects SET created_time=? WHERE kind='message' AND id=?`, syncMessageTime(message.Created), message.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

func persistSyncObjects(tx *sql.Tx, previous, next *State, seq int64, now time.Time, starting bool, rows []historyChange) error {
	if !previous.Sync.Enabled && !previous.Sync.PeerEnabled && !next.Sync.Enabled && !next.Sync.PeerEnabled {
		return nil
	}
	var keys map[string]bool
	if !starting {
		keys = projectionKeys(previous, next, rows)
	}
	before, after := syncObjects(previous, keys), syncObjects(next, keys)
	if starting {
		// A previous build may have published a different projection for these rows.
		richMessages := []string{}
		for _, message := range next.Messages {
			if message.Quote != nil || message.Source == "routine_notice" || len(message.AppRefs) != 0 {
				richMessages = append(richMessages, message.ID)
			}
		}
		messageIDs, _ := json.Marshal(richMessages)
		rows, err := tx.Query(`SELECT kind,id,bot,conversation,position,permission,revision,value FROM sync_objects
			WHERE kind IN ('routine','botGroups','conversation','bot') OR (kind='message' AND id IN (
				SELECT json_extract(value,'$.messageId') FROM sync_objects WHERE kind='delivery'
				UNION ALL SELECT value FROM json_each(?)
			))`, string(messageIDs))
		if err != nil {
			return err
		}
		published, err := readSyncObjects(rows)
		if err != nil {
			return err
		}
		maps.DeleteFunc(before, func(_ string, object SyncObject) bool {
			return object.Kind == "routine" || object.Kind == "botGroups" || object.Kind == "conversation" || object.Kind == "bot"
		})
		for _, object := range published {
			before[object.Kind+"/"+object.ID] = object
		}
	}
	return persistProjection(tx, next, seq, now, before, after)
}

func persistProjection(tx *sql.Tx, next *State, seq int64, now time.Time, before, after map[string]SyncObject) error {
	for key, new := range after {
		prior, ok := before[key]
		delete(before, key)
		if ok && prior.BotID == new.BotID && prior.ConversationID == new.ConversationID &&
			prior.Position == new.Position && bytes.Equal(prior.Value, new.Value) {
			continue
		}
		if _, err := tx.Exec(`INSERT INTO sync_objects
			(kind,id,bot,conversation,position,permission,revision,value,created_time,first_revision) VALUES (?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(kind,id) DO UPDATE SET bot=excluded.bot,conversation=excluded.conversation,position=excluded.position,
			permission=excluded.permission, revision=excluded.revision, value=excluded.value, created_time=excluded.created_time`,
			new.Kind, new.ID, new.BotID, new.ConversationID, new.Position, new.Permission, seq, []byte(new.Value), syncMessageTime(new.createdTime), seq); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO sync_changes VALUES (?,?,?,?,?,?,?,?)",
			seq, new.Kind, new.ID, new.BotID, new.ConversationID, new.Position, new.Permission, []byte(new.Value)); err != nil {
			return err
		}
	}
	for _, old := range before {
		if _, err := tx.Exec("DELETE FROM sync_objects WHERE kind=? AND id=?", old.Kind, old.ID); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO sync_changes VALUES (?,?,?,?,?,?,?,NULL)",
			seq, old.Kind, old.ID, old.BotID, old.ConversationID, old.Position, old.Permission); err != nil {
			return err
		}
	}
	if err := recordSyncBatch(tx, seq, now); err != nil {
		return err
	}
	if err := cleanupSyncHistory(tx, next, now); err != nil {
		return err
	}
	if err := accountHistoryReplay(tx, seq, historyReplayLimit); err != nil {
		return err
	}
	if err := captureChangedHistoryFiles(tx, next); err != nil {
		return err
	}
	return trimSyncLog(tx, seq, now, syncLogBytes)
}

func readSyncObjects(rows *sql.Rows) ([]SyncObject, error) {
	defer rows.Close()
	out := []SyncObject{}
	for rows.Next() {
		object, err := readSyncObject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, object)
	}
	return out, rows.Err()
}

func readSyncObject(rows interface{ Scan(...any) error }) (SyncObject, error) {
	var object SyncObject
	var value []byte
	err := rows.Scan(&object.Kind, &object.ID, &object.BotID, &object.ConversationID, &object.Position,
		&object.Permission, &object.Revision, &value)
	object.Value = value
	return object, err
}

// SyncReader is scoped to one committed state and exists only during ReadSync.
type SyncReader struct {
	liveRuns []int
	db       *sql.DB
	Sequence int64
	State    *State
}

func (s *Store) ReadSync(fn func(SyncReader) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.checkpointErr != nil {
		return s.checkpointErr
	}
	return fn(SyncReader{db: s.db, Sequence: s.sequence, State: &s.state, liveRuns: s.liveRuns})
}

// ActiveRuns iterates the committed index within ReadSync's read barrier.
func (r SyncReader) ActiveRuns(yield func(Run) bool) {
	for _, i := range r.liveRuns {
		if !yield(r.State.Runs[i]) {
			return
		}
	}
}

func (r SyncReader) Objects(conversation, kind, before string, limit int) ([]SyncObject, error) {
	rows, err := r.db.Query(`SELECT kind,id,bot,conversation,position,permission,revision,value FROM sync_objects
		WHERE conversation=? AND kind=? AND (?='' OR position<?) ORDER BY position DESC LIMIT ?`, conversation, kind, before, before, limit)
	if err != nil {
		return nil, err
	}
	return readSyncObjects(rows)
}

func (r SyncReader) MessageFiles(conversation string, messages []SyncObject) ([]SyncObject, error) {
	var ids []string
	for _, row := range messages {
		var message struct {
			Files []string `json:"files"`
		}
		if err := json.Unmarshal(row.Value, &message); err != nil {
			return nil, err
		}
		ids = append(ids, message.Files...)
	}
	if len(ids) == 0 {
		return []SyncObject{}, nil
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := r.db.Query(`SELECT kind,id,bot,conversation,position,permission,revision,value FROM sync_objects
		WHERE conversation=? AND kind='file' AND id IN (SELECT value FROM json_each(?)) ORDER BY position DESC`, conversation, string(encoded))
	if err != nil {
		return nil, err
	}
	return readSyncObjects(rows)
}

func (r SyncReader) BotPage(authorized []string, after string, limit int) ([]SyncObject, error) {
	ids, err := json.Marshal(authorized)
	if err != nil {
		return nil, err
	}
	rows, err := r.db.Query(`SELECT kind,id,bot,conversation,position,permission,revision,value FROM sync_objects
		WHERE kind='bot' AND id>? AND id IN (SELECT value FROM json_each(?)) ORDER BY id LIMIT ?`, after, string(ids), limit)
	if err != nil {
		return nil, err
	}
	return readSyncObjects(rows)
}

func (r SyncReader) HistoryAt(conversation, message string, limit int) ([]SyncObject, error) {
	rows, err := r.db.Query(`SELECT kind,id,bot,conversation,position,permission,revision,value FROM sync_objects
		WHERE conversation=? AND kind='message' AND position<=(SELECT position FROM sync_objects
			WHERE kind='message' AND id=? AND conversation=?) ORDER BY position DESC LIMIT ?`, conversation, message, conversation, limit)
	if err != nil {
		return nil, err
	}
	return readSyncObjects(rows)
}

func (r SyncReader) Search(bots []string, query string) ([]SyncObject, error) {
	if len(bots) == 0 {
		return []SyncObject{}, nil
	}
	arguments := []any{query}
	for _, bot := range bots {
		arguments = append(arguments, bot)
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(bots)), ",")
	rows, err := r.db.Query(`SELECT kind,id,bot,conversation,position,permission,revision,
		json_object('role',json_extract(value,'$.role'),'text',substr(json_extract(value,'$.text'),
			MAX(1,instr(lower(json_extract(value,'$.text')),lower(?))-55),180))
		FROM sync_objects WHERE kind='message' AND bot IN (`+placeholders+`)
		AND instr(lower(json_extract(value,'$.text')),lower(?)) > 0 ORDER BY created_time DESC,id DESC LIMIT 40`, append(arguments, query)...)
	if err != nil {
		return nil, err
	}
	return readSyncObjects(rows)
}

func (r SyncReader) VisitChanges(conversation string, after, through int64, visit func(SyncObject) error) error {
	var floor int64
	if err := r.db.QueryRow(`SELECT MAX(floor,`+syncLogTimeFloor+`) FROM sync_window WHERE id=1`,
		time.Now().Add(-syncLogAge).Unix()).Scan(&floor); err != nil {
		return err
	}
	if after < floor || after > through || through > r.Sequence || r.Sequence-after > syncLogSequences {
		return ErrSyncContext
	}
	rows, err := r.db.Query(`SELECT kind,id,bot,conversation,position,permission,seq,value FROM sync_changes
		WHERE conversation=? AND seq>? AND seq<=? ORDER BY seq,kind,id LIMIT 5001`, conversation, after, through)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		object, err := readSyncObject(rows)
		if err != nil {
			return err
		}
		if err := visit(object); err != nil {
			return err
		}
	}
	return rows.Err()
}
