package connections

import (
	"context"
	"errors"
	"time"

	"yobo/server/internal/connectors"
	"yobo/server/internal/connectors/hosted"
	"yobo/server/internal/loomxaccount"
	"yobo/server/internal/state"
)

func (c *Service) linkOwner() string {
	if c.account == nil {
		return ""
	}
	return c.account.Status().UserID
}

// Account changes also take this lock before updating the store.
func (c *Service) withLinkOwner(owner string, update func() error) error {
	if c.account == nil {
		return update()
	}
	return c.account.WithUser(func(current string) error {
		if current != owner {
			return loomxaccount.ErrLogin
		}
		return update()
	})
}

func (c *Service) LinkAuthorization(id string) (string, error) {
	c.linkMu.Lock()
	defer c.linkMu.Unlock()
	owner := c.linkOwner()
	st, _ := c.store.Snapshot()
	l := st.Link(id, owner)
	u := c.linkURLs[id]
	if l.Status != "pending" || !time.Now().Before(instant(l.Expires)) || !hosted.ValidAuthorizationURL(l.AppID, u) {
		return "", errors.New("Authorization attempt expired; try again")
	}
	return u, nil
}

func (c *Service) Begin(ctx context.Context, appID string, p connectors.ConnectorLinkInput) (connectors.ConnectorLinkResult, error) {
	c.linkOpsMu.Lock()
	defer c.linkOpsMu.Unlock()
	provider := c.provider(appID)
	if provider == nil || !connectors.ValidApp(appID) || appID == connectors.WritingAppID {
		return connectors.ConnectorLinkResult{}, errors.New("This connector is not configured")
	}
	owner := c.linkOwner()
	st, _ := c.store.Snapshot()
	install := st.Install(appID)
	revision := 0
	if p.ReplaceConnectionID != "" {
		previous := st.Connection(p.ReplaceConnectionID)
		if previous == nil || previous.AppID != appID || previous.OwnerID != owner || previous.Status == "revocation_pending" {
			return connectors.ConnectorLinkResult{}, errors.New("Selected account is unavailable")
		}
		p.Alias, revision = previous.Alias, previous.Revision
	}
	if err := connectors.NormalizeAuthorization(appID, &p); err != nil {
		return connectors.ConnectorLinkResult{}, err
	}
	id := state.ID()
	linked, err := provider.Begin(ctx, appID, owner, p)
	if err != nil {
		return connectors.ConnectorLinkResult{}, err
	}
	l := connectors.ConnectorLink{ID: id, AppID: appID, Status: "pending", ProviderID: linked.ID, Expires: stamp(time.Now().Add(10 * time.Minute)), Actions: p.Actions,
		OwnerID: owner, ReplaceConnectionID: p.ReplaceConnectionID, ReplaceRevision: revision, AuthType: p.AuthType}
	c.linkMu.Lock()
	err = c.withLinkOwner(owner, func() error {
		return c.store.Update("connection.changed", "", "", func(st *state.State) error {
			if st.Install(appID) != install {
				l.Status, l.DiscardPending = "expired", true
				st.ConnectorLinks = append(st.ConnectorLinks, l)
				return nil
			}
			if l.ReplaceConnectionID != "" {
				prev := st.Connection(l.ReplaceConnectionID)
				if prev == nil || prev.OwnerID != owner || prev.Revision != l.ReplaceRevision || prev.Status == "revocation_pending" {
					return errors.New("Selected account is unavailable")
				}
			}
			st.SetInstalled(appID, true)
			st.ConnectorLinks = append(st.ConnectorLinks, l)
			return nil
		})
	})
	if err == nil && !l.DiscardPending {
		if c.linkURLs == nil {
			c.linkURLs = map[string]string{}
		}
		c.linkURLs[id] = linked.URL
	}
	c.linkMu.Unlock()
	if err != nil {
		if l.ProviderID != "" {
			cancelCtx, cancel := context.WithTimeout(c.ctx, 15*time.Second)
			defer cancel()
			c.abandonConnectorLink(cancelCtx, provider, l)
		}
		return connectors.ConnectorLinkResult{}, err
	}
	if l.DiscardPending {
		cancelCtx, cancel := context.WithTimeout(c.ctx, 15*time.Second)
		defer cancel()
		c.discardConnectorLink(cancelCtx, l)
		return connectors.ConnectorLinkResult{}, errors.New("Authorization attempt expired; try again")
	}
	return connectors.ConnectorLinkResult{ID: id, Status: l.Status, Expires: l.Expires, AuthorizationURL: linked.URL}, nil
}
func (c *Service) Check(ctx context.Context, id string) (connectors.ConnectorLinkResult, error) {
	c.linkOpsMu.Lock()
	defer c.linkOpsMu.Unlock()
	return c.checkLink(ctx, id)
}

