package devicesync

import (
	"errors"
	"slices"

	"yobo/server/internal/app/botconfig"
	"yobo/server/internal/bots"
	"yobo/server/internal/engine"
	"yobo/server/internal/state"
)

func (h *Host) prepareBotModelSet(input commandRequest) *preparedCommand {
	op := &preparedCommand{}
	var args struct {
		bots.SetModelInput
		ExpectedConfigRevision uint64 `json:"expectedConfigRevision"`
	}
	if h.Bots == nil || decode(input.Payload, &args) != nil || args.ExpectedConfigRevision == 0 ||
		!engine.Supported(args.ExpectedEngine) || !engine.Supported(args.Engine) {
		return nil
	}
	op.payload = args
	op.authorize = botPermissions(input.Target, []string{state.SyncConfigure})
	op.validate = func(st *state.State) error {
		if st.MigrationLocked(input.Target) {
			return state.ErrMigrationLocked
		}
		if args.ExpectedConfigRevision != st.Sync.BotConfigRevision(input.Target).Execution {
			return state.ErrSyncConflict
		}
		return nil
	}
	op.apply = func(guard state.SyncTransaction) error {
		err := h.Bots.SetSyncedBotModel(input.http.Context(), input.Target, args.SetModelInput, guard)
		if errors.Is(err, engine.ErrModelUnavailable) {
			return errModelCatalogChanged
		}
		return err
	}
	return op
}

func (h *Host) prepareBotIdentityPatch(input commandRequest) *preparedCommand {
	op := &preparedCommand{}
	var args bots.UpdateBotIdentityInput
	if h.Bots == nil || decode(input.Payload, &args) != nil || args.Name == nil && args.Color == nil && args.Avatar == nil ||
		args.Color != nil && !validBotColor(*args.Color) {
		return nil
	}
	op.payload = args
	op.authorize = botPermissions(input.Target, []string{state.SyncConfigure})
	op.validate = func(st *state.State) error {
		if st.MigrationLocked(input.Target) {
			return state.ErrMigrationLocked
		}
		return nil
	}
	op.apply = func(guard state.SyncTransaction) error {
		return h.Bots.UpdateSyncedBotIdentity(input.Target, args, guard)
	}
	return op
}

func (h *Host) prepareBotSidebarMove(input commandRequest) *preparedCommand {
	op := &preparedCommand{}
	var args struct {
		GroupID *string `json:"groupId,omitempty"`
		Name    *string `json:"name,omitempty"`
		Unpin   *bool   `json:"unpin,omitempty"`
	}
	moving := input.Type == "bot.sidebar.move"
	if h.Bots == nil || decode(input.Payload, &args) != nil ||
		moving && (input.Target == "" || args.Name != nil || args.GroupID == nil || len(*args.GroupID) > 128 || !safeToken(*args.GroupID)) ||
		!moving && (args.Name == nil || args.GroupID != nil || args.Unpin != nil) {
		return nil
	}
	op.payload = args
	op.authorize = func(st *state.State, d state.SyncDevice) (string, error) {
		if d.PeerGroup == "" || input.Target != "" && !allowedBot(st, d, input.Target, state.SyncConfigure) {
			return "", state.ErrSyncForbidden
		}
		return input.Target, nil
	}
	op.validate = func(st *state.State) error {
		if input.Target != "" && st.MigrationLocked(input.Target) {
			return state.ErrMigrationLocked
		}
		return nil
	}
	op.apply = func(guard state.SyncTransaction) error {
		if moving {
			return h.Bots.MoveSyncedBotToGroup(input.Target, *args.GroupID, args.Unpin != nil && *args.Unpin, guard)
		}
		return h.Bots.CreateSyncedBotGroup(bots.CreateBotGroupInput{Name: *args.Name, BotID: input.Target}, guard)
	}
	return op
}

type groupRenameInput struct {
	Name string `json:"name"`
}

