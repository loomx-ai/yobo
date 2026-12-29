package devicesync

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"yobo/server/internal/app/migration"
	"yobo/server/internal/bots"
	membership "yobo/server/internal/devicesync/group"
	"yobo/server/internal/engine"
	"yobo/server/internal/platform"
	"yobo/server/internal/state"
)

func (h *Host) receiveMigration(w http.ResponseWriter, r *http.Request, p principal, raw []byte) {
	var in migrationTransfer
	if decode(raw, &in) != nil || !validMigration(in.Migration) || in.Migration.Online != "" {
		writeError(w, 400, "invalid_request")
		return
	}
	m := in.Migration
	action := r.PathValue("action")
	if probe := in.RuntimeProbe; probe != nil && (action != "preflight" || !engine.Supported(probe.Engine) || !validMigrationModel(probe.Model)) ||
		action == "preflight" && m.Runtime != nil {
		writeError(w, 400, "invalid_request")
		return
	}
	if in.DingTalkSecret != "" && (action != "prepare" || m.DingTalk.Account == "" || len(in.DingTalkSecret) > 1000) {
		writeError(w, 400, "invalid_request")
		return
	}
	if p.Device.PeerEnvironment != m.Source.Environment || p.Device.ShareEpoch != m.SourceGrant || p.Device.PeerGroup != m.Group {
		writeError(w, 403, "access_revoked")
		return
	}
	h.migrationMu.Lock()
	out, err := h.applyMigrationTransfer(r.Context(), action, p, in)
	h.migrationMu.Unlock()
	if err == nil && action == "publish" && out.Phase == "published" && m.DingTalk.Account != "" {
		err = h.confirmMigratedDingTalk(r.Context(), m, &out)
	}
	if err != nil {
		migrationError(w, err)
		return
	}
	writeJSON(w, 200, out)
}

func validMigration(m state.Migration) bool {
	env, original, ok := strings.Cut(m.Identity, "/")
	robot := m.DingTalk
	group := m.BotGroup
	name, nameErr := bots.GroupName(group.Name)
	return isHexID(m.ID, 16) && isHexID(m.Source.Environment, 16) && isHexID(m.Target.Environment, 16) &&
		m.Source.Environment != m.Target.Environment && safeToken(m.Source.Bot) && safeToken(m.Source.Conversation) &&
		m.Target.Bot == migration.MappedID(m.ID, "bot", m.Source.Bot) && m.Target.Conversation == migration.MappedID(m.ID, "conversation", m.Source.Conversation) &&
		isHexID(m.SourceEpoch, 16) && (m.TargetEpoch == "" || isHexID(m.TargetEpoch, 16)) &&
		ok && isHexID(env, 16) && safeToken(original) && m.Version > 0 &&
		(m.Version != 1 || (m.Identity == m.Source.Environment+"/"+m.Source.Conversation && m.PriorProof == "")) &&
		(m.Version == 1 || m.PriorProof != "") &&
		(m.Runtime == nil || engine.Supported(m.Runtime.Engine) && validMigrationModel(m.Runtime.Model) &&
			(!m.Runtime.SetDefault || m.Runtime.Model != "")) &&
		(!m.DingTalkHistory || robot.Account != "") &&
		(robot == (state.MigrationDingTalk{}) || safeToken(robot.Account) &&
			robot.ClientID != "" && len(robot.ClientID) <= 200 && strings.TrimSpace(robot.ClientID) == robot.ClientID) &&
		(group == (bots.BotGroup{}) || group.ID != "" && group.ID != "ungrouped" && len(group.ID) <= 200 &&
			safeToken(group.ID) && nameErr == nil && name == group.Name)
}

