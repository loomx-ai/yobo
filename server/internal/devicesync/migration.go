package devicesync

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"yobo/server/internal/app/migration"
	"yobo/server/internal/bots"
	peerclient "yobo/server/internal/devicesync/client"
	membership "yobo/server/internal/devicesync/group"
	"yobo/server/internal/engine"
	"yobo/server/internal/state"
)

type migrationRequest struct {
	Bot             string `json:"botId"`
	Target          string `json:"targetEnvironmentId"`
	Preflight       bool   `json:"preflight,omitempty"`
	Cancel          bool   `json:"cancel,omitempty"`
	IncludeDingTalk bool   `json:"includeDingTalk,omitempty"`
	Engine          string `json:"engine,omitempty"`
	Model           string `json:"model,omitempty"`
}

type migrationResult struct {
	ID       string                   `json:"id,omitempty"`
	Phase    string                   `json:"phase,omitempty"`
	Error    string                   `json:"error,omitempty"`
	Routines int                      `json:"routines"`
	Target   state.MigrationAddress   `json:"target"`
	DingTalk bool                     `json:"dingTalk,omitempty"`
	Runtime  *migrationRuntimeChoices `json:"runtime,omitempty"`
}

type migrationTransfer struct {
	Migration      state.Migration        `json:"migration"`
	Offset         int64                  `json:"offset,omitempty"`
	Chunk          []byte                 `json:"chunk,omitempty"`
	DingTalkSecret string                 `json:"dingTalkSecret,omitempty"`
	RuntimeProbe   *migrationRuntimeProbe `json:"runtimeProbe,omitempty"`
}

type migrationReply struct {
	Phase            string                   `json:"phase,omitempty"`
	Epoch            string                   `json:"epoch,omitempty"`
	Offset           int64                    `json:"offset,omitempty"`
	Prepared         string                   `json:"prepared,omitempty"`
	DingTalk         bool                     `json:"dingTalk,omitempty"`
	BotGroup         bool                     `json:"botGroup,omitempty"`
	DingTalkHistory  bool                     `json:"dingTalkHistory,omitempty"`
	Online           string                   `json:"online,omitempty"`
	RuntimeSelection bool                     `json:"runtimeSelection,omitempty"`
	Runtime          *migrationRuntimeChoices `json:"runtime,omitempty"`
}

type migrationRemoteError struct {
	status int
	code   string
}

func (e *migrationRemoteError) Error() string { return e.code }

func migrationError(w http.ResponseWriter, err error) {
	var remote *migrationRemoteError
	switch {
	case errors.As(err, &remote):
		writeError(w, remote.status, remote.code)
	case errors.Is(err, state.ErrStoreCheckpoint):
		writeError(w, 503, "host_storage_unavailable")
	case errors.Is(err, state.ErrSyncForbidden):
		writeError(w, 403, err.Error())
	default:
		writeError(w, 409, err.Error())
	}
}

func (h *Host) localMigrationRequest(w http.ResponseWriter, r *http.Request) {
	h.migrationRequest(w, r, nil)
}

func (h *Host) remoteMigrationRequest(w http.ResponseWriter, r *http.Request, p principal, raw []byte) {
	if p.Device.PeerGroup == "" {
		writeError(w, 403, "access_revoked")
		return
	}
	// Authentication already consumed the signed body.
	r.Body = io.NopCloser(bytes.NewReader(raw))
	h.migrationRequest(w, r, &p)
}