func (c *Service) checkLink(ctx context.Context, id string) (connectors.ConnectorLinkResult, error) {
	st, _ := c.store.Snapshot()
	l := st.Link(id, c.linkOwner())
	if l.ID == "" {
		return connectors.ConnectorLinkResult{}, errors.New("Connection attempt not found")
	}
	result := connectors.ConnectorLinkResult{ID: id, Status: l.Status, Expires: l.Expires, ConnectionID: l.ConnectionID}
	if l.Status != "pending" {
		return result, nil
	}
	provider := c.provider(l.AppID)
	if provider == nil {
		return result, errors.New("Connector unavailable")
	}
	conn, active, err := provider.Check(ctx, l)
	if err != nil {
		var ended connectors.AuthorizationEnded
		if errors.As(err, &ended) {
			result.Status = string(ended)
			return result, c.finishLink(id, result.Status)
		}
		return result, err
	}
	if !active {
		if time.Now().After(instant(l.Expires)) {
			result.Status = "expired"
			return result, c.finishLink(id, result.Status)
		}
		return result, nil
	}
	if conn.OwnerID != l.OwnerID {
		return result, errors.New("Provider could not verify account identity")
	}
	if conn.Status != "" && conn.Status != "active" {
		result.Status = "failed"
		return result, c.finishLink(id, result.Status)
	}
	conn.ID, conn.AppID, conn.Status, conn.Revision, conn.Created = id, l.AppID, "active", 1, state.Now()
	if conn.AuthType == "" {
		conn.AuthType = l.AuthType
	}
	if conn.Actions == nil && l.AppID != "github" {
		conn.Actions = l.Actions
	}
	if conn.Subject == "" {
		return result, errors.New("Provider could not verify account identity")
	}
	var revoke connectors.Connection
	c.linkMu.Lock()
	err = c.withLinkOwner(l.OwnerID, func() error {
		return c.store.Update("connection.changed", "", "", func(st *state.State) error {
			var expired []string
			var err error
			revoke, expired, err = st.CompleteAttempt(l, conn, &result, st.Settings.Locale(), state.ID)
			expireConnectorApprovals(st, expired)
			return err
		})
	})
	if err == nil {
		delete(c.linkURLs, l.ID)
	}
	c.linkMu.Unlock()
	if err == nil && revoke.ID != "" {
		_ = c.revokeConnector(c.ctx, revoke)
	}
	return result, err
}

func retireUnlinkedConnection(st *state.State, conn connectors.Connection) connectors.Connection {
	retired, expired := st.RetireUnlinked(conn, st.Settings.Locale())
	expireConnectorApprovals(st, expired)
	return retired
}

func (c *Service) finishLink(id, status string) error {
	c.linkMu.Lock()
	defer c.linkMu.Unlock()
	err := c.store.Update("connection.changed", "", "", func(st *state.State) error {
		for i := range st.ConnectorLinks {
			if l := &st.ConnectorLinks[i]; l.ID == id && l.Status == "pending" {
				l.Status = status
				break
			}
		}
		return nil
	})
	if err == nil {
		delete(c.linkURLs, id)
	}
	return err
}

func (c *Service) CancelLink(ctx context.Context, id string) error {
	c.linkOpsMu.Lock()
	defer c.linkOpsMu.Unlock()
	st, _ := c.store.Snapshot()
	l := st.Link(id, c.linkOwner())
	if l.ID == "" {
		return errors.New("Connection attempt not found")
	}
	if l.Status != "pending" {
		return nil
	}
	if provider := c.provider(l.AppID); provider != nil {
		if err := provider.CancelAttempt(ctx, l); err != nil {
			return err
		}
	}
	return c.finishLink(id, "canceled")
}

func (c *Service) SyncCloudConnections(ctx context.Context) error {
	c.linkOpsMu.Lock()
	defer c.linkOpsMu.Unlock()
	st, _ := c.store.Snapshot()
	owner := c.linkOwner()
	discardCtx, stopDiscard := context.WithTimeout(ctx, 3*time.Second)
	for _, l := range st.ConnectorLinks {
		if discardCtx.Err() != nil {
			break
		}
		if l.DiscardPending && l.OwnerID == owner {
			c.discardConnectorLink(discardCtx, l)
		}
	}
	stopDiscard()
	for _, l := range st.ConnectorLinks {
		if l.Status == "pending" && l.OwnerID == owner {
			// Resolve locally started replacements before importing newly linked cloud accounts.
			if _, err := c.checkLink(ctx, l.ID); err != nil {
				return err
			}
		}
	}
	before, _ := c.store.Snapshot()
	connections, err := hosted.NewProvider(c.account).Connections(ctx, owner)
	if err != nil {
		return err
	}
	var changes connectors.SyncChanges
	err = c.withLinkOwner(owner, func() error {
		return c.store.Update("connection.changed", "", "", func(st *state.State) error {
			changes = st.LocalState.Sync(owner, st.Settings.Locale(), before.AppInstalls, connections, state.ID)
			expireConnectorApprovals(st, changes.ExpiredApprovals)
			return nil
		})
	})
	if err != nil || len(changes.PendingRevocations) == 0 {
		return err
	}
	revokeCtx, stopRevoke := context.WithTimeout(ctx, 3*time.Second)
	defer stopRevoke()
	for _, conn := range changes.PendingRevocations {
		if revokeCtx.Err() != nil {
			break
		}
		_ = c.revokeConnector(revokeCtx, conn)
	}
	return nil
}
