package connections

import (
	"context"
	"errors"
	"time"

	"yobo/server/internal/connectors"
	"yobo/server/internal/productcopy"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
)

func (c *Service) Grant(ctx context.Context, botID, connID string, p connectors.ConnectionGrantInput) error {
	st, _ := c.store.Snapshot()
	conn := st.Connection(connID)
	if conn == nil || conn.Status != "active" || st.Bot(botID) == nil {
		return errors.New("Bot or connected account not found")
	}
	if err := connectors.ValidateGrant(*conn, p); err != nil {
		return err
	}
	if len(p.Resources) > 0 {
		resources, err := c.Resources(ctx, connID)
		if err != nil {
			return err
		}
		for _, id := range p.Resources {
			ok := false
			for _, r := range resources {
				if r.ID == id {
					ok = true
				}
			}
			if !ok {
				return errors.New("Resource is not available to this account")
			}
		}
	}
	return c.store.Update("grant.changed", "", "", func(st *state.State) error {
		expired, err := st.SaveBotGrant(botID, connID, conn.Revision, p, state.ID)
		expireConnectorApprovals(st, expired)
		return err
	})
}
func (c *Service) bindingValid(st *state.State, r state.Run, b connectors.WorkBinding, action string, p connectors.ConnectorPayload) (*connectors.Connection, error) {
	current := st.Run(r.ID)
	w := st.WorkItem(r.WorkItemID)
	conn := st.Connection(b.ConnectionID)
	if r.DingTalkReceipt != "" && !c.work.RunAllowed(st, r) {
		return nil, errors.New("Connector authorization is no longer valid")
	}
	if current == nil || w == nil || w.ActiveRunID != r.ID || state.IsTerminal(w.Status) || w.Status == "cancelling" || current.Status == "cancelling" || (state.IsTerminal(current.Status) && current.Phase != "connector_handoff") || r.Role != "worker" || r.Source == "routine" || w.RoutineID != "" || st.Bot(r.BotID) == nil || b.BotID != r.BotID || b.WorkItemID != w.ID || conn == nil || conn.Status != "active" || conn.Revision != b.ConnectionRevision || !st.Install(conn.AppID).Enabled {
		return nil, errors.New("Connector authorization is no longer valid")
	}
	var grant *connectors.ConnectionGrant
	for i := range st.ConnectionGrants {
		g := &st.ConnectionGrants[i]
		if g.ID == b.GrantID {
			grant = g
		}
	}
	if err := connectors.ValidateBoundAction(*conn, grant, b, action, p); err != nil {
		return nil, err
	}
	return conn, nil
}

// CanReviewFrozen checks the same current work authorization used at dispatch.
func (c *Service) CanReviewFrozen(st *state.State, in connectors.ConnectorIntent, p connectors.ConnectorPayload) bool {
	run := st.Run(in.OriginRunID)
	binding := st.Binding(in.BindingID)
	if run == nil || binding == nil || binding.ConnectionID != in.ConnectionID || binding.ConnectionRevision != in.ConnectionRevision {
		return false
	}
	_, err := c.bindingValid(st, *run, *binding, in.Action, p)
	return err == nil
}

func bindingFromGrant(w work.WorkItem, conn connectors.Connection, g connectors.ConnectionGrant) connectors.WorkBinding {
	return connectors.WorkBinding{ID: state.ID(), WorkItemID: w.ID, BotID: w.BotID, ConnectionID: conn.ID, GrantID: g.ID, GrantRevision: g.Revision, ConnectionRevision: conn.Revision, Actions: append([]string{}, g.Actions...), Resources: append([]string{}, g.Resources...), Recipients: append([]string{}, g.Recipients...)}
}

func requestConnection(st *state.State, r state.Run, appID, reason string) string {
	w := st.WorkItem(r.WorkItemID)
	if w == nil {
		return ""
	}
	for _, q := range st.ConnectionRequests {
		if q.WorkItemID == w.ID && q.AppID == appID && q.Status == "pending" {
			return q.ID
		}
	}
	q := connectors.ConnectionRequest{ID: state.ID(), BotID: r.BotID, WorkItemID: w.ID, OriginRunID: r.ID, AppID: appID, Reason: reason, Status: "pending", Expires: stamp(time.Now().Add(24 * time.Hour))}
	st.ConnectionRequests = append(st.ConnectionRequests, q)
	w.ConnectorPending = q.ID
	w.Status = "waiting_connection"
	return q.ID
}

