package devicesync

import (
	"yobo/server/internal/state"
)

func (h *Host) prepareDeviceGrant(input commandRequest) *preparedCommand {
	op := &preparedCommand{}
	var args struct {
		deviceGrant
		AuthorizationVersion uint64 `json:"authorizationVersion"`
	}
	if decode(input.Payload, &args) != nil || input.Target == input.peer.Device.ID || len(input.Target) != 64 ||
		len(args.Bots) == 0 && args.Environment == nil {
		return nil
	}
	op.payload = args
	op.authorize = func(st *state.State, d state.SyncDevice) (string, error) {
		target := st.Sync.Devices[input.Target]
		if !d.Has("", state.SyncManageDevices) || target.ID == "" || target.ShareEpoch != d.ShareEpoch {
			return "", state.ErrSyncForbidden
		}
		return "", nil
	}
	op.validate = func(st *state.State) error {
		if args.AuthorizationVersion != st.Sync.AuthorizationVersion {
			return state.ErrSyncContext
		}
		return nil
	}
	op.apply = func(guard state.SyncTransaction) error {
		return h.store.Update("sync.device.granted", "", "", guard.Wrap(state.SyncReceipt{DeviceID: input.Target}, func(st *state.State) error {
			return applyDelegatedGrant(st, args.deviceGrant, st.Sync.Devices[input.peer.Device.ID], st.Sync.Devices[input.Target])
		}))
	}
	return op
}

func (h *Host) prepareCommandCancel(input commandRequest) *preparedCommand {
	op := &preparedCommand{}
	var args struct {
		CommandID string `json:"commandId"`
	}
	if decode(input.Payload, &args) != nil || len(args.CommandID) < 16 || len(args.CommandID) > 100 || args.CommandID == input.ID || !safeToken(args.CommandID) {
		return nil
	}
	op.payload, op.authorize = args, input.conversation(state.SyncSend)
	op.apply = func(guard state.SyncTransaction) error {
		priorKey := receiptKey(input.peer, args.CommandID)
		return h.store.Update("sync.command.cancelled", input.Target, "", guard.Wrap(state.SyncReceipt{ConversationID: input.Target}, func(st *state.State) error {
			if prior, ok := st.Sync.Receipts[priorKey]; ok {
				if prior.ConversationID != input.Target {
					return state.ErrSyncConflict
				}
				return nil
			}
			if st.Sync.Receipts == nil {
				st.Sync.Receipts = map[string]state.SyncReceipt{}
			}
			st.Sync.Receipts[priorKey] = state.SyncReceipt{CommandID: args.CommandID, BotID: st.Conversation(input.Target).BotID, ConversationID: input.Target, Cancelled: true}
			return nil
		}))
	}
	return op
}
