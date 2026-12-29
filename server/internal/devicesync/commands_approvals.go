package devicesync

import (
	"errors"

	"yobo/server/internal/connectors"
	"yobo/server/internal/state"
)

func (h *Host) prepareApprovalDecide(input commandRequest) *preparedCommand {
	op := &preparedCommand{}
	var args struct {
		Digest   string `json:"digest"`
		Decision string `json:"decision"`
		Remember bool   `json:"remember,omitempty"`
	}
	if decode(input.Payload, &args) != nil {
		return nil
	}
	op.payload = args
	op.authorize = func(st *state.State, d state.SyncDevice) (string, error) {
		_, run, err := approvalRun(st, d, input.Target)
		if err == nil && (!args.Remember || d.Has(run.BotID, state.SyncManageBot)) {
			return run.BotID, nil
		}
		return "", state.ErrSyncForbidden
	}
	type approvalReview struct {
		connector connectorApproval
		file      fileApproval
		fileScope fileApprovalScope
	}
	var reviewed approvalReview
	var connectorPayload connectors.ConnectorPayload
	prepared := false
	op.validate = func(st *state.State) error {
		if args.Remember {
			return errors.New("use_connection_decision")
		}
		if args.Decision != "approved" {
			return nil
		}
		a := st.Approval(input.Target)
		if a.Digest != args.Digest || (a.IntentID != "" && st.Intent(a.IntentID) == nil) {
			return state.ErrSyncContext
		}
		run := st.Run(a.RunID)
		current := approvalReview{connector: connectorApprovalFor(st, a, run)}
		if a.IntentID == "" {
			if a.Status != "pending" && a.Status != "deferred" {
				return nil
			}
			current.file = workspaceFileApproval(a)
			if current.file.path == "" {
				return state.ErrSyncForbidden
			}
			device, _ := input.peer.current(st)
			current.fileScope = current.file.scope(st, device, run)
		}
		if prepared {
			if reviewed != current {
				return state.ErrSyncContext
			}
			if reviewed.connector.intent.ID != "" && !h.Connections.CanReviewFrozen(st, reviewed.connector.intent, connectorPayload) {
				return state.ErrSyncForbidden
			}
		}
		reviewed = current
		return nil
	}
	op.apply = func(guard state.SyncTransaction) error {
		if reviewed.connector.intent.ID != "" {
			var details map[string]any
			connectorPayload, details = h.connectorApprovalDetails(reviewed.connector)
			if details == nil {
				return state.ErrSyncForbidden
			}
		}
		if reviewed.file.path != "" {
			if _, canApprove := reviewed.file.details(reviewed.fileScope); !canApprove {
				return state.ErrSyncForbidden
			}
		}
		prepared = true
		actor := connectors.ApprovalActor{DeviceID: input.peer.Device.ID}
		return h.exec.ResolveSyncedApproval(input.Target, args.Digest, args.Decision, actor, guard)
	}
	return op
}

func (h *Host) prepareConnectionDecide(input commandRequest) *preparedCommand {
	op := &preparedCommand{}
	var args connectors.ResolveConnectionInput
	if h.Connections == nil || decode(input.Payload, &args) != nil || args.RequestID != "" {
		return nil
	}
	op.payload = args
	op.authorize = func(st *state.State, d state.SyncDevice) (string, error) {
		for _, req := range st.ConnectionRequests {
			if req.ID == input.Target && req.WorkItemID == args.WorkItemID &&
				allowedBot(st, d, req.BotID, state.SyncApprove) && (!args.Remember || d.Has(req.BotID, state.SyncManageBot)) {
				return req.BotID, nil
			}
		}
		return "", state.ErrSyncForbidden
	}
	op.apply = func(guard state.SyncTransaction) error {
		args.RequestID = digest([]byte(input.Epoch + input.key))
		return h.Connections.ResolveSyncedConnection(input.http.Context(), input.Target, args, guard)
	}
	return op
}