// Explicit chips select an account but never grant it. With no chip, a unique
// eligible grant can be used; ambiguous accounts always require user choice.
func (c *Service) Bind(r state.Run) error {
	if c == nil {
		return nil
	}
	return c.store.Update("connection_request.changed", r.ConversationID, r.ID, func(st *state.State) error {
		w := st.WorkItem(r.WorkItemID)
		if w == nil || r.Source == "routine" || w.RoutineID != "" {
			return nil
		}
		apps := map[string]string{}
		skills := map[string]*connectors.AppSkill{}
		if err := c.skills.Validate(&st.LocalState, r.BotID, r.AppRefs); err != nil {
			return err
		}
		for _, ref := range r.AppRefs {
			if skill := c.skills.Find(ref); skill != nil {
				if len(skill.Actions) == 0 {
					continue
				}
				skills[ref.AppID] = skill
			}
			apps[ref.AppID] = ref.ConnectionID
		}
		for _, g := range st.ConnectionGrants {
			if len(r.AppRefs) > 0 {
				continue
			}
			if g.BotID == r.BotID && len(g.Actions) > 0 && (g.WorkItemID == "" || g.WorkItemID == w.ID) {
				if conn := st.Connection(g.ConnectionID); conn != nil && conn.Status == "active" && st.Install(conn.AppID).Enabled {
					if _, ok := apps[conn.AppID]; !ok {
						apps[conn.AppID] = ""
					}
				}
			}
		}
		for appID, selected := range apps {
			already := false
			for _, b := range st.WorkBindings {
				if b.WorkItemID == w.ID {
					if conn := st.Connection(b.ConnectionID); conn != nil && conn.AppID == appID {
						already = true
					}
				}
			}
			if already {
				continue
			}
			candidates := []connectors.WorkBinding{}
			for _, g := range st.ConnectionGrants {
				conn := st.Connection(g.ConnectionID)
				if g.BotID == r.BotID && len(g.Actions) > 0 && (g.WorkItemID == "" || g.WorkItemID == w.ID) && conn != nil && conn.AppID == appID && conn.Status == "active" && (selected == "" || selected == conn.ID) {
					binding := bindingFromGrant(*w, *conn, g)
					if skill := skills[appID]; skill != nil {
						if g.WorkItemID != "" {
							continue
						}
						binding.Actions = skill.Actions
					}
					candidates = append(candidates, binding)
				}
			}
			if len(candidates) == 1 {
				st.WorkBindings = append(st.WorkBindings, candidates[0])
			} else if len(r.AppRefs) > 0 {
				requestConnection(st, r, appID, productcopy.Text(st.Settings.Locale(), "Choose the account, resources, and permissions for this work."))
			}
		}
		return nil
	})
}
func (c *Service) ResolveConnection(ctx context.Context, id string, p connectors.ResolveConnectionInput) error {
	return c.resolveConnection(ctx, id, p, nil)
}

func (c *Service) ResolveSyncedConnection(ctx context.Context, id string, p connectors.ResolveConnectionInput, guard state.SyncTransaction) error {
	return c.resolveConnection(ctx, id, p, &guard)
}

