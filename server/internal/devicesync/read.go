package devicesync

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"yobo/server/internal/telemetry"

	"yobo/server/internal/app/botconfig"
	"yobo/server/internal/bots"
	"yobo/server/internal/chat"
	"yobo/server/internal/devicesync/internal/protocol"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/engine"
	"yobo/server/internal/routines"
	"yobo/server/internal/state"
)

type Cursor struct {
	EnvironmentID        string `json:"environmentId"`
	DataEpoch            string `json:"dataEpoch"`
	AuthorizationVersion uint64 `json:"authorizationVersion"`
	Scope                string `json:"scope"`
	Sequence             int64  `json:"sequence"`
}

func cursor(r state.SyncReader, scope string, version uint64) Cursor {
	s := r.State.Sync
	return Cursor{s.EnvironmentID, s.DataEpoch, version, scope, r.Sequence}
}

func validCursor(r state.SyncReader, c Cursor, version uint64) bool {
	now := cursor(r, c.Scope, version)
	return now.EnvironmentID == c.EnvironmentID && now.DataEpoch == c.DataEpoch &&
		now.AuthorizationVersion == c.AuthorizationVersion && c.Sequence >= 0 && c.Sequence <= r.Sequence
}

func conversationAccess(st *state.State, d state.SyncDevice, id, permission string) (*chat.Conversation, error) {
	c := st.Conversation(id)
	if c == nil || !allowedBot(st, d, c.BotID, permission) {
		return nil, state.ErrSyncForbidden
	}
	return c, nil
}

type dingTalkConversationSummary struct {
	ID      string `json:"id"`
	Created string `json:"created"`
	Kind    string `json:"kind,omitempty"`
	Name    string `json:"name,omitempty"`
	Sender  string `json:"sender,omitempty"`
}

func dingTalkConversations(st *state.State, bot string) []dingTalkConversationSummary {
	var list []dingTalkConversationSummary
	byID := make(map[string]int)
	for _, c := range st.Conversations {
		if c.BotID == bot && strings.HasPrefix(c.Source, "dingtalk:") {
			byID[c.ID] = len(list)
			list = append(list, dingTalkConversationSummary{ID: c.ID, Created: c.Created})
		}
	}
	if len(list) == 0 {
		return nil
	}
	accounts := make(map[string]*dingtalk.Account, len(st.DingTalkAccounts))
	for i := range st.DingTalkAccounts {
		a := &st.DingTalkAccounts[i]
		accounts[a.ID] = a
	}
	label := func(history dingtalk.ConversationHistory, name string) {
		i, ok := byID[history.ID]
		if !ok || history.Bot != bot || list[i].Kind != "" {
			return
		}
		if history.Kind == "group" {
			if group := accounts[history.AccountID].Group(history.Chat); group != nil && group.Name != "" {
				name = group.Name
			}
		}
		list[i].Kind, list[i].Name, list[i].Sender = history.Kind, name, history.Sender
	}
	for _, history := range st.DingTalkHistory {
		label(history, "")
	}
	for _, receipt := range st.DingTalkReceipts {
		label(receipt.ConversationHistory(), receipt.GroupName)
	}
	slices.SortStableFunc(list, func(a, b dingTalkConversationSummary) int {
		return strings.Compare(b.Created, a.Created)
	})
	return list
}

func (h *Host) shell(w http.ResponseWriter, request *http.Request, p principal, _ []byte) {
	const limit = 30
	after := request.URL.Query().Get("after")
	if len(after) > 512 {
		writeError(w, 400, "invalid_page")
		return
	}
	var result map[string]any
	var agents []string
	if p.Device.PeerGroup != "" {
		agents = h.groupAgents()
	}
	err := h.store.ReadSync(func(r state.SyncReader) error {
		d, ok := p.current(r.State)
		if !ok {
			return state.ErrSyncForbidden
		}
		ids, permissions := visibleBots(r.State, d)
		rows, err := r.BotPage(ids, after, limit+1)
		if err != nil {
			return err
		}
		name := r.State.Sync.Name
		if d.PeerGroup != "" {
			name = r.State.Sync.PeerName
		}
		result = map[string]any{"name": name, "cursor": cursor(r, "", p.Version), "permissions": permissions, "environmentPermissions": d.Permissions("")}
		if d.PeerGroup != "" {
			preferred := r.State.Settings.DefaultEngine
			if len(r.State.Bots) != 0 {
				preferred = r.State.Bots[len(r.State.Bots)-1].Engine
			}
			if !slices.Contains(agents, preferred) && len(agents) != 0 {
				preferred = agents[0]
			}
			result["creation"] = map[string]any{"engines": agents, "defaultEngine": preferred}
			result["botGroups"] = bots.OrderedGroups(r.State.BotGroups, r.State.UngroupedIndex)
		}
		if len(rows) > limit {
			rows = rows[:limit]
			result["nextAfter"] = rows[len(rows)-1].ID
		}
		// IDs remain stable while display positions change. A client replays from the first page's cursor.
		slices.SortFunc(rows, func(a, b state.SyncObject) int { return strings.Compare(a.Position, b.Position) })
		result["bots"] = rows
		return nil
	})
	if err != nil {
		commandError(w, err)
		return
	}
	writeJSON(w, 200, result)
}