func (h *Host) applyMigrationTransfer(ctx context.Context, action string, p principal, in migrationTransfer) (migrationReply, error) {
	m := in.Migration
	dir := h.migrationDirectory("target", m.ID)
	path := filepath.Join(dir, "archive")
	filesDir := filepath.Join(dir, "files")
	receiver := migration.Receiver{Request: m, Authorize: func(st *state.State) error {
		if _, ok := p.current(st); !ok || !h.migrationBindingsCurrent(st, m, false) {
			return state.ErrSyncForbidden
		}
		if m.DingTalk.Account != "" && h.DingTalk == nil {
			return errors.New("migration_needs_update")
		}
		if prior, ok := st.Sync.Migrations[m.ID]; action != "preflight" && ok &&
			!bytes.Equal(migrationProofBytes("prepared", m), migrationProofBytes("prepared", prior)) {
			return state.ErrSyncConflict
		}
		return nil
	}}
	st, _ := h.store.ReadOnly()
	prior, err := receiver.Inspect(&st, action)
	if err != nil {
		return migrationReply{}, err
	}
	if action == "preflight" {
		if err := migrationSpace(h.DataDir, migration.ChunkBytes); err != nil {
			return migrationReply{}, err
		}
		if err := st.CheckMigrationDingTalkTarget(m); err != nil {
			return migrationReply{}, err
		}
		out := migrationReply{Epoch: st.Sync.DataEpoch, DingTalk: h.DingTalk != nil, BotGroup: true, DingTalkHistory: h.DingTalk != nil, RuntimeSelection: true}
		if in.RuntimeProbe != nil {
			var err error
			out.Runtime, err = h.migrationRuntimeChoices(ctx, &st, *in.RuntimeProbe)
			if err != nil {
				return migrationReply{}, err
			}
			current, _ := h.store.ReadOnly()
			if _, err := receiver.Inspect(&current, action); err != nil {
				return migrationReply{}, err
			}
			if current.Sync.DataEpoch != out.Epoch {
				return migrationReply{}, state.ErrSyncEpoch
			}
		}
		return out, nil
	}
	if migration.Replay(action, prior, func() bool { return h.hasMigrationCredential(m) }) {
		reply := migrationReply{Phase: prior.Phase, Prepared: prior.Prepared}
		if action == "offer" && prior.Phase == "prepared" {
			reply.Offset, reply.DingTalk = prior.Size, h.DingTalk != nil
		}
		return reply, nil
	}
	_, exists := st.Sync.Migrations[m.ID]
	if action == "abort" {
		if exists && m.DingTalk.Account != "" {
			if err := h.DingTalk.DropMigrationCredential(migration.DingTalkAccount(m), m.ID); err != nil {
				return migrationReply{}, &migrationRemoteError{503, state.ErrMigrationDingTalkCredentials.Error()}
			}
		}
		if exists && prior.Phase != "aborted" {
			if err := h.store.Update("conversation.migration.target_aborted", "", "", func(st *state.State) error {
				current, err := receiver.Inspect(st, action)
				if err != nil {
					return err
				}
				if current.Phase != prior.Phase {
					return state.ErrSyncConflict
				}
				current.Phase = "aborted"
				st.SaveMigration(current)
				return nil
			}); err != nil {
				return migrationReply{}, err
			}
		}
		_ = os.RemoveAll(dir)
		return migrationReply{Phase: "aborted"}, nil
	}
	if action == "offer" && !exists {
		reserved := m.Size * 2
		for _, other := range st.Sync.Migrations {
			if other.Target.Environment == st.Sync.EnvironmentID && (other.Phase == "receiving" || other.Phase == "prepared") {
				reserved += 2 * other.Size
			}
		}
		if err := migrationSpace(h.DataDir, reserved); err != nil {
			return migrationReply{}, err
		}
		if err := os.MkdirAll(filesDir, 0700); err != nil {
			return migrationReply{}, err
		}
		if err := syncMigrationDir(filesDir); err != nil {
			return migrationReply{}, err
		}
		if err := h.store.Update("conversation.migration.target_receiving", "", "", func(st *state.State) error {
			if _, err := receiver.Inspect(st, action); err != nil {
				return err
			}
			if _, exists := st.Sync.Migrations[m.ID]; exists {
				return state.ErrSyncConflict
			}
			if err := st.CheckMigrationDingTalkTarget(m); err != nil {
				return err
			}
			m.Phase, m.Prepared, m.Decision, m.Error = "receiving", "", "", ""
			st.SaveMigration(m)
			return nil
		}); err != nil {
			return migrationReply{}, err
		}
	}
	switch action {
	case "offer":
		info, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			return migrationReply{Phase: "receiving", DingTalk: h.DingTalk != nil}, nil
		}
		if err != nil || info.Size() > m.Size {
			return migrationReply{}, state.ErrSyncConflict
		}
		return migrationReply{Phase: "receiving", Offset: info.Size(), DingTalk: h.DingTalk != nil}, nil
	case "chunk":
		if prior.Phase != "receiving" || len(in.Chunk) == 0 || len(in.Chunk) > migration.ChunkBytes ||
			in.Offset < 0 || in.Offset > m.Size-int64(len(in.Chunk)) {
			return migrationReply{}, state.ErrSyncConflict
		}
		offset, err := stageMigrationChunk(path, in.Offset, in.Chunk)
		return migrationReply{Offset: offset}, err
	case "prepare":
		size, checksum, err := migrationArchiveVersion(path)
		if err != nil || size != m.Size || checksum != m.Checksum {
			return migrationReply{}, errors.New("migration_archive_checksum")
		}
		bundle, err := migration.ReadArchive(path, filesDir, m)
		if err != nil {
			return migrationReply{}, err
		}
		if err := bundle.Validate(&st, m); err != nil {
			return migrationReply{}, err
		}
		if err := h.validateMigrationRuntime(ctx, bundle.Bot, m.Runtime); err != nil {
			return migrationReply{}, err
		}
		if bundle.DingTalk != nil {
			ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			if err := h.DingTalk.StageMigrationCredential(ctx, *bundle.DingTalk, m.ID, in.DingTalkSecret); err != nil {
				return migrationReply{}, err
			}
		}
		proof, err := h.signMigration("prepared", m.Target.Environment, m)
		if err != nil {
			return migrationReply{}, err
		}
		err = h.store.Update("conversation.migration.target_prepared", "", "", func(st *state.State) error {
			return receiver.Prepare(st, bundle, proof)
		})
		return migrationReply{Phase: "prepared", Prepared: proof}, err
	case "publish":
		authority := h.group.authority.Load()
		if authority == nil {
			return migrationReply{}, state.ErrSyncForbidden
		}
		contacts := h.groupContacts(authority.caches[m.Source.Environment], m.Source.Environment)
		if len(contacts) != 1 || contacts[0].grant != m.SourceGrant ||
			!verifyMigrationProof("decision", contacts[0].ledger.ByID[m.SourceGrant].Member.HostKey, m.Decision, m) {
			return migrationReply{}, state.ErrSyncConflict
		}
		size, checksum, err := migrationArchiveVersion(path)
		if err != nil || size != m.Size || checksum != m.Checksum {
			return migrationReply{}, errors.New("migration_archive_checksum")
		}
		bundle, err := migration.ReadArchive(path, filesDir, m)
		if err != nil {
			return migrationReply{}, err
		}
		if m.Runtime != nil {
			bundle.Bot.Engine, bundle.Bot.Model = m.Runtime.Engine, m.Runtime.Model
			bundle.Bot.ReasoningEffort, bundle.Bot.ServiceTier = "", ""
		}
		h.checkMigrationRuntime(&bundle)
		err = h.store.Update("conversation.migration.target_published", m.Target.Conversation, "", func(st *state.State) error {
			return receiver.Publish(st, bundle)
		})
		if err == nil {
			_ = os.Remove(path)
		}
		return migrationReply{Phase: "published", Prepared: prior.Prepared}, err
	default:
		return migrationReply{}, errors.New("invalid_request")
	}
}