func (h *Host) migrationRequest(w http.ResponseWriter, r *http.Request, p *principal) {
	id := r.PathValue("id")
	if !isHexID(id, 16) {
		writeError(w, 400, "invalid_request")
		return
	}
	authorized := func(st *state.State) bool {
		if p == nil {
			return true
		}
		_, ok := p.current(st)
		return ok
	}
	if h.exec.HostHandover() && r.Method != http.MethodGet {
		writeError(w, 503, "host_switching")
		return
	}
	st, _ := h.store.ReadOnly()
	if !authorized(&st) {
		writeError(w, 403, "access_revoked")
		return
	}
	prior, existing := st.Sync.Migrations[id]
	existing = existing && prior.Source.Environment == st.Sync.EnvironmentID
	if r.Method == http.MethodGet {
		if !existing {
			writeError(w, 404, "migration_not_found")
			return
		}
		if (prior.Phase == "decided" || prior.Phase == "transferring") && st.MigrationOwner(prior.Source.Bot, prior.Source.Conversation).Phase == "recovery" ||
			prior.Phase == "decided" && !h.migrationBindingsCurrent(&st, prior, true) {
			prior.Phase = "recovery"
		}
		writeJSON(w, 200, migrationResult{ID: id, Phase: prior.Phase, Error: prior.Error, Target: prior.Target, DingTalk: prior.DingTalk.Account != ""})
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, 405, "invalid_request")
		return
	}
	var in migrationRequest
	raw, err := body(w, r)
	if err != nil || decode(raw, &in) != nil {
		writeError(w, 400, "invalid_request")
		return
	}
	if in.Cancel {
		if !existing {
			writeError(w, 404, "migration_not_found")
			return
		}
		if err := h.cancelMigration(id, "", authorized); err != nil {
			migrationError(w, err)
			return
		}
		writeJSON(w, 200, migrationResult{ID: id, Phase: "cancelled", DingTalk: prior.DingTalk.Account != ""})
		return
	}
	if in.Bot == "" || !safeToken(in.Bot) || !isHexID(in.Target, 16) || in.Target == st.Sync.EnvironmentID {
		writeError(w, 400, "invalid_request")
		return
	}
	if (in.Engine != "" && !engine.Supported(in.Engine)) || !validMigrationModel(in.Model) || in.Engine != "" && in.Model != "" {
		writeError(w, 400, "invalid_request")
		return
	}
	if existing {
		if prior.Source.Bot != in.Bot || prior.Target.Environment != in.Target {
			writeError(w, 409, "command_conflict")
			return
		}
		writeJSON(w, 200, migrationResult{ID: id, Phase: prior.Phase, Error: prior.Error, Target: prior.Target, DingTalk: prior.DingTalk.Account != ""})
		return
	}
	if err := h.checkMigrationIdle(&st, in.Bot, nil); err != nil {
		migrationError(w, err)
		return
	}
	c := st.MainConversation(in.Bot)
	bot := st.Bot(in.Bot)
	runtime := migrationRuntimeProbe{Engine: bot.Engine, Model: bot.Model}
	o := st.MigrationOwner(in.Bot, c.ID)
	botGroup := migrationBotGroup(&st, in.Bot)
	robot, _ := st.MigrationDingTalk(in.Bot)
	if robot.Account != "" {
		if !in.Preflight && !in.IncludeDingTalk {
			migrationError(w, state.ErrMigrationDingTalkConfirmation)
			return
		}
		if h.DingTalk == nil {
			migrationError(w, state.ErrMigrationDingTalkCredentials)
			return
		}
		if _, err := h.DingTalk.MigrationCredential(robot); err != nil {
			migrationError(w, err)
			return
		}
	}
	m := state.Migration{ID: id, Identity: o.Identity, Version: o.Version + 1, Source: o.Address,
		Target:      state.MigrationAddress{Environment: in.Target, Bot: migration.MappedID(id, "bot", in.Bot), Conversation: migration.MappedID(id, "conversation", c.ID)},
		SourceEpoch: st.Sync.DataEpoch, PriorProof: o.Proof, Phase: "transferring", DingTalk: robot, BotGroup: botGroup,
		DingTalkHistory: robot.Account != ""}
	ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
	defer cancel()
	peer, contact, err := h.connectMigrationPeer(ctx, in.Target, &st)
	if err != nil {
		migrationError(w, err)
		return
	}
	defer peer.client.CloseIdleConnections()
	m.Group, m.SourceGrant, m.TargetGrant = contact.ledger.ID, contact.self, contact.grant
	out, err := peer.preflight(ctx, m, runtime)
	if err != nil || out.Epoch == "" {
		if err == nil {
			err = state.ErrSyncEpoch
		}
		migrationError(w, err)
		return
	}
	m.TargetEpoch = out.Epoch
	selection, validSelection := out.Runtime.selection(in.Engine, in.Model)
	if !out.RuntimeSelection && (in.Engine != "" || in.Model != "") {
		migrationError(w, &migrationRemoteError{409, "migration_needs_update"})
		return
	}
	m.Runtime = selection
	count := st.MigrationRoutineCount(in.Bot)
	err = h.withMigrationExecution(func(running func(string) bool) error {
		check := func(st *state.State) error {
			if !authorized(st) || !h.migrationBindingsCurrent(st, m, true) {
				return state.ErrSyncForbidden
			}
			if prior, ok := st.Sync.Migrations[id]; ok {
				if prior.Source != m.Source || prior.Target != m.Target {
					return state.ErrSyncConflict
				}
				m = prior
				return nil
			}
			if err := h.checkMigrationIdle(st, in.Bot, running); err != nil {
				return err
			}
			current := st.MigrationOwner(in.Bot, c.ID)
			currentRobot, _ := st.MigrationDingTalk(in.Bot)
			if !reflect.DeepEqual(current, o) || currentRobot != robot || migrationBotGroup(st, in.Bot) != botGroup {
				return state.ErrSyncConflict
			}
			if bot := st.Bot(in.Bot); bot.Engine != runtime.Engine || bot.Model != runtime.Model {
				return errMigrationRuntimeChanged
			}
			count = st.MigrationRoutineCount(in.Bot)
			if !in.Preflight && validSelection {
				o.Phase, o.MigrationID = "frozen", id
				st.SetMigrationOwner(in.Bot, o)
				st.SaveMigration(m)
			}
			return nil
		}
		if in.Preflight || !validSelection {
			snapshot, _ := h.store.Snapshot()
			return check(&snapshot)
		}
		return h.store.Update("conversation.migration.frozen", c.ID, "", check)
	})
	if err != nil {
		migrationError(w, err)
		return
	}
	result := migrationResult{ID: id, Target: m.Target, Routines: count, DingTalk: m.DingTalk.Account != "", Runtime: out.Runtime}
	if !in.Preflight && validSelection {
		result.Phase = m.Phase
	}
	if !in.Preflight && !validSelection {
		result.Error = errMigrationRuntimeChanged.Error()
	}
	writeJSON(w, 200, result)
}