func (h *Host) search(w http.ResponseWriter, request *http.Request, p principal, _ []byte) {
	query := strings.TrimSpace(request.URL.Query().Get("q"))
	if len(query) < 2 || len(query) > 160 {
		writeError(w, 400, "invalid_search")
		return
	}
	var result []state.SyncObject
	err := h.store.ReadSync(func(s state.SyncReader) error {
		d, ok := p.current(s.State)
		if !ok {
			return state.ErrSyncForbidden
		}
		bots, _ := visibleBots(s.State, d)
		var err error
		result, err = s.Search(bots, query)
		return err
	})
	if err != nil {
		commandError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"messages": result})
}

func visibleBots(st *state.State, d state.SyncDevice) ([]string, map[string][]string) {
	ids := make([]string, 0, len(st.Bots))
	permissions := make(map[string][]string)
	for _, bot := range st.Bots {
		if !allowedBot(st, d, bot.ID, state.SyncView) {
			continue
		}
		ids = append(ids, bot.ID)
		permissions[bot.ID] = d.Permissions(bot.ID)
	}
	return ids, permissions
}

func (h *Host) groupAgents() []string {
	agents := []string{}
	for _, runtime := range h.exec.RuntimeInfos() {
		if runtime.Status == "ready" && runtime.Authenticated && engine.Supported(runtime.Engine) {
			agents = append(agents, runtime.Engine)
		}
	}
	return agents
}

func page(rows []state.SyncObject) ([]state.SyncObject, string) {
	bytes := 0
	for i, row := range rows {
		bytes += len(row.Value) + 350
		if row.TextReference != nil {
			bytes += 160 + len(row.TextReference.Snapshot)
		}
		if i == 50 || i > 0 && bytes > 256<<10 {
			return rows[:i], rows[i-1].Position
		}
	}
	return rows, ""
}

func scopedRoutine(st *state.State, d state.SyncDevice, id string) (*routines.Routine, error) {
	for i := range st.Routines {
		routine := &st.Routines[i]
		if routine.ID == id && !routine.Deleted {
			if routine.EventTrigger != nil && (d.PeerGroup == "" || routine.EventTrigger.DeviceID != st.Sync.EnvironmentID) {
				break
			}
			if c, err := conversationAccess(st, d, routine.ConversationID, state.SyncSend); err == nil && c.Source == "" && c.BotID == routine.BotID {
				return routine, nil
			}
			break
		}
	}
	return nil, state.ErrSyncForbidden
}

type routineConfig struct {
	Name                string `json:"name"`
	Instructions        string `json:"instructions"`
	NameRevision        int    `json:"nameRevision"`
	InstructionRevision int    `json:"instructionRevision"`
}

func visibleRoutineConfig(r *routines.Routine) routineConfig {
	return routineConfig{r.Name, r.Instructions, max(r.NameRevision, 1), max(r.Revision, 1)}
}

func (h *Host) monitoredMessages(w http.ResponseWriter, request *http.Request, p principal, _ []byte) {
	id, query := request.PathValue("id"), request.URL.Query()
	version, err := strconv.ParseUint(query.Get("authorizationVersion"), 10, 64)
	if err != nil || query.Get("dataEpoch") == "" {
		writeError(w, 400, "invalid_request")
		return
	}
	var page state.MonitoredMessagePage
	err = h.store.ReadSync(func(reader state.SyncReader) error {
		d, ok := p.current(reader.State)
		c, err := conversationAccess(reader.State, d, id, state.SyncView)
		if !ok || d.PeerGroup == "" || version != p.Version || err != nil || c.Source != "" {
			return state.ErrSyncForbidden
		}
		if query.Get("dataEpoch") != reader.State.Sync.DataEpoch {
			return state.ErrSyncEpoch
		}
		page = reader.State.MonitoredMessages(id, query.Get("routine"), query.Get("before"))
		return nil
	})
	if err != nil {
		commandError(w, err)
		return
	}
	writeJSON(w, 200, page)
}