func (h *Host) hasMigrationCredential(m state.Migration) bool {
	return m.DingTalk.Account == "" || h.DingTalk.HasMigrationCredential(migration.DingTalkAccount(m), m.ID)
}

func (h *Host) confirmMigratedDingTalk(ctx context.Context, m state.Migration, out *migrationReply) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for ctx.Err() == nil {
		st, _ := h.store.ReadOnly()
		if prior := st.Sync.Migrations[m.ID]; prior.Online != "" {
			out.Online = prior.Online
			return nil
		}
		switch h.DingTalk.MigratedRobotStatus(m, migration.DingTalkAccount(m)) {
		case "credentials_required":
			return &migrationRemoteError{503, "migration_dingtalk_target_credentials"}
		case "online":
			var err error
			out.Online, err = h.recordMigratedDingTalkOnline(m)
			return err
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
	return &migrationRemoteError{503, "migration_dingtalk_connecting"}
}

func (h *Host) recordMigratedDingTalkOnline(m state.Migration) (string, error) {
	proof, err := h.signMigration("dingtalk-online", m.Target.Environment, m)
	if err != nil {
		return "", err
	}
	err = h.store.Update("conversation.migration.target_online", m.Target.Conversation, "", func(st *state.State) error {
		current := st.Sync.Migrations[m.ID]
		if current.Online != "" {
			proof = current.Online
			return nil
		}
		owner := st.Sync.MigrationOwners[m.Target.Bot]
		if current.Phase != "published" || current.Decision != m.Decision || current.Prepared != m.Prepared ||
			st.Sync.DataEpoch != m.TargetEpoch || owner.Phase != "active" || owner.MigrationID != m.ID {
			return state.ErrSyncConflict
		}
		current.Online = proof
		st.SaveMigration(current)
		return nil
	})
	return proof, err
}

func (h *Host) checkMigrationRuntime(bundle *migration.Bundle) {
	b := &bundle.Bot
	b.ModelNeedsSelection = false
	infos := h.exec.RuntimeInfos()
	runtime := slices.IndexFunc(infos, func(info engine.RuntimeInfo) bool { return info.Engine == b.Engine })
	available := len(infos) == 0 || runtime >= 0 && infos[runtime].Status == "ready" && infos[runtime].Authenticated
	if available && runtime >= 0 && b.Model != "" {
		ctx, cancel := context.WithTimeout(h.context, 3*time.Second)
		defer cancel()
		if models, err := h.exec.Models(ctx, b.Engine); err == nil {
			b.ModelNeedsSelection = !slices.ContainsFunc(models, func(m engine.ModelOption) bool { return m.MatchesID(b.Model) })
		}
	}
	for i := range bundle.Routines {
		r := &bundle.Routines[i]
		if r.HoldReason == "" && (!available || b.ModelNeedsSelection) {
			r.HoldReason, r.RecheckDependencies = state.ErrMigrationModel.Error(), true
		}
	}
}

func stageMigrationChunk(path string, offset int64, chunk []byte) (int64, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || offset > info.Size() {
		return 0, state.ErrSyncConflict
	}
	if offset < info.Size() {
		existing := make([]byte, min(info.Size()-offset, int64(len(chunk))))
		if _, err := file.ReadAt(existing, offset); err != nil || !bytes.Equal(existing, chunk[:len(existing)]) {
			return 0, state.ErrSyncConflict
		}
	}
	if _, err := file.WriteAt(chunk, offset); err != nil {
		return 0, err
	}
	if err := file.Sync(); err != nil {
		return 0, err
	}
	if offset == 0 {
		if err := syncMigrationDir(filepath.Dir(path)); err != nil {
			return 0, err
		}
	}
	return offset + int64(len(chunk)), nil
}

func syncMigrationDir(path string) error {
	for range 4 {
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		if err := errors.Join(platform.SyncDirectory(file), file.Close()); err != nil {
			return err
		}
		path = filepath.Dir(path)
	}
	return nil
}

func migrationSpace(dir string, required int64) error {
	available, err := platform.AvailableSpace(dir)
	if err != nil {
		return err
	}
	if available < uint64(required+(32<<20)) {
		return errors.New("migration_no_space")
	}
	return nil
}

func (h *Host) migrationGrantRevoked(m state.Migration) bool {
	h.group.mu.Lock()
	defer h.group.mu.Unlock()
	ledger := h.group.ledgers[m.Group]
	return ledger != nil && slices.ContainsFunc(ledger.Records, func(r membership.Record) bool {
		return r.Kind == "remove" && (r.Target == m.SourceGrant || r.Target == m.TargetGrant)
	})
}

func (h *Host) pruneIncompleteMigration(m state.Migration, obsolete bool) {
	h.migrationMu.Lock()
	defer h.migrationMu.Unlock()
	dir := h.migrationDirectory("target", m.ID)
	if f, err := os.Stat(filepath.Join(dir, "archive")); !obsolete && err == nil && time.Since(f.ModTime()) <= 24*time.Hour {
		return
	}
	st, _ := h.store.ReadOnly()
	if current := st.Sync.Migrations[m.ID]; current.Phase != m.Phase || current.Updated != m.Updated {
		return
	}
	if m.DingTalk.Account != "" && h.DingTalk != nil {
		if err := h.DingTalk.DropMigrationCredential(migration.DingTalkAccount(m), m.ID); err != nil {
			return
		}
	}
	if err := h.store.Update("conversation.migration.target_pruned", "", "", func(st *state.State) error {
		current := st.Sync.Migrations[m.ID]
		current.Phase = "aborted"
		st.SaveMigration(current)
		return nil
	}); err == nil {
		_ = os.RemoveAll(dir)
	}
}

func (h *Host) localMigrationAlias(w http.ResponseWriter, r *http.Request) {
	h.readMigrationAlias(w, r, nil)
}

func (h *Host) remoteMigrationAlias(w http.ResponseWriter, r *http.Request, p principal, _ []byte) {
	h.readMigrationAlias(w, r, &p)
}

func (h *Host) readMigrationAlias(w http.ResponseWriter, r *http.Request, p *principal) {
	environment, original, message := r.PathValue("environment"), r.PathValue("original"), r.PathValue("message")
	if !isHexID(environment, 16) || !safeToken(original) || !safeToken(message) {
		writeError(w, 400, "invalid_request")
		return
	}
	var mapped string
	err := h.store.ReadSync(func(rd state.SyncReader) error {
		id := r.PathValue("id")
		if p != nil {
			d, ok := p.current(rd.State)
			if !ok {
				return state.ErrSyncForbidden
			}
			if _, err := conversationAccess(rd.State, d, id, state.SyncView); err != nil {
				return err
			}
		}
		mapped = rd.State.Sync.MigrationAliases[id][environment+"/"+original+"/"+message]
		return nil
	})
	if err != nil {
		commandError(w, err)
		return
	}
	if mapped == "" {
		writeError(w, 404, "migration_message_not_found")
		return
	}
	writeJSON(w, 200, map[string]string{"messageId": mapped})
}
