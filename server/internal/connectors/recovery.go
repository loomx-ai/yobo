package connectors

import (
	"time"

	"yobo/server/internal/productcopy"
)

func (st *LocalState) Recover(locale string, newID func() string) (expired []string) {
	if st.AppInstalls == nil {
		st.AppInstalls = []AppInstall{}
	}
	if st.Connections == nil {
		st.Connections = []Connection{}
	}
	for i := range st.Connections {
		conn := &st.Connections[i]
		if conn.RevokedLocally && !conn.RevocationConfirmed && conn.RemoteID != "" {
			expired = append(expired, st.MarkRevocation(conn, locale)...)
		}
	}
	for i := range st.ConnectionRequests {
		q := &st.ConnectionRequests[i]
		if q.Status == "pending" || q.Status == "selected" {
			q.Status = "expired"
		}
	}
	for i := range st.ConnectorIntents {
		in := &st.ConnectorIntents[i]
		switch in.Status {
		case "dispatching":
			in.Status = "unknown"
			in.ReceiptID = newID()
			st.ConnectorReceipts = append(st.ConnectorReceipts, ConnectorReceipt{ID: in.ReceiptID, IntentID: in.ID, WorkItemID: in.WorkItemID, ConnectionID: in.ConnectionID, Status: "unknown", Summary: productcopy.Text(locale, "Yobo restarted after dispatch. The result is unverified and the action will not be resent."), Created: time.Now().UTC().Format(time.RFC3339Nano)})
		case "approved", "awaiting_approval", "deferred":
			in.Status = "expired"
		}
		in.SealedPayload = ""
	}
	return expired
}

func (st *LocalState) LegacyAccounts() map[string]bool {
	legacy := map[string]bool{}
	dirty := false
	for _, conn := range st.Connections {
		if conn.OwnerID == "" && conn.RemoteID == "" {
			legacy[conn.ID] = true
			if conn.Status != "disconnected" {
				dirty = true
			}
		}
	}
	for _, grant := range st.ConnectionGrants {
		if legacy[grant.ConnectionID] {
			dirty = true
		}
	}
	if !dirty {
		return nil
	}
	return legacy
}

func (st *LocalState) ExpireLegacyAccounts(legacy map[string]bool) []string {
	for i := range st.Connections {
		conn := &st.Connections[i]
		if legacy[conn.ID] {
			conn.Status = "disconnected"
			conn.Revision++
			conn.Notice = "Sign in to LoomX and reconnect this development account."
		}
	}
	expired := st.ExpireIntents(func(in ConnectorIntent) bool { return legacy[in.ConnectionID] })
	grants := []ConnectionGrant{}
	for _, grant := range st.ConnectionGrants {
		if !legacy[grant.ConnectionID] {
			grants = append(grants, grant)
		}
	}
	st.ConnectionGrants = grants
	bindings := []WorkBinding{}
	for _, binding := range st.WorkBindings {
		if !legacy[binding.ConnectionID] {
			bindings = append(bindings, binding)
		}
	}
	st.WorkBindings = bindings
	return expired
}
