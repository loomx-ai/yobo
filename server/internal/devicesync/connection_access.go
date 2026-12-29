package devicesync

import (
	"net/http"
	"slices"
	"time"

	"yobo/server/internal/connectors"
	"yobo/server/internal/state"
)

type connectionOption struct {
	ID      string   `json:"id"`
	Alias   string   `json:"alias"`
	Subject string   `json:"subject"`
	Actions []string `json:"actions"`
	CanRead bool     `json:"canRead"`
	CanSend bool     `json:"canSend"`
}

func connectionAccess(st *state.State, p principal, id string) (connectors.ConnectionRequest, string, error) {
	d, ok := p.current(st)
	if !ok {
		return connectors.ConnectionRequest{}, "", state.ErrSyncForbidden
	}
	for _, req := range st.ConnectionRequests {
		if req.ID != id || !allowedBot(st, d, req.BotID, state.SyncApprove) {
			continue
		}
		work := st.WorkItem(req.WorkItemID)
		run := st.Run(req.OriginRunID)
		if work == nil || run == nil || work.BotID != req.BotID || run.BotID != req.BotID ||
			run.WorkItemID != work.ID || run.ConversationID != work.ConversationID {
			break
		}
		conversation := st.Conversation(work.ConversationID)
		if conversation == nil || conversation.BotID != req.BotID {
			break
		}
		status := req.Status
		if status == "pending" {
			expires, err := time.Parse(time.RFC3339Nano, req.Expires)
			switch {
			case err != nil || !expires.After(time.Now()):
				status = "expired"
			case state.IsTerminal(work.Status) || work.Status == "cancelling" || work.ActiveRunID != run.ID:
				status = "cancelled"
			}
		}
		return req, status, nil
	}
	return connectors.ConnectionRequest{}, "", state.ErrSyncForbidden
}

func connectionActions(account connectors.Connection) []string {
	actions := account.Actions
	if actions == nil {
		actions = connectors.Actions(account.AppID)
	}
	return slices.DeleteFunc(slices.Clone(actions), func(action string) bool {
		return !connectors.Allows(account, action) || (connectors.IsWrite(action) && !account.CanSend) ||
			(!connectors.IsWrite(action) && !account.CanRead)
	})
}

func (h *Host) connectionOptions(w http.ResponseWriter, r *http.Request, p principal, _ []byte) {
	out := map[string]any{}
	err := h.store.ReadSync(func(reader state.SyncReader) error {
		st := reader.State
		req, status, err := connectionAccess(st, p, r.PathValue("id"))
		if err != nil {
			return err
		}
		out["status"] = status
		if status != "pending" {
			return nil
		}
		accounts := []connectionOption{}
		if st.Install(req.AppID).Enabled {
			for _, account := range st.Connections {
				if account.AppID != req.AppID || account.Status != "active" {
					continue
				}
				if actions := connectionActions(account); len(actions) > 0 {
					accounts = append(accounts, connectionOption{ID: account.ID, Alias: account.Alias, Subject: account.Subject, Actions: actions, CanRead: account.CanRead, CanSend: account.CanSend})
				}
			}
		}
		out["accounts"] = accounts
		out["reason"] = req.Reason
		return nil
	})
	if err != nil {
		commandError(w, err)
		return
	}
	writeJSON(w, 200, out)
}

func (h *Host) connectionResources(w http.ResponseWriter, r *http.Request, p principal, _ []byte) {
	if h.Connections == nil {
		writeError(w, 503, "connector_unavailable")
		return
	}
	id, accountID := r.PathValue("id"), r.PathValue("account")
	var accountRevision, installRevision int
	validate := func(recheck bool) error {
		return h.store.ReadSync(func(reader state.SyncReader) error {
			st := reader.State
			req, status, err := connectionAccess(st, p, id)
			if err != nil {
				return err
			}
			if status != "pending" {
				return state.ErrSyncContext
			}
			account, install := st.Connection(accountID), st.Install(req.AppID)
			if account == nil || account.AppID != req.AppID || account.Status != "active" ||
				!install.Enabled || len(connectionActions(*account)) == 0 {
				return state.ErrSyncForbidden
			}
			if recheck && (account.Revision != accountRevision || install.Revision != installRevision) {
				return state.ErrSyncContext
			}
			accountRevision, installRevision = account.Revision, install.Revision
			return nil
		})
	}
	if err := validate(false); err != nil {
		commandError(w, err)
		return
	}
	resources, readErr := h.Connections.Resources(r.Context(), accountID)
	if err := validate(true); err != nil {
		commandError(w, err)
		return
	}
	if readErr != nil {
		writeError(w, 503, "connector_unavailable")
		return
	}
	if resources == nil {
		resources = []connectors.ConnectorResource{}
	}
	writeJSON(w, 200, resources)
}