func (c *Service) resolveConnection(ctx context.Context, id string, p connectors.ResolveConnectionInput, guard *state.SyncTransaction) error {
	if p.RequestID == "" || len(p.RequestID) > 100 {
		return errors.New("Provide a request ID")
	}
	digest := hash("connection:" + id + marshal(p))
	st, _ := c.store.Snapshot()
	var req connectors.ConnectionRequest
	for _, q := range st.ConnectionRequests {
		if q.ID == id {
			req = q
		}
	}
	if req.ID == "" || req.WorkItemID != p.WorkItemID {
		return errors.New("Connection request not found")
	}
	if req.Status != "pending" {
		if req.DecisionID == p.RequestID && req.DecisionDigest == digest {
			return nil
		}
		return errors.New("This request has already ended")
	}
	work := st.WorkItem(req.WorkItemID)
	if work == nil || state.IsTerminal(work.Status) || work.Status == "cancelling" || work.ActiveRunID != req.OriginRunID || !instant(req.Expires).After(time.Now()) {
		return errors.New("This work is no longer waiting for this request")
	}
	var accountRevision, installRevision int
	if !p.Skip {
		conn := st.Connection(p.ConnectionID)
		if conn == nil || conn.AppID != req.AppID {
			return errors.New("Choose an account for the requested application")
		}
		accountRevision, installRevision = conn.Revision, st.Install(req.AppID).Revision
		grant := connectors.ConnectionGrantInput{Actions: p.Actions, Resources: p.Resources, Recipients: p.Recipients}
		if err := connectors.ValidateGrant(*conn, grant); err != nil {
			return err
		}
		resources, err := c.Resources(ctx, conn.ID)
		if err != nil {
			return err
		}
		for _, id := range p.Resources {
			ok := false
			for _, r := range resources {
				if r.ID == id {
					ok = true
				}
			}
			if !ok {
				return errors.New("Resource is not available to this account")
			}
		}
	}
	var stopRun string
	apply := guard.Wrap(state.SyncReceipt{WorkID: p.WorkItemID}, func(st *state.State) error {
		var q *connectors.ConnectionRequest
		for i := range st.ConnectionRequests {
			if st.ConnectionRequests[i].ID == id {
				q = &st.ConnectionRequests[i]
			}
		}
		w := st.WorkItem(req.WorkItemID)
		if q == nil || q.Status != "pending" || w == nil || state.IsTerminal(w.Status) || w.Status == "cancelling" || w.ActiveRunID != q.OriginRunID || !instant(q.Expires).After(time.Now()) {
			return errors.New("This work is no longer waiting for this request")
		}
		if origin := st.Run(q.OriginRunID); !p.Skip && origin != nil && origin.DingTalkReceipt != "" && !c.work.RunAllowed(st, *origin) {
			return errors.New("The DingTalk request is no longer authorized.")
		}
		q.DecisionID, q.DecisionDigest = p.RequestID, digest
		if p.Skip {
			q.Status = "skipped"
			// A request is visible before the Worker has necessarily exited.
			// Cancel a live attempt in this transaction and let it settle once.
			if origin := st.Run(q.OriginRunID); origin != nil && !state.IsTerminal(origin.Status) {
				stopRun = origin.ID
				return nil
			}
			c.work.Settle(st, w, "cancelled", "Connection request skipped.")
			return nil
		}
		conn, install := st.Connection(p.ConnectionID), st.Install(req.AppID)
		if conn == nil || conn.AppID != req.AppID || conn.Status != "active" || !install.Enabled {
			return errors.New("Account disconnected")
		}
		if conn.Revision != accountRevision || install.Revision != installRevision {
			return state.ErrSyncContext
		}
		if err := connectors.ValidateGrant(*conn, connectors.ConnectionGrantInput{Actions: p.Actions, Resources: p.Resources, Recipients: p.Recipients}); err != nil {
			return err
		}
		// Work grants remain independent of later edits to a remembered grant.
		g := connectors.ConnectionGrant{ID: state.ID(), BotID: q.BotID, ConnectionID: conn.ID, WorkItemID: w.ID, Actions: p.Actions, Resources: p.Resources, Recipients: p.Recipients, Revision: 1}
		kept := st.WorkBindings[:0]
		for _, b := range st.WorkBindings {
			existing := st.Connection(b.ConnectionID)
			if b.WorkItemID != w.ID || existing == nil || existing.AppID != conn.AppID {
				kept = append(kept, b)
			}
		}
		st.WorkBindings = kept
		st.ConnectionGrants = append(st.ConnectionGrants, g)
		st.WorkBindings = append(st.WorkBindings, bindingFromGrant(*w, *conn, g))
		if p.Remember {
			saved := g
			saved.ID = state.ID()
			saved.WorkItemID = ""
			replaced := false
			for i := range st.ConnectionGrants {
				old := &st.ConnectionGrants[i]
				if old.BotID == q.BotID && old.ConnectionID == conn.ID && old.WorkItemID == "" {
					saved.ID = old.ID
					saved.Revision = old.Revision + 1
					*old = saved
					replaced = true
				}
			}
			if !replaced {
				st.ConnectionGrants = append(st.ConnectionGrants, saved)
			}
		}
		q.Status = "selected"
		return nil
	})
	if p.Skip {
		return c.work.CancelPending(func(st *state.State) (string, error) {
			err := apply(st)
			return stopRun, err
		})
	}
	err := c.store.Update("grant.changed", "", "", apply)
	if err == nil {
		c.work.Wake()
	}
	return err
}
