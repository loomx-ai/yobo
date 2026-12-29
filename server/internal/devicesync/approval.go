package devicesync

import (
	"net/http"
	"slices"

	"yobo/server/internal/connectors"
	"yobo/server/internal/state"
)

func approvalRun(st *state.State, d state.SyncDevice, id string) (*state.Approval, *state.Run, error) {
	a := st.Approval(id)
	if a != nil {
		run := st.Run(a.RunID)
		if run != nil && allowedBot(st, d, run.BotID, state.SyncApprove) {
			return a, run, nil
		}
	}
	return nil, nil, state.ErrSyncForbidden
}

func (h *Host) approvalPreview(w http.ResponseWriter, r *http.Request, p principal, _ []byte) {
	id := r.PathValue("id")
	var intent string
	var connector connectorApproval
	var payload connectors.ConnectorPayload
	var connectorDetails map[string]any
	var file fileApproval
	var scope fileApprovalScope
	var out map[string]any
	validate := func(s state.SyncReader) error {
		d, ok := p.current(s.State)
		a, run, err := approvalRun(s.State, d, id)
		if !ok || err != nil {
			return state.ErrSyncForbidden
		}
		if out == nil {
			intent = a.IntentID
			connector = connectorApprovalFor(s.State, a, run)
			out = map[string]any{"operation": a.Tool, "status": a.Status, "digest": a.Digest}
			file = workspaceFileApproval(a)
			scope = file.scope(s.State, d, run)
		} else if a.Digest != out["digest"] || a.Status != out["status"] || a.IntentID != intent ||
			connectorApprovalFor(s.State, a, run) != connector ||
			(file.path != "" && file.scope(s.State, d, run) != scope) {
			return state.ErrSyncContext
		}
		if connectorDetails != nil && h.Connections.CanReviewFrozen(s.State, connector.intent, payload) {
			out["details"] = connectorDetails
			out["canApprove"] = slices.Contains([]string{"pending", "deferred"}, a.Status)
		}
		return nil
	}
	if err := h.store.ReadSync(validate); err != nil {
		commandError(w, err)
		return
	}
	if connector.intent.ID != "" {
		payload, connectorDetails = h.connectorApprovalDetails(connector)
	} else if file.path != "" {
		details, canApprove := file.details(scope)
		out["details"], out["canApprove"] = details, canApprove
	}
	if err := h.store.ReadSync(validate); err != nil {
		commandError(w, err)
		return
	}
	writeJSON(w, 200, out)
}

func approvalMailDetails(preview connectors.ConnectorPreview) map[string]any {
	p := preview.Payload
	if len(p.Input) != 0 {
		return nil
	}
	details := map[string]any{"Account": preview.Account, "Action": preview.Action}
	switch preview.Action {
	case "mail_send_message", "mail_reply_message", "mail_forward_message":
		if p.To == "" || (preview.Action != "mail_send_message" && (p.Resource == "" || p.ReplyTo == "")) {
			return nil
		}
		details["To"], details["Subject"], details["Body"] = p.To, p.Subject, p.Body
		details["HTML source"], details["CC"], details["BCC"] = p.HTML, p.CC, p.BCC
		details["Source folder"], details["Reply to"], details["Reply all"] = p.Resource, p.ReplyTo, p.ReplyAll
		if len(p.Attachments) > 0 {
			names := make([]string, 0, len(p.Attachments))
			for _, attachment := range p.Attachments {
				names = append(names, attachment.Name)
			}
			details["Attachments"] = names
		}
	case "mail_mark_read", "mail_mark_unread", "mail_move_message", "mail_delete_message":
		if p.Resource == "" || p.MessageID == "" {
			return nil
		}
		details["Source folder"], details["Message"] = p.Resource, p.MessageID
		if preview.Action == "mail_move_message" {
			if p.TargetFolder == "" {
				return nil
			}
			details["Destination folder"] = p.TargetFolder
		}
	default:
		return nil
	}
	return details
}
