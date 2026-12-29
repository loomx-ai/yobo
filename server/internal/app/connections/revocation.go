package connections

import (
	"context"
	"errors"
	"time"

	"yobo/server/internal/connectors"
	"yobo/server/internal/state"
)

func markConnectorRevocation(st *state.State, conn *connectors.Connection) {
	expireConnectorApprovals(st, st.MarkRevocation(conn, st.Settings.Locale()))
}

func (c *Service) Disconnect(id string) error {
	owner := c.linkOwner()
	var conn connectors.Connection
	err := c.withLinkOwner(owner, func() error {
		return c.store.Update("connection.changed", "", "", func(st *state.State) error {
			v := st.Connection(id)
			if v == nil || v.OwnerID != "" && v.OwnerID != owner {
				return errors.New("Connection not found")
			}
			if !v.RevocationConfirmed {
				markConnectorRevocation(st, v)
				conn = *v
			}
			return nil
		})
	})
	if err != nil || conn.ID == "" {
		return err
	}
	return c.revokeConnector(c.ctx, conn)
}

func (c *Service) revokeConnector(ctx context.Context, conn connectors.Connection) error {
	remote := conn.RemoteID
	if remote == "" {
		remote = conn.ID
	}
	key := [2]string{conn.OwnerID, remote}
	if _, busy := c.revocations.LoadOrStore(key, struct{}{}); busy {
		return connectors.ErrRevocationPending
	}
	defer c.revocations.Delete(key)

	match := func(current *connectors.Connection) bool {
		return current != nil && current.RevokedLocally && current.OwnerID == conn.OwnerID &&
			current.AppID == conn.AppID && current.Revision == conn.Revision && current.RemoteID == conn.RemoteID
	}
	st, _ := c.store.Snapshot()
	current := st.Connection(conn.ID)
	if !match(current) {
		return errors.New("Account changed; refresh first")
	}
	if current.RevocationConfirmed {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	p := c.provider(conn.AppID)
	if p == nil || p.Revoke(ctx, conn) != nil {
		return connectors.ErrRevocationPending
	}

	return c.store.Update("connection.changed", "", "", func(st *state.State) error {
		current := st.Connection(conn.ID)
		if !match(current) {
			return errors.New("Account changed; refresh first")
		}
		current.ConfirmRevocation(st.Settings.Locale())
		return nil
	})
}

func (c *Service) removeConnectorApp(id string) error {
	owner := c.linkOwner()
	var connections []connectors.Connection
	var links []connectors.ConnectorLink
	c.linkMu.Lock()
	err := c.withLinkOwner(owner, func() error {
		return c.store.Update("connector_app.changed", "", "", func(st *state.State) error {
			var expired []string
			connections, links, expired = st.RemoveApp(id, owner, st.Settings.Locale())
			expireConnectorApprovals(st, expired)
			return nil
		})
	})
	if err == nil {
		for _, l := range links {
			delete(c.linkURLs, l.ID)
		}
	}
	c.linkMu.Unlock()
	if err != nil {
		return err
	}

	var revokeErr error
	for _, conn := range connections {
		if err := c.revokeConnector(c.ctx, conn); err != nil {
			revokeErr = err
		}
	}
	for _, l := range links {
		ctx, cancel := context.WithTimeout(c.ctx, 15*time.Second)
		c.discardConnectorLink(ctx, l)
		cancel()
	}
	return revokeErr
}

func (c *Service) discardConnectorLink(ctx context.Context, l connectors.ConnectorLink) {
	p := c.provider(l.AppID)
	if p == nil {
		return
	}
	var conn connectors.Connection
	if err := p.CancelAttempt(ctx, l); err != nil {
		remote, active, err := p.Check(ctx, l)
		var ended connectors.AuthorizationEnded
		if !errors.As(err, &ended) {
			if err != nil || !active || remote.RemoteID == "" || remote.OwnerID != l.OwnerID {
				return
			}
			conn = remote
			conn.ID, conn.AppID, conn.Revision, conn.Created = l.ID, l.AppID, 1, state.Now()
		}
	}
	var revoke connectors.Connection
	err := c.withLinkOwner(l.OwnerID, func() error {
		return c.store.Update("connection.changed", "", "", func(st *state.State) error {
			for i := range st.ConnectorLinks {
				current := &st.ConnectorLinks[i]
				if current.ID == l.ID && current.ProviderID == l.ProviderID && current.DiscardPending {
					revoke = retireUnlinkedConnection(st, conn)
					current.DiscardPending, current.ProviderID = false, ""
					break
				}
			}
			return nil
		})
	})
	if err == nil && revoke.ID != "" {
		_ = c.revokeConnector(ctx, revoke)
	}
}

func (c *Service) abandonConnectorLink(ctx context.Context, p Provider, l connectors.ConnectorLink) {
	if l.OwnerID != "" {
		l.Status, l.DiscardPending = "expired", true
		saved := false
		err := c.store.Update("connection.changed", "", "", func(st *state.State) error {
			for _, existing := range st.ConnectorLinks {
				if existing.ID == l.ID {
					return nil
				}
			}
			st.ConnectorLinks = append(st.ConnectorLinks, l)
			saved = true
			return nil
		})
		if err == nil {
			if saved {
				c.discardConnectorLink(ctx, l)
			}
			return
		}
	}
	_ = p.CancelAttempt(ctx, l)
}