func migrationBotGroup(st *state.State, bot string) bots.BotGroup {
	if i := bots.GroupIndex(st.BotGroups, st.Bot(bot).GroupID); i >= 0 {
		return st.BotGroups[i]
	}
	return bots.BotGroup{}
}

func (h *Host) withMigrationExecution(check func(func(string) bool) error) error {
	if execution, ok := h.exec.(interface {
		WithMigrationExecution(func(func(string) bool) error) error
	}); ok {
		return execution.WithMigrationExecution(check)
	}
	return check(nil)
}

func (h *Host) checkMigrationIdle(st *state.State, bot string, running func(string) bool) error {
	if err := st.MigrationBlocker(bot); err != nil {
		return err
	}
	if running != nil {
		for run := range st.MigrationRelatedRuns(bot) {
			if running(run) {
				return state.ErrMigrationBusy
			}
		}
	}
	return nil
}

func (h *Host) migrationBindingsCurrent(st *state.State, m state.Migration, source bool) bool {
	local, remote, localGrant, remoteGrant, epoch := m.Target, m.Source, m.TargetGrant, m.SourceGrant, m.TargetEpoch
	if source {
		local, remote, localGrant, remoteGrant, epoch = m.Source, m.Target, m.SourceGrant, m.TargetGrant, m.SourceEpoch
	}
	g := h.group.authority.Load()
	if g == nil || st.Sync.PeerGroupID == "" || st.Sync.PeerGroupID != m.Group ||
		st.Sync.EnvironmentID != local.Environment || (epoch != "" && epoch != st.Sync.DataEpoch) || g.self != localGrant {
		return false
	}
	for _, d := range g.grants {
		if d.PeerEnvironment == remote.Environment && d.ShareEpoch == remoteGrant && d.PeerGroup == m.Group {
			return true
		}
	}
	return false
}

func (h *Host) cancelMigration(id, reason string, authorized func(*state.State) bool) error {
	return h.store.Update("conversation.migration.cancelled", "", "", func(st *state.State) error {
		m, ok := st.Sync.Migrations[id]
		if !ok || m.Source.Environment != st.Sync.EnvironmentID || (authorized != nil && !authorized(st)) {
			return state.ErrSyncForbidden
		}
		if m.Phase == "cancelled" {
			return nil
		}
		if m.Phase != "transferring" {
			return state.ErrMigrationLocked
		}
		o := st.Sync.MigrationOwners[m.Source.Bot]
		if o.Phase != "frozen" || o.MigrationID != id || st.Sync.DataEpoch != m.SourceEpoch {
			return state.ErrMigrationLocked
		}
		o.Phase, o.MigrationID = "active", ""
		st.SetMigrationOwner(m.Source.Bot, o)
		m.Phase, m.Error = "cancelled", reason
		st.SaveMigration(m)
		return nil
	})
}

