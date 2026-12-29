package connectors

import (
	"errors"
	"strings"
)

func (st *LocalState) CompleteAttempt(l ConnectorLink, conn Connection, result *ConnectorLinkResult, locale string, newID func() string) (Connection, []string, error) {
	var revoke Connection
	var expired []string
	for i := range st.ConnectorLinks {
		current := &st.ConnectorLinks[i]
		if current.ID != l.ID {
			continue
		}
		if current.Status == "pending" {
			if !st.Install(l.AppID).Enabled {
				current.Status = "expired"
			} else if replaced, approvals, err := st.attachLink(l, conn, locale, newID); err != nil {
				current.Status, result.Notice = "failed", err.Error()
			} else {
				revoke, expired = replaced, approvals
				current.Status, current.ConnectionID = "connected", l.ID
				if l.ReplaceConnectionID != "" {
					current.ConnectionID = l.ReplaceConnectionID
				}
			}
		}
		if current.Status != "connected" {
			retired, approvals := st.RetireUnlinked(conn, locale)
			revoke, expired = retired, append(expired, approvals...)
			current.DiscardPending, current.ProviderID = false, ""
		}
		result.Status, result.ConnectionID = current.Status, current.ConnectionID
		return revoke, expired, nil
	}
	return Connection{}, nil, errors.New("Attempt has already ended")
}

func (st *LocalState) attachLink(l ConnectorLink, conn Connection, locale string, newID func() string) (Connection, []string, error) {
	for _, existing := range st.Connections {
		if existing.ID != l.ReplaceConnectionID && conn.RemoteID != "" &&
			existing.OwnerID == conn.OwnerID && existing.RemoteID == conn.RemoteID {
			return Connection{}, nil, errReconnectMismatch
		}
	}
	if l.ReplaceConnectionID == "" {
		st.Connections = append(st.Connections, conn)
		return Connection{}, nil, nil
	}
	previous := st.Connection(l.ReplaceConnectionID)
	if previous == nil || previous.Revision != l.ReplaceRevision || !sameConnectorAccount(*previous, conn) {
		return Connection{}, nil, errReconnectMismatch
	}
	for _, g := range st.ConnectionGrants {
		if g.ConnectionID == previous.ID && g.WorkItemID == "" && len(g.Actions) > 0 &&
			ValidateGrant(conn, ConnectionGrantInput{Actions: g.Actions, Resources: g.Resources, Recipients: g.Recipients}) != nil {
			return Connection{}, nil, errReconnectMismatch
		}
	}
	replaced := *previous
	conn.ID = previous.ID
	conn.Alias, conn.Created, conn.Revision = previous.Alias, previous.Created, previous.Revision+1
	expired := st.ExpireIntents(func(in ConnectorIntent) bool { return in.ConnectionID == previous.ID })
	*previous = conn
	for i := range st.ConnectionGrants {
		g := &st.ConnectionGrants[i]
		if g.ConnectionID == conn.ID && g.WorkItemID != "" {
			g.Actions = []string{}
			g.Revision++
		}
	}
	if replaced.RemoteID != conn.RemoteID {
		replaced.ID = newID()
		retired, retiredApprovals := st.RetireUnlinked(replaced, locale)
		return retired, append(expired, retiredApprovals...), nil
	}
	return Connection{}, expired, nil
}

var errReconnectMismatch = errors.New("The previous connection was kept. Reconnect the same account with all its granted tools.")

func sameConnectorAccount(old, next Connection) bool {
	return old.AppID == next.AppID && old.OwnerID == next.OwnerID && old.Organization == next.Organization &&
		strings.EqualFold(old.Subject, next.Subject)
}

func (st *LocalState) RemoveApp(id, owner, locale string) (connections []Connection, links []ConnectorLink, expired []string) {
	st.SetInstalled(id, false)
	expired = st.ExpireIntents(func(in ConnectorIntent) bool {
		conn := st.Connection(in.ConnectionID)
		return conn != nil && conn.AppID == id
	})
	for i := range st.Connections {
		conn := &st.Connections[i]
		if conn.AppID == id && (conn.OwnerID == "" || conn.OwnerID == owner) && !conn.RevocationConfirmed &&
			(conn.RemoteID != "" || conn.Status != "disconnected") {
			expired = append(expired, st.MarkRevocation(conn, locale)...)
			connections = append(connections, *conn)
		}
	}
	for i := range st.ConnectorLinks {
		l := &st.ConnectorLinks[i]
		if l.AppID != id || l.OwnerID != owner || l.ConnectionID != "" {
			continue
		}
		if l.Status == "pending" {
			l.Status = "expired"
		}
		if l.Status == "expired" {
			l.DiscardPending = l.ProviderID != ""
			if l.DiscardPending {
				links = append(links, *l)
			}
		}
	}
	return connections, links, expired
}