func (h *Host) routineConfig(w http.ResponseWriter, request *http.Request, p principal, _ []byte) {
	var config routineConfig
	err := h.store.ReadSync(func(reader state.SyncReader) error {
		d, ok := p.current(reader.State)
		if !ok {
			return state.ErrSyncForbidden
		}
		routine, err := scopedRoutine(reader.State, d, request.PathValue("id"))
		if err != nil {
			return err
		}
		config = visibleRoutineConfig(routine)
		return nil
	})
	if err != nil {
		commandError(w, err)
		return
	}
	writeJSON(w, 200, config)
}

func visibleBotConfig(st *state.State, d state.SyncDevice, id string) map[string]any {
	bot := st.Bot(id)
	configure, manage := d.Has(id, state.SyncConfigure), d.Has(id, state.SyncManageBot)
	if bot == nil || !configure && !manage {
		return nil
	}
	revision := st.Sync.BotConfigRevision(id)
	visible := map[string]any{"engine": bot.Engine, "model": bot.Model}
	if configure {
		visible["instructions"] = bot.Instructions
		visible["editIdentity"] = true
		visible["reasoningEffort"] = bot.ReasoningEffort
		visible["serviceTier"] = bot.ServiceTier
	} else {
		revision.Instructions = 0
	}
	if manage && engine.SupportsApprovalModes(bot.Engine) {
		visible["approvalMode"] = botconfig.ApprovalMode(*bot)
	}
	visible["revisions"] = revision
	return visible
}

type editBase struct {
	MessageID      string `json:"messageId"`
	MessageVersion string `json:"messageVersion"`
	TailVersion    string `json:"tailVersion"`
}

func visibleConversationView(v state.ConversationView, canSend bool) state.ConversationView {
	if !canSend {
		v.EditMessageID, v.EditHarness, v.StopVersion = "", "", ""
		v.EditBlocked, v.Stopping = false, false
	}
	return v
}

func conversationEditBase(st *state.State, conversationID string) *editBase {
	// Match rewindMessage's ordering and ignore read acknowledgements.
	tail := sha256.New()
	for i := len(st.Messages) - 1; i >= 0; i-- {
		message := st.Messages[i]
		if message.ConversationID != conversationID {
			continue
		}
		message.Unread = false
		body, _ := json.Marshal(message)
		if message.Role == "user" && message.ExchangeKind == "" {
			if message.Historical {
				return nil
			}
			return &editBase{MessageID: message.ID, MessageVersion: digest(body), TailVersion: hex.EncodeToString(tail.Sum(nil))}
		}
		_, _ = tail.Write(body)
		_, _ = tail.Write([]byte{'\n'})
	}
	return nil
}

func (h *Host) detail(w http.ResponseWriter, request *http.Request, p principal, _ []byte) {
	h.conversation(w, request, p, false)
}