func (h *Host) prepareBotGroupRename(input commandRequest) *preparedCommand {
	var args groupRenameInput
	if h.Bots == nil || input.Target == "" || input.Target == "ungrouped" || !input.decodePayload(&args) {
		return nil
	}
	return &preparedCommand{
		payload: args,
		authorize: func(_ *state.State, d state.SyncDevice) (string, error) {
			if d.PeerGroup == "" || !d.Has("", state.SyncRenameGroup) {
				return "", state.ErrSyncForbidden
			}
			return "", nil
		},
		apply: func(guard state.SyncTransaction) error {
			return h.Bots.RenameSyncedBotGroup(input.Target, args.Name, guard)
		},
	}
}

func (h *Host) prepareBotPatch(input commandRequest) *preparedCommand {
	op := &preparedCommand{}
	var args struct {
		botconfig.SyncPatch
		ExpectedRevision uint64                    `json:"expectedRevision,omitempty"`
		ExpectedFields   *state.BotConfigRevisions `json:"expectedFields,omitempty"`
	}
	if h.Bots == nil || decode(input.Payload, &args) != nil || (args.ExpectedRevision == 0) == (args.ExpectedFields == nil) ||
		args.ApprovalMode == nil && args.Engine == nil && args.Model == nil && args.Instructions == nil {
		return nil
	}
	execution := args.Engine != nil || args.Model != nil || args.ApprovalMode != nil
	if expected := args.ExpectedFields; expected != nil &&
		(execution != (expected.Execution != 0) || (args.Instructions != nil) != (expected.Instructions != 0)) {
		return nil
	}
	permissions := []string{}
	if args.Engine != nil || args.Model != nil || args.Instructions != nil {
		permissions = append(permissions, state.SyncConfigure)
	}
	if args.ApprovalMode != nil {
		permissions = append(permissions, state.SyncManageBot)
	}
	op.payload = args
	op.authorize = botPermissions(input.Target, permissions)
	op.visibleConflict = func(st *state.State, d state.SyncDevice) any {
		return visibleBotConfig(st, d, input.Target)
	}
	op.validate = func(st *state.State) error {
		c := st.MainConversation(input.Target)
		if c == nil {
			return state.ErrSyncForbidden
		}
		if expected := args.ExpectedFields; expected != nil {
			current := st.Sync.BotConfigRevision(input.Target)
			if execution && expected.Execution != current.Execution ||
				args.Instructions != nil && expected.Instructions != current.Instructions {
				return state.ErrSyncConflict
			}
			return nil
		}
		if st.Sync.Revision(c.ID) != args.ExpectedRevision {
			return state.ErrSyncContext
		}
		return nil
	}
	op.apply = func(guard state.SyncTransaction) error {
		return h.Bots.PatchSyncedBot(input.http.Context(), input.Target, args.SyncPatch, guard)
	}
	return op
}

func (h *Host) prepareBotCreate(input commandRequest) *preparedCommand {
	op := &preparedCommand{}
	var args botconfig.SyncCreate
	if h.Bots == nil || input.Target != "" || decode(input.Payload, &args) != nil {
		return nil
	}
	peer := input.peer.Device.PeerGroup != ""
	if peer && !validBotColor(args.Color) ||
		!peer && (args.Engine != "" || args.Color != "" || args.Avatar != "") {
		return nil
	}
	op.payload = args
	op.authorize = func(_ *state.State, d state.SyncDevice) (string, error) {
		if !d.Has("", state.SyncCreate) {
			return "", state.ErrSyncForbidden
		}
		return "", nil
	}
	op.apply = func(guard state.SyncTransaction) error {
		if peer && !slices.Contains(h.groupAgents(), args.Engine) {
			return errors.New("target_agent_unavailable")
		}
		return h.Bots.CreateSyncedBot(args, peer, guard)
	}
	return op
}

func (h *Host) prepareBotDelete(input commandRequest) *preparedCommand {
	op := &preparedCommand{}
	var args struct{}
	if h.Bots == nil || input.Target == "" || decode(input.Payload, &args) != nil {
		return nil
	}
	op.payload = args
	op.authorize = func(_ *state.State, d state.SyncDevice) (string, error) {
		if !d.Has("", state.SyncDeleteBot) {
			return "", state.ErrSyncForbidden
		}
		return input.Target, nil
	}
	op.apply = func(guard state.SyncTransaction) error {
		return h.Bots.DeleteSyncedBot(input.Target, guard)
	}
	return op
}