type migrationPeer struct {
	client *http.Client
	route  string
	member *membership.Member
	self   state.SyncDevice
	key    ed25519.PrivateKey
}

func (h *Host) connectMigrationPeer(ctx context.Context, target string, st *state.State) (migrationPeer, groupContact, error) {
	var peer migrationPeer
	group := h.group.authority.Load()
	if group == nil || group.caches[target] == "" || st.Sync.PeerGroupID == "" {
		return peer, groupContact{}, state.ErrSyncForbidden
	}
	contacts := h.groupContacts(group.caches[target], target)
	if len(contacts) != 1 {
		return peer, groupContact{}, state.ErrSyncForbidden
	}
	c := contacts[0]
	d, certificate, route, err := h.connectGroupPeer(ctx, c)
	if err != nil {
		return peer, c, &migrationRemoteError{502, "connection_failed"}
	}
	if !d.Migration {
		return peer, c, &migrationRemoteError{409, "migration_needs_update"}
	}
	self := groupDevice(c.ledger, c.self)
	key, err := h.desktopDeviceKey("lan-group:" + self.PeerEnvironment)
	if err != nil || encoding.EncodeToString(key.Public().(ed25519.PublicKey)) != self.PublicKey {
		return peer, c, errors.New("device_key_unavailable")
	}
	return migrationPeer{peerclient.PinLAN(h.groupLAN, certificate), route, c.ledger.ByID[c.grant].Member, self, key}, c, nil
}

func (p migrationPeer) send(ctx context.Context, action string, transfer migrationTransfer) (migrationReply, error) {
	var result migrationReply
	raw, err := json.Marshal(transfer)
	if err != nil {
		return result, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, p.route+"/sync/v1/migration-transfer/"+action, bytes.NewReader(raw))
	if err != nil {
		return result, err
	}
	r.Header.Set("Content-Type", "application/json")
	res, err := p.client.Do(peerclient.SignRequest(r, p.member.ID, raw, p.self, p.key))
	if err != nil {
		return result, &migrationRemoteError{502, "connection_failed"}
	}
	defer res.Body.Close()
	decoder := json.NewDecoder(io.LimitReader(res.Body, 256<<10))
	if res.StatusCode != 200 {
		var failure struct{ Error string }
		if decoder.Decode(&failure) != nil || failure.Error == "" {
			failure.Error = "connection_failed"
		}
		if transfer.Migration.DingTalk.Account != "" {
			switch failure.Error {
			case "connection_failed", "access_revoked", "host_switching", "host_storage_unavailable", "invalid_request",
				"command_conflict", "migration_read_only", "migration_needs_update", "migration_no_space",
				"migration_archive_checksum", "migration_invalid_manifest", "migration_dingtalk_credentials",
				"migration_dingtalk_conflict", "migration_dingtalk_connecting", "migration_dingtalk_target_credentials",
				"migration_runtime_changed", "migration_no_usable_agent", "migration_models_unavailable":
			default:
				failure.Error = "connection_failed"
			}
		}
		return result, &migrationRemoteError{res.StatusCode, failure.Error}
	}
	return result, decoder.Decode(&result)
}

func (p migrationPeer) preflight(ctx context.Context, m state.Migration, runtime migrationRuntimeProbe) (migrationReply, error) {
	legacy := m
	legacy.DingTalk = state.MigrationDingTalk{}
	legacy.BotGroup = bots.BotGroup{}
	legacy.DingTalkHistory = false
	out, err := p.send(ctx, "preflight", migrationTransfer{Migration: legacy})
	if err != nil || out.Epoch == "" {
		return out, err
	}
	if (m.DingTalk.Account != "" && !out.DingTalk) || (m.BotGroup.ID != "" && !out.BotGroup) ||
		(m.DingTalkHistory && !out.DingTalkHistory) {
		return out, &migrationRemoteError{409, "migration_needs_update"}
	}
	var probe *migrationRuntimeProbe
	if out.RuntimeSelection && engine.Supported(runtime.Engine) && validMigrationModel(runtime.Model) {
		probe = &runtime
	}
	if probe == nil && m.DingTalk.Account == "" && m.BotGroup.ID == "" {
		return out, nil
	}
	return p.send(ctx, "preflight", migrationTransfer{Migration: m, RuntimeProbe: probe})
}

func migrationProofBytes(purpose string, m state.Migration) []byte {
	m.Phase, m.Error, m.Updated, m.Decision, m.Online = "", "", 0, "", ""
	if purpose == "prepared" {
		m.Prepared = ""
	}
	raw, _ := json.Marshal(m)
	return append([]byte("yobo/migration/1/"+purpose+"\n"), raw...)
}