func (h *Host) conversationModels(w http.ResponseWriter, request *http.Request, p principal, _ []byte) {
	id, name := request.PathValue("id"), request.PathValue("engine")
	if !engine.Supported(name) {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	checkAccess := func() error {
		return h.store.ReadSync(func(r state.SyncReader) error {
			d, ok := p.current(r.State)
			c, err := conversationAccess(r.State, d, id, state.SyncConfigure)
			if !ok || err != nil || c.Source != "" || r.State.MigrationLocked(c.BotID) {
				return state.ErrSyncForbidden
			}
			return nil
		})
	}
	if err := checkAccess(); err != nil {
		commandError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), 10*time.Second)
	defer cancel()
	models, modelErr := h.exec.Models(ctx, name)
	runtimes := make(map[string]string)
	for _, info := range h.exec.RuntimeInfos() {
		runtimes[info.Engine] = info.Status
	}
	if err := checkAccess(); err != nil {
		commandError(w, err)
		return
	}
	if modelErr != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error": "model_catalog_unavailable", "current": map[string]any{"runtimes": runtimes},
		})
		return
	}
	if models == nil {
		models = []engine.ModelOption{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": models, "runtimes": runtimes})
}

func (h *Host) history(w http.ResponseWriter, request *http.Request, p principal, _ []byte) {
	h.conversation(w, request, p, true)
}

// Correlation is a response field scoped to the originating device. The shared
// projection, stored snapshots, and history handed to other devices omit it.
func messageCommandIDs(st *state.State, deviceID string) func([]state.SyncObject) {
	var byMessage map[string]state.SyncReceipt
	return func(rows []state.SyncObject) {
		for i := range rows {
			row := &rows[i]
			if row.Kind != "message" || len(row.Value) == 0 {
				continue
			}
			if byMessage == nil {
				byMessage = make(map[string]state.SyncReceipt)
				for _, receipt := range st.Sync.Receipts {
					if receipt.OriginDeviceID == deviceID && receipt.MessageID != "" {
						byMessage[receipt.MessageID] = receipt
					}
				}
			}
			if receipt, ok := byMessage[row.ID]; ok && receipt.ConversationID == row.ConversationID && receipt.CommittedCursor <= row.Revision {
				row.CommandID = receipt.CommandID
			}
		}
	}
}

const historyViewTokenPrefix = "view:"

func (h *Host) conversation(w http.ResponseWriter, request *http.Request, p principal, history bool) {
	id, before := request.PathValue("id"), request.URL.Query().Get("before")
	at := request.URL.Query().Get("at")
	if at != "" && (!history || before != "" || len(at) > 128 || !safeToken(at)) {
		writeError(w, 400, "invalid_request")
		return
	}
	var viewID string
	if history && strings.HasPrefix(before, historyViewTokenPrefix) {
		var found bool
		viewID, before, found = strings.Cut(strings.TrimPrefix(before, historyViewTokenPrefix), ":")
		if !found || viewID == "" || len(viewID) > 128 || !safeToken(viewID) || before == "" {
			writeError(w, 400, "invalid_page")
			return
		}
	}
	var result map[string]any
	err := h.store.ReadSync(func(r state.SyncReader) error {
		d, ok := p.current(r.State)
		c, err := conversationAccess(r.State, d, id, state.SyncView)
		if !ok || err != nil {
			return state.ErrSyncForbidden
		}
		var rows []state.SyncObject
		var view state.SyncHistory
		if viewID != "" {
			view, err = r.History(viewID, d.ID, id)
			if err != nil {
				return err
			}
			if !view.View {
				return state.ErrSyncSnapshotExpired
			}
			rows, err = r.HistoryPage(view.ID, before, 51)
		} else if at != "" {
			rows, err = r.HistoryAt(id, at, 51)
			if err == nil && len(rows) == 0 {
				return state.ErrSyncForbidden
			}
		} else {
			rows, err = r.Objects(id, "message", before, 51)
		}
		if err != nil {
			return err
		}
		if request.URL.Query().Get("text_refs") == "1" {
			if err := projectMessageText(rows, view.ID, false); err != nil {
				return err
			}
		}
		rows, next := page(rows)
		if history && at == "" && next != "" {
			if view.ID == "" {
				view, err = r.CreateHistoryView(d.ID, id, before, rows[0].Position)
				if err != nil {
					return err
				}
			}
			next = historyViewTokenPrefix + view.ID + ":" + next
		}
		if view.ID != "" {
			if err := r.RenewHistory(view); err != nil {
				return err
			}
			for _, row := range rows {
				if row.TextReference != nil {
					row.TextReference.Snapshot = view.ID
				}
			}
		}
		position := cursor(r, id, p.Version)
		if view.ID != "" {
			position.Sequence = view.Sequence
		}
		slices.Reverse(rows)
		messageCommandIDs(r.State, d.ID)(rows)
		result = map[string]any{"cursor": position, "messages": rows, "before": next}
		if d.Has(c.BotID, state.SyncFiles) {
			attached, err := r.MessageFiles(id, rows)
			if err != nil {
				return err
			}
			if !history {
				latest, err := r.Objects(id, "file", "", 100)
				if err != nil {
					return err
				}
				seen := make(map[string]bool, len(attached))
				for _, row := range attached {
					seen[row.ID] = true
				}
				for _, row := range latest {
					if !seen[row.ID] {
						attached = append(attached, row)
					}
				}
			}
			result["files"] = attached
		}
		if history {
			return nil
		}
		result["botId"] = c.BotID
		result["view"] = visibleConversationView(r.State.ConversationViews()[id], d.Has(c.BotID, state.SyncSend))
		if chats := dingTalkConversations(r.State, c.BotID); len(chats) > 0 {
			result["dingTalkConversations"] = chats
		}
		ref, label := workspaceTarget(r.State, c)
		result["workspaceRef"] = ref
		if c.Source == "" && label != "" && d.Has(c.BotID, state.SyncSend) {
			result["workspaceLabel"] = label
		}
		result["executionRevision"] = r.State.Sync.Revision(id)
		result["executionPaused"] = r.State.EnvironmentHold != ""
		result["permissions"] = d.Permissions(c.BotID)
		if r.State.MigrationLocked(c.BotID) {
			permissions := []string{state.SyncView}
			if d.Has(c.BotID, state.SyncFiles) {
				permissions = append(permissions, state.SyncFiles)
			}
			result["permissions"] = permissions
		}
		result["needsWorkdir"] = c.NeedsWorkdir
		result["channel"] = c.Source != ""
		if c.Source == "" && !r.State.MigrationLocked(c.BotID) {
			if config := visibleBotConfig(r.State, d, c.BotID); config != nil {
				result["botConfig"] = config
			}
		}
		if c.Source == "" && d.Has(c.BotID, state.SyncSend) && !r.State.MigrationLocked(c.BotID) {
			if base := conversationEditBase(r.State, id); base != nil {
				result["editBase"] = base
			}
		}
		for kind, permission := range map[string]string{"run": state.SyncView, "work": state.SyncView, "routine": state.SyncView,
			"delivery": state.SyncView, "approval": state.SyncApprove, "connectionRequest": state.SyncApprove,
			"handoff": state.SyncView} {
			if d.Has(c.BotID, permission) {
				objects, err := r.Objects(id, kind, "", 100)
				if err != nil {
					return err
				}
				result[kind+"s"] = objects
			}
		}
		return nil
	})
	if err != nil {
		historyError(w, err)
		return
	}
	writeJSON(w, 200, result)
}

type subscription struct {
	Device    string
	Scopes    []Cursor
	Expires   time.Time
	Multipart bool
	LiveDelta bool
	TextRefs  bool
}

func (h *Host) subscribe(w http.ResponseWriter, request *http.Request, p principal, raw []byte) {
	var input struct {
		Scopes []Cursor `json:"scopes"`
	}
	if decode(raw, &input) != nil || len(input.Scopes) == 0 || len(input.Scopes) > 12 {
		writeError(w, 400, "invalid_request")
		return
	}
	err := h.store.ReadSync(func(r state.SyncReader) error {
		d, ok := p.current(r.State)
		if !ok {
			return state.ErrSyncForbidden
		}
		seen := map[string]bool{}
		for _, c := range input.Scopes {
			if c.Scope != "" {
				if _, err := conversationAccess(r.State, d, c.Scope, state.SyncView); err != nil {
					return err
				}
			}
			if seen[c.Scope] || !validCursor(r, c, p.Version) {
				return errReset
			}
			seen[c.Scope] = true
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errReset) {
			h.metrics.cursorResets.Add(1)
			telemetry.Count("sync", "", "cursor_resets")
		}
		commandError(w, err)
		return
	}
	h.mu.Lock()
	now := time.Now()
	for id, sub := range h.subscriptions {
		if now.After(sub.Expires) {
			delete(h.subscriptions, id)
		}
	}
	if len(h.subscriptions) >= 100 {
		h.mu.Unlock()
		writeError(w, 429, "too_many_subscriptions")
		return
	}
	id := state.ID()
	h.subscriptions[id] = subscription{
		Device: p.Device.ID, Scopes: input.Scopes, Expires: now.Add(30 * time.Second),
		Multipart: request.URL.Query().Get("multipart") == "1", LiveDelta: request.URL.Query().Get("live_delta") == "1",
		TextRefs: request.URL.Query().Get("text_refs") == "1",
	}
	h.mu.Unlock()
	writeJSON(w, 200, map[string]string{"id": id})
}

var errReset = protocol.ErrReset
var errSendBufferOverflow = errors.New("send buffer overflow")

type scopeReplayReset string

func (scopeReplayReset) Error() string { return "reset_required" }

const (
	maxReplayItems     = 5000
	maxReplayBytes     = protocol.MaxReplayBytes
	maxSendBufferBytes = protocol.MaxSendBufferBytes
	maxEventData       = maxSendBufferBytes - 64
)

type batch struct {
	Scope     string             `json:"scope"`
	From      Cursor             `json:"fromCursor"`
	Through   Cursor             `json:"throughCursor"`
	Changes   []state.SyncObject `json:"changes"`
	BotGroups *state.SyncObject  `json:"botGroups,omitempty"`
}

type eventPart = protocol.EventPart

func (h *Host) batches(p principal, scopes []Cursor, through int64, textRefs bool) ([]batch, error) {
	var out []batch
	var itemCount, valueBytes int
	err := h.store.ReadSync(func(r state.SyncReader) error {
		d, ok := p.current(r.State)
		if !ok {
			return state.ErrSyncForbidden
		}
		addCommandIDs := messageCommandIDs(r.State, d.ID)
		for _, from := range scopes {
			if !validCursor(r, from, p.Version) {
				return errReset
			}
			if from.Scope != "" {
				if _, err := conversationAccess(r.State, d, from.Scope, state.SyncView); err != nil {
					return err
				}
			}
			if from.Sequence >= through {
				continue
			}
			rows := []state.SyncObject{}
			var botGroups *state.SyncObject
			visited := 0
			if err := r.VisitChanges(from.Scope, from.Sequence, through, func(row state.SyncObject) error {
				visited++
				if visited > maxReplayItems {
					return errReset
				}
				if row.Kind == "botGroups" && d.PeerGroup != "" {
					botGroups = &row
					return nil
				}
				if !visible(d, row) {
					return nil
				}
				if row.Kind == "conversation" && len(row.Value) > 0 && !d.Has(row.BotID, state.SyncSend) {
					var fields map[string]json.RawMessage
					var view state.ConversationView
					if err := json.Unmarshal(row.Value, &fields); err != nil {
						return err
					}
					if raw := fields["view"]; raw != nil {
						if err := json.Unmarshal(raw, &view); err != nil {
							return err
						}
						fields["view"], _ = json.Marshal(visibleConversationView(view, false))
						row.Value, _ = json.Marshal(fields)
					}
				}
				rows = append(rows, row)
				latest := rows[len(rows)-1:]
				if textRefs {
					if err := projectMessageText(latest, "", false); err != nil {
						return err
					}
				}
				addCommandIDs(latest)
				row = latest[0]
				itemCount++
				valueBytes += len(row.Value) + len(row.CommandID)
				if row.TextReference != nil {
					valueBytes += 160
				}
				if itemCount > maxReplayItems || valueBytes > maxReplayBytes {
					return errReset
				}
				return nil
			}); err != nil {
				return scopeReplayReset(from.Scope)
			}
			next := from
			next.Sequence = through
			out = append(out, batch{Scope: from.Scope, From: from, Through: next, Changes: rows, BotGroups: botGroups})
		}
		return nil
	})
	return out, err
}

func (h *Host) events(w http.ResponseWriter, request *http.Request, p principal, _ []byte) {
	id := request.PathValue("id")
	h.mu.Lock()
	sub := h.subscriptions[id]
	if sub.Device == p.Device.ID {
		delete(h.subscriptions, id)
	}
	h.mu.Unlock()
	if sub.Device != p.Device.ID || time.Now().After(sub.Expires) {
		writeError(w, 404, "subscription_expired")
		return
	}
	changes, unsubscribe := h.store.Subscribe()
	defer unsubscribe()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	controller := http.NewResponseController(w)
	send := func(name string, body func(io.Writer) error) error {
		_ = controller.SetWriteDeadline(time.Now().Add(4 * time.Second))
		_, err := io.WriteString(w, "event: "+name+"\ndata: ")
		if err == nil {
			err = body(w)
		}
		if err == nil {
			_, err = io.WriteString(w, "\n\n")
		}
		if err == nil {
			err = controller.Flush()
		}
		if err != nil {
			if errors.Is(err, os.ErrDeadlineExceeded) {
				h.metrics.writeTimeouts.Add(1)
				telemetry.Count("sync", "", "write_timeouts")
			}
			return err
		}
		_ = controller.SetWriteDeadline(time.Time{})
		return nil
	}
	sendBytes := func(name string, data []byte) error {
		return send(name, func(w io.Writer) error {
			_, err := w.Write(data)
			return err
		})
	}
	errAccessChanged := errors.New("stream access changed")
	checkAccess := func() error {
		return h.store.ReadSync(func(r state.SyncReader) error {
			if _, ok := p.current(r.State); !ok || !validCursor(r, sub.Scopes[0], p.Version) {
				return errAccessChanged
			}
			return nil
		})
	}
	sendEvent := func(name string, payload streamPayload, size int) error {
		if size <= maxEventData {
			if err := checkAccess(); err != nil {
				return err
			}
			return send(name, func(w io.Writer) error {
				return payload(streamPayloadWriter{
					write: func(data []byte) error {
						_, err := w.Write(data)
						return err
					},
					noteBuffer: h.metrics.noteSendBufferBytes,
				})
			})
		}
		if !sub.Multipart {
			return errSendBufferOverflow
		}
		partName := name + "_part"
		return payload.writeParts(size, h.metrics.noteSendBufferBytes, func(part []byte) error {
			if err := checkAccess(); err != nil {
				return err
			}
			return sendBytes(partName, part)
		})
	}
	resetScope := func(scope string) {
		if len(scope) > (maxEventData-32)/6 {
			_ = sendBytes("reset_required", []byte("{}"))
			return
		}
		data, _ := json.Marshal(map[string]string{"scope": scope})
		_ = sendBytes("reset_required", data)
	}
	resetAfterSendError := func(err error, scope string) {
		switch {
		case errors.Is(err, errAccessChanged):
			h.metrics.authorityResets.Add(1)
			telemetry.Count("sync", "", "authority_resets")
			_ = sendBytes("reset_required", []byte("{}"))
		case errors.Is(err, errReset):
			h.metrics.replayResets.Add(1)
			telemetry.Count("sync", "", "replay_resets")
			resetScope(scope)
		case errors.Is(err, errSendBufferOverflow):
			h.metrics.sendBufferOverflows.Add(1)
			telemetry.Count("sync", "", "buffer_overflows")
			resetScope(scope)
		}
	}
	tick := time.NewTicker(350 * time.Millisecond)
	defer tick.Stop()
	nextSessionCheck := time.Now().Add(15 * time.Second)
	lastLive := map[string][]liveRun{}
	liveRevisions := map[string]int64{}
	var detailScopes []string
	for _, scope := range sub.Scopes {
		if scope.Scope != "" {
			detailScopes = append(detailScopes, scope.Scope)
		}
	}
	initial := true
	for {
		var runs []state.Run
		var seq int64
		var windows map[string]chat.ReplyWindow
		var progress map[string][]chat.ProgressStep
		if len(detailScopes) > 0 {
			seq, runs, windows, progress = h.exec.CaptureSyncLive(detailScopes)
		} else {
			_ = h.store.ReadSync(func(r state.SyncReader) error { seq = r.Sequence; return nil })
		}
		if initial {
			var lag int64
			for _, scope := range sub.Scopes {
				lag = max(lag, seq-scope.Sequence)
			}
			if lag > 0 {
				h.metrics.resumedStreams.Add(1)
				telemetry.Count("sync", "", "resumes")
				h.metrics.noteCursorLag(lag)
			}
		}
		batches, err := h.batches(p, sub.Scopes, seq, sub.TextRefs)
		if err != nil {
			if errors.Is(err, state.ErrStoreCheckpoint) {
				return
			}
			var scoped scopeReplayReset
			if errors.As(err, &scoped) {
				resetAfterSendError(errReset, string(scoped))
				return
			}
			if errors.Is(err, state.ErrSyncForbidden) {
				h.metrics.authorityResets.Add(1)
				telemetry.Count("sync", "", "authority_resets")
			} else {
				h.metrics.replayResets.Add(1)
				telemetry.Count("sync", "", "replay_resets")
			}
			_ = sendBytes("reset_required", []byte("{}"))
			return
		}
		sizes := make([]int, len(batches))
		replayBytes, oversized := 0, -1
		for i, batch := range batches {
			size, err := streamPayload(batch.writePayload).size(maxReplayBytes-replayBytes, h.metrics.noteSendBufferBytes)
			if err != nil {
				resetAfterSendError(err, batch.Scope)
				return
			}
			if !sub.Multipart && size > maxEventData && oversized < 0 {
				oversized = i
			}
			sizes[i] = size
			replayBytes += size
		}
		if oversized >= 0 {
			resetAfterSendError(errSendBufferOverflow, batches[oversized].Scope)
			return
		}
		for i, batch := range batches {
			if err := sendEvent("commit", batch.writePayload, sizes[i]); err != nil {
				resetAfterSendError(err, batch.Scope)
				return
			}
			if initial {
				h.metrics.replayedBytes.Add(uint64(sizes[i]))
			}
			for i := range sub.Scopes {
				if batch.Scope == sub.Scopes[i].Scope {
					sub.Scopes[i] = batch.Through
				}
			}
		}
		if initial && len(batches) == 0 && len(detailScopes) == 0 {
			if err := checkAccess(); err != nil {
				resetAfterSendError(err, "")
				return
			}
			if sendBytes("heartbeat", []byte("{}")) != nil {
				return
			}
		}
		initial = false
		runScopes := make(map[string]string, len(runs))
		for _, run := range runs {
			runScopes[run.ID] = run.ConversationID
		}
		for _, scope := range sub.Scopes {
			if scope.Scope == "" {
				continue
			}
			live := []liveRun{}
			for _, run := range runs {
				if run.ConversationID != scope.Scope {
					continue
				}
				steps := progress[run.ID]
				for i := range steps {
					// Paired devices can show chat progress notes. Tool targets stay on the host.
					if p.Device.PeerGroup == "" || steps[i].Kind != "note" {
						steps[i].Target = ""
					}
				}
				window := windows[run.ID]
				var parentID string
				if runScopes[run.ParentID] == scope.Scope {
					parentID = run.ParentID
				}
				live = append(live, liveRun{RunID: run.ID, ParentID: parentID, AttemptEpoch: run.AttemptEpoch, Text: window.Text, Position: window.Position,
					Worker: run.Role == "worker" || run.Phase == "worker",
					Status: run.Status, Steps: steps, StartByte: window.StartByte, FromByte: window.StartByte,
					ThroughByte: window.StartByte + len(window.Text)})
			}
			event, changed := liveUpdates(lastLive[scope.Scope], live)
			if changed == nil {
				continue
			}
			if !sub.LiveDelta {
				event, changed = "live_snapshot", live
			}
			liveRevisions[scope.Scope]++
			frame := outgoingLiveFrame{Scope: scope.Scope, LiveRevision: liveRevisions[scope.Scope], Runs: changed}
			payload := streamPayload(frame.writePayload)
			size, err := payload.size(maxReplayBytes, h.metrics.noteSendBufferBytes)
			if err != nil {
				resetAfterSendError(err, scope.Scope)
				return
			}
			if err := sendEvent(event, payload, size); err != nil {
				resetAfterSendError(err, scope.Scope)
				return
			}
			lastLive[scope.Scope] = live
		}
		if time.Now().After(nextSessionCheck) {
			if sendBytes("heartbeat", []byte("{}")) != nil {
				return
			}
			nextSessionCheck = time.Now().Add(15 * time.Second)
		}
		select {
		case <-request.Context().Done():
			return
		case <-changes:
		case <-tick.C:
		}
	}
}

func (h *Host) download(w http.ResponseWriter, request *http.Request, p principal, _ []byte) {
	id, checksum := request.PathValue("id"), request.PathValue("version")
	snapshot := request.URL.Query().Get("snapshot")
	conversation := request.URL.Query().Get("conversation")
	var name string
	var content []byte
	var file state.StoredFile
	key := downloadVersionKey{id: id, checksum: checksum, snapshot: snapshot}
	permitted := func(r state.SyncReader, conversation string) (state.SyncDevice, error) {
		d, ok := p.current(r.State)
		if !ok {
			return d, state.ErrSyncForbidden
		}
		_, err := conversationAccess(r.State, d, conversation, state.SyncFiles)
		return d, err
	}
	err := h.store.ReadSync(func(r state.SyncReader) error {
		key.epoch = r.State.Sync.DataEpoch
		if snapshot != "" {
			d, err := permitted(r, conversation)
			if err != nil {
				return err
			}
			view, err := r.History(snapshot, d.ID, conversation)
			if err != nil {
				return err
			}
			if !view.Files {
				return state.ErrSyncForbidden
			}
			retained, cached := h.downloadVersions.find(key)
			fileName, fileContent, err := r.HistoryFile(view, id, checksum, !cached)
			if err != nil {
				return err
			}
			if cached {
				fileContent = retained.content
			} else {
				h.downloadVersions.remember(key, &downloadVersion{content: fileContent})
			}
			name, content = fileName, fileContent
			return r.RenewHistory(view)
		}
		if conversation != "" {
			if _, err := permitted(r, conversation); err != nil {
				return err
			}
		}
		for _, candidate := range r.State.Files {
			if candidate.ID == id && candidate.Checksum == checksum && (conversation == "" || candidate.ConversationID == conversation) {
				if _, err := permitted(r, candidate.ConversationID); err != nil {
					return err
				}
				file, name, conversation = candidate, candidate.Name, candidate.ConversationID
				return nil
			}
		}
		if conversation != "" {
			return state.ErrSyncFileMissing
		}
		return state.ErrSyncForbidden
	})
	if err != nil {
		if errors.Is(err, state.ErrSyncFileMissing) {
			writeError(w, 404, err.Error())
		} else {
			historyError(w, err)
		}
		return
	}
	if snapshot == "" {
		key.path = file.LocalPath
		content, err = h.downloadVersions.live(key, file)
		if errors.Is(err, state.ErrSyncFileMissing) {
			writeError(w, 404, err.Error())
			return
		}
		if err != nil {
			writeError(w, 409, err.Error())
			return
		}
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("ETag", fmt.Sprintf("%q", checksum))
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(15 * time.Second))
	reader := &scopedReader{ReadSeeker: bytes.NewReader(content), permitted: func() bool {
		err := h.store.ReadSync(func(r state.SyncReader) error {
			if r.State.Sync.DataEpoch != key.epoch {
				return state.ErrSyncForbidden
			}
			d, err := permitted(r, conversation)
			if err != nil || snapshot == "" {
				return err
			}
			_, err = r.History(snapshot, d.ID, conversation)
			return err
		})
		return err == nil && request.Context().Err() == nil
	}}
	http.ServeContent(w, request, name, time.Time{}, reader)
}

type scopedReader struct {
	io.ReadSeeker
	permitted func() bool
}

func (r *scopedReader) Read(data []byte) (int, error) {
	if !r.permitted() {
		return 0, state.ErrSyncForbidden
	}
	return r.ReadSeeker.Read(data)
}
