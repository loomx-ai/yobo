package connectors

import "yobo/server/internal/productcopy"

type LocalState struct {
	AppInstalls        []AppInstall        `json:"appInstalls"`
	Connections        []Connection        `json:"connections"`
	ConnectorLinks     []ConnectorLink     `json:"connectorLinks"`
	ConnectionGrants   []ConnectionGrant   `json:"connectionGrants"`
	ConnectionRequests []ConnectionRequest `json:"connectionRequests"`
	WorkBindings       []WorkBinding       `json:"workBindings"`
	ConnectorIntents   []ConnectorIntent   `json:"connectorIntents"`
	ConnectorReceipts  []ConnectorReceipt  `json:"connectorReceipts"`
}

func (st *LocalState) Connection(id string) *Connection {
	for i := range st.Connections {
		if st.Connections[i].ID == id {
			return &st.Connections[i]
		}
	}
	return nil
}

func (st *LocalState) Intent(id string) *ConnectorIntent {
	for i := range st.ConnectorIntents {
		if st.ConnectorIntents[i].ID == id {
			return &st.ConnectorIntents[i]
		}
	}
	return nil
}

func (st *LocalState) Binding(id string) *WorkBinding {
	for i := range st.WorkBindings {
		if st.WorkBindings[i].ID == id {
			return &st.WorkBindings[i]
		}
	}
	return nil
}

func findInstall(installs []AppInstall, id string) AppInstall {
	for _, install := range installs {
		if install.ID == id {
			return install
		}
	}
	return AppInstall{}
}

func (st *LocalState) Install(id string) AppInstall {
	return findInstall(st.AppInstalls, id)
}

func (st *LocalState) SetInstalled(id string, enabled bool) {
	for i := range st.AppInstalls {
		app := &st.AppInstalls[i]
		if app.ID == id {
			if app.Enabled != enabled {
				app.Enabled = enabled
				app.Revision++
			}
			return
		}
	}
	st.AppInstalls = append(st.AppInstalls, AppInstall{ID: id, Enabled: enabled, Revision: 1})
}

// ExpireIntents returns the approvals the application should expire in the same transaction.
func (st *LocalState) ExpireIntents(match func(ConnectorIntent) bool) []string {
	var approvalIDs []string
	for i := range st.ConnectorIntents {
		in := &st.ConnectorIntents[i]
		if match(*in) && (in.Status == "awaiting_approval" || in.Status == "approved" || in.Status == "deferred") {
			in.Status = "expired"
			in.SealedPayload = ""
			approvalIDs = append(approvalIDs, in.ApprovalID)
		}
	}
	return approvalIDs
}

func (st *LocalState) MarkRevocation(conn *Connection, locale string) []string {
	var approvalIDs []string
	if !conn.RevokedLocally {
		conn.RevokedLocally = true
		conn.Revision++
		approvalIDs = st.ExpireIntents(func(in ConnectorIntent) bool { return in.ConnectionID == conn.ID })
		for i := range st.ConnectionGrants {
			g := &st.ConnectionGrants[i]
			if g.ConnectionID == conn.ID {
				g.Actions = []string{}
				g.Revision++
			}
		}
	}
	conn.Status = "revocation_pending"
	conn.Notice = productcopy.Text(locale, ErrRevocationPending.Error())
	return approvalIDs
}

func (conn *Connection) ConfirmRevocation(locale string) {
	conn.Status, conn.RevocationConfirmed = "disconnected", true
	notice := "Disabled on this device. Cloud credential removal was requested; check the provider to confirm revocation."
	if conn.AppID == "126" || conn.AppID == "163" {
		notice = "Disabled on this device. Revoke the client authorization code in your mailbox settings."
	}
	conn.Notice = productcopy.Text(locale, notice)
}

func (st *LocalState) RetireUnlinked(conn Connection, locale string) (Connection, []string) {
	if conn.RemoteID == "" {
		return Connection{}, nil
	}
	for _, existing := range st.Connections {
		if existing.OwnerID == conn.OwnerID && existing.RemoteID == conn.RemoteID {
			return Connection{}, nil
		}
	}
	expired := st.MarkRevocation(&conn, locale)
	st.Connections = append(st.Connections, conn)
	return conn, expired
}

func (st *LocalState) OnOwnerChanged() []string {
	expired := st.ExpireIntents(func(ConnectorIntent) bool { return true })
	for i := range st.Connections {
		if st.Connections[i].RevokedLocally {
			continue
		}
		st.Connections[i].Status = "disconnected"
		st.Connections[i].Revision++
	}
	st.ConnectionGrants = nil
	st.WorkBindings = nil
	for i := range st.ConnectorLinks {
		if st.ConnectorLinks[i].Status == "pending" {
			st.ConnectorLinks[i].Status = "expired"
		}
	}
	return expired
}

func (st *LocalState) Link(id, owner string) ConnectorLink {
	for _, l := range st.ConnectorLinks {
		if l.ID == id && l.OwnerID == owner {
			return l
		}
	}
	return ConnectorLink{}
}