func (h *Host) signMigration(purpose, environment string, m state.Migration) (string, error) {
	key, err := h.hostKey(environment, false)
	if err != nil {
		return "", err
	}
	return encoding.EncodeToString(ed25519.Sign(key, migrationProofBytes(purpose, m))), nil
}

func verifyMigrationProof(purpose, key, signature string, m state.Migration) bool {
	sig, err := encoding.DecodeString(signature)
	public := publicKey(key)
	return err == nil && len(public) == ed25519.PublicKeySize && ed25519.Verify(public, migrationProofBytes(purpose, m), sig)
}

func migrationArchiveVersion(path string) (int64, string, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer file.Close()
	sum := sha256.New()
	n, err := io.Copy(sum, io.LimitReader(file, migration.MaxBytes+1))
	if n > migration.MaxBytes {
		err = errors.New("The conversation exceeds the migration transfer limit.")
	}
	return n, hex.EncodeToString(sum.Sum(nil)), err
}

func (h *Host) migrationDirectory(role, id string) string {
	return filepath.Join(h.DataDir, "migrations", role, id)
}

func (e *migrationRemoteError) Status() int { return e.status }
func (h *Host) MigrationCoordinator() *migration.Coordinator {
	return &migration.Coordinator{Store: h.store, Revoked: h.migrationGrantRevoked, Prune: h.pruneIncompleteMigration,
		Current: h.migrationBindingsCurrent, Cancel: h.cancelMigration, Transfer: h.transferMigration, Publish: h.publishMigration, Directory: h.migrationDirectory,
		Online: func(m state.Migration) bool {
			return h.DingTalk != nil && h.DingTalk.MigratedRobotStatus(m, migration.DingTalkAccount(m)) == "online"
		},
		RecordOnline: func(m state.Migration) { _, _ = h.recordMigratedDingTalkOnline(m) },
		Abort: func(ctx context.Context, st *state.State, m state.Migration) error {
			peer, _, err := h.connectMigrationPeer(ctx, m.Target.Environment, st)
			if err != nil {
				return err
			}
			defer peer.client.CloseIdleConnections()
			_, err = peer.send(ctx, "abort", migrationTransfer{Migration: m})
			return err
		}}
}
func (h *Host) transferMigration(ctx context.Context, st *state.State, m state.Migration) error {
	path := filepath.Join(h.migrationDirectory("source", m.ID), "archive")
	if m.Checksum == "" {
		b, files, err := migration.Build(st, m, filepath.Join(h.DataDir, "workspace"))
		if err == nil {
			err = os.MkdirAll(filepath.Dir(path), 0700)
		}
		if err == nil {
			err = migration.WriteArchive(path, b, files)
		}
		if err == nil {
			m.Size, m.Checksum, err = migrationArchiveVersion(path)
		}
		if err == nil {
			err = syncMigrationDir(filepath.Dir(path))
		}
		if err != nil {
			var pathError *os.PathError
			if errors.As(err, &pathError) {
				return &migrationRemoteError{409, "migration_source_storage"}
			}
			return &migrationRemoteError{409, err.Error()}
		}
		if err := h.store.Update("conversation.migration.archive", m.Source.Conversation, "", func(st *state.State) error {
			if st.Sync.Migrations[m.ID].Phase != "transferring" || !h.migrationBindingsCurrent(st, m, true) {
				return state.ErrMigrationLocked
			}
			st.SaveMigration(m)
			return nil
		}); err != nil {
			return err
		}
	}
	peer, _, err := h.connectMigrationPeer(ctx, m.Target.Environment, st)
	if err != nil {
		return err
	}
	defer peer.client.CloseIdleConnections()
	out, err := peer.send(ctx, "offer", migrationTransfer{Migration: m})
	if err != nil {
		return err
	}
	if m.DingTalk.Account != "" && !out.DingTalk {
		return &migrationRemoteError{409, "migration_needs_update"}
	}
	if out.Phase != "prepared" {
		file, err := os.Open(path)
		if err != nil {
			return &migrationRemoteError{409, "migration_archive_unavailable"}
		}
		defer file.Close()
		buf := make([]byte, migration.ChunkBytes)
		for offset := out.Offset; offset < m.Size; {
			current, _ := h.store.ReadOnly()
			if current.Sync.Migrations[m.ID].Phase != "transferring" || !h.migrationBindingsCurrent(&current, m, true) {
				return state.ErrMigrationLocked
			}
			if offset < 0 {
				return state.ErrSyncConflict
			}
			n, err := file.ReadAt(buf[:min(int64(len(buf)), m.Size-offset)], offset)
			if err != nil {
				return err
			}
			out, err = peer.send(ctx, "chunk", migrationTransfer{Migration: m, Offset: offset, Chunk: buf[:n]})
			if err != nil {
				return err
			}
			if out.Offset != offset+int64(n) {
				return state.ErrSyncConflict
			}
			offset = out.Offset
		}
		prepare := migrationTransfer{Migration: m}
		if m.DingTalk.Account != "" {
			if h.DingTalk == nil {
				return &migrationRemoteError{409, state.ErrMigrationDingTalkCredentials.Error()}
			}
			current, _ := h.store.ReadOnly()
			if current.Sync.Migrations[m.ID].Phase != "transferring" || !h.migrationBindingsCurrent(&current, m, true) {
				return state.ErrMigrationLocked
			}
			prepare.DingTalkSecret, err = h.DingTalk.MigrationCredential(m.DingTalk)
			if err != nil {
				return &migrationRemoteError{409, state.ErrMigrationDingTalkCredentials.Error()}
			}
		}
		out, err = peer.send(ctx, "prepare", prepare)
		if err != nil {
			return err
		}
	}
	if !verifyMigrationProof("prepared", peer.member.HostKey, out.Prepared, m) {
		return state.ErrSyncConflict
	}
	m.Prepared = out.Prepared
	m.Decision, err = h.signMigration("decision", m.Source.Environment, m)
	if err != nil {
		return err
	}
	err = h.withMigrationExecution(func(running func(string) bool) error {
		return h.store.Update("conversation.migration.decided", m.Source.Conversation, "", func(st *state.State) error {
			return migration.Decide(st, m, h.migrationBindingsCurrent(st, m, true), func() error { return h.checkMigrationIdle(st, m.Source.Bot, running) })
		})
	})
	if err != nil {
		return err
	}
	return h.publishMigration(ctx, st, m)
}

func (h *Host) publishMigration(ctx context.Context, st *state.State, m state.Migration) error {
	if m.DingTalk.Account != "" {
		if h.DingTalk == nil {
			h.recordDingTalkMigrationError(m, state.ErrMigrationDingTalkCredentials.Error())
			return state.ErrMigrationDingTalkCredentials
		}
		if err := h.DingTalk.StopMigratedRobot(ctx, m); err != nil {
			if errors.Is(err, state.ErrMigrationDingTalkCredentials) {
				h.recordDingTalkMigrationError(m, err.Error())
			}
			return err
		}
	}
	peer, _, err := h.connectMigrationPeer(ctx, m.Target.Environment, st)
	if err != nil {
		return err
	}
	defer peer.client.CloseIdleConnections()
	out, err := peer.send(ctx, "publish", migrationTransfer{Migration: m})
	if err != nil {
		var remote *migrationRemoteError
		if m.DingTalk.Account != "" && errors.As(err, &remote) &&
			(remote.code == "migration_dingtalk_connecting" || remote.code == "migration_dingtalk_target_credentials") {
			reason := remote.code
			if reason == "migration_dingtalk_connecting" {
				reason = ""
			}
			h.recordDingTalkMigrationError(m, reason)
		}
		return err
	}
	if out.Phase != "published" {
		return fmt.Errorf("migration_not_published")
	}
	if m.DingTalk.Account != "" && !verifyMigrationProof("dingtalk-online", peer.member.HostKey, out.Online, m) {
		return state.ErrSyncConflict
	}
	return h.store.Update("conversation.migration.published", m.Source.Conversation, "", func(st *state.State) error {
		if current := st.Sync.Migrations[m.ID]; current.Phase == "decided" && h.migrationBindingsCurrent(st, m, true) {
			m.Phase, m.Error = "published", ""
			m.Online = out.Online
			st.SaveMigration(m)
		}
		return nil
	})
}

func (h *Host) recordDingTalkMigrationError(m state.Migration, reason string) {
	_ = h.store.Update("conversation.migration.target_status", m.Source.Conversation, "", func(st *state.State) error {
		current := st.Sync.Migrations[m.ID]
		if current.Phase == "decided" && current.Error != reason && h.migrationBindingsCurrent(st, m, true) {
			current.Error = reason
			st.SaveMigration(current)
		}
		return nil
	})
}
