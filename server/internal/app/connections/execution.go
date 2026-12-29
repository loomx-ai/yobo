package connections

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"yobo/server/internal/connectors"
	"yobo/server/internal/productcopy"
	"yobo/server/internal/state"
)

func (c *Service) ResolveApprovalWithTransaction(id, digest, decision string, actor connectors.ApprovalActor, tx *state.SyncTransaction) (bool, error) {
	st, _ := c.store.Snapshot()
	ap := st.Approval(id)
	if ap == nil || ap.IntentID == "" {
		return false, nil
	}
	err := c.store.Update("approval.resolved", "", "", tx.Wrap(state.SyncReceipt{}, func(st *state.State) error {
		p := st.Approval(id)
		if p == nil {
			return errors.New("Approval expired or already handled")
		}
		in := st.Intent(p.IntentID)
		if p.Digest != digest || in == nil {
			return errors.New("Approval content changed")
		}
		if p.Status == decision {
			return nil
		}
		w := st.WorkItem(in.WorkItemID)
		r := st.Run(in.OriginRunID)
		if w == nil || state.IsTerminal(w.Status) || w.ActiveRunID != in.OriginRunID || r == nil || r.Status == "cancelling" || time.Now().After(instant(in.Expires)) || (!slices.Contains([]string{"awaiting_approval", "deferred"}, in.Status)) {
			return errors.New("Approval expired or already handled")
		}
		if decision == "approved" && r.DingTalkReceipt != "" && !c.work.RunAllowed(st, *r) {
			return errors.New("The DingTalk request is no longer authorized.")
		}
		p.Status = decision
		if decision == "approved" {
			in.Status = "approved"
			in.ApprovedBy = actor
		} else if decision == "rejected" {
			in.Status = "rejected"
			in.SealedPayload = ""
		} else {
			in.Status = "deferred"
		}
		return nil
	}))
	if err == nil {
		c.work.Wake()
	}
	return true, err
}

// Called by the scheduler. It never occupies an engine callback. CAS in Store
// determines ordering with cancellation and revocation before the only send.
func (c *Service) Tick() {
	if !c.dispatchMu.TryLock() {
		return
	}
	defer c.dispatchMu.Unlock()
	c.resumeConnections()
	st := c.store.BusinessView()
	for _, in := range st.ConnectorIntents {
		if in.Status == "dispatching" || in.Status == "succeeded" || in.Status == "unknown" || in.Status == "failed" {
			continue
		}
		if time.Now().After(instant(in.Expires)) || in.Status == "expired" || in.Status == "rejected" {
			if in.Status == "expired" || in.Status == "rejected" {
				ap, w, r := st.Approval(in.ApprovalID), st.WorkItem(in.WorkItemID), st.Run(in.OriginRunID)
				if in.SealedPayload == "" && (ap == nil || ap.Status == "rejected") &&
					(w == nil || w.ConnectorPending != in.ID || r == nil || !state.IsTerminal(r.Status)) {
					continue
				}
			}
			_ = c.store.Update("connector_action.rejected", "", in.OriginRunID, func(st *state.State) error {
				v := st.Intent(in.ID)
				if v == nil || v.Status == "dispatching" {
					return nil
				}
				if v.Status != "rejected" {
					v.Status = "expired"
				}
				v.SealedPayload = ""
				if p := st.Approval(v.ApprovalID); p != nil && p.Status != "rejected" {
					p.Status = "expired"
				}
				w := st.WorkItem(v.WorkItemID)
				r := st.Run(v.OriginRunID)
				if w != nil && w.ConnectorPending == v.ID && r != nil && state.IsTerminal(r.Status) {
					w.ConnectorPending = ""
					c.work.Settle(st, w, "cancelled", "The connector action was denied or expired and was not sent.")
				}
				return nil
			})
			continue
		}
		if in.Status != "approved" || !in.Handoff {
			continue
		}
		c.dispatch(in)
	}
}
func (c *Service) dispatch(in connectors.ConnectorIntent) {
	p, err := connectors.OpenPayload(c.secrets, in)
	if err != nil {
		c.failBeforeDispatch(in, "The approval details are unavailable. Start the action again.")
		return
	}
	st, _ := c.store.Snapshot()
	r := st.Run(in.OriginRunID)
	b := st.Binding(in.BindingID)
	if r == nil || b == nil {
		c.failBeforeDispatch(in, "The work permission has expired.")
		return
	}
	conn, err := c.bindingValid(&st, *r, *b, in.Action, p)
	if err != nil {
		c.failBeforeDispatch(in, "Work permissions changed and invalidated the original approval.")
		return
	}
	provider := c.provider(conn.AppID)
	if provider == nil {
		c.failBeforeDispatch(in, "The connector is unavailable.")
		return
	}
	ctx, cancel := context.WithTimeout(c.ctx, 45*time.Second)
	defer cancel()
	check := p
	baseline, err := provider.Inspect(ctx, *conn, in.Action, &check)
	raw, _ := json.Marshal(check)
	if err != nil || baseline != in.Baseline || hash(string(raw)) != in.PayloadDigest {
		c.failBeforeDispatch(in, "The target or reply address changed. The original approval expired; verify the details again.")
		return
	}
	err = c.store.Update("connector_action.dispatched", "", in.OriginRunID, func(st *state.State) error {
		// Inspect may have started before the desktop handed the host over.
		if c.work.Suspended != nil && c.work.Suspended() {
			return errors.New("Host handover in progress")
		}
		v := st.Intent(in.ID)
		if v == nil || v.Status != "approved" || !v.Handoff || v.Version != connectors.ActionVersion || time.Now().After(instant(v.Expires)) || st.EnvironmentHold != "" {
			return errors.New("Intent is not dispatchable")
		}
		if _, err := c.bindingValid(st, *r, *b, in.Action, p); err != nil {
			return err
		}
		v.Status = "dispatching"
		return nil
	})
	if err != nil {
		return
	}
	receipt, err := provider.Execute(ctx, *conn, in.Action, p, in.ID)
	if err != nil || receipt.ProviderID == "" {
		receipt = connectors.ConnectorReceipt{Status: "unknown", Summary: "Verify the result with the provider. Yobo will not resend the action automatically."}
		var declined connectors.Rejected
		if errors.As(err, &declined) {
			receipt.Status = "failed"
			receipt.Summary = "The provider rejected the operation and no write was made. Check the connection or resource permissions before trying again."
		}
	} else {
		receipt.Status = "succeeded"
	}
	receipt.ID, receipt.IntentID, receipt.WorkItemID, receipt.ConnectionID, receipt.Created = state.ID(), in.ID, in.WorkItemID, in.ConnectionID, state.Now()
	settle := func(sameAccount bool) error {
		// A failed local commit deliberately leaves dispatching. Startup recovery
		// converts it to unknown, never a replayable failure.
		return c.store.Update("connector_action."+receipt.Status, "", in.OriginRunID, func(st *state.State) error {
			v := st.Intent(in.ID)
			if v == nil || v.Status != "dispatching" {
				return errors.New("Intent state changed")
			}
			if receipt.Status != "succeeded" {
				receipt.Summary = productcopy.Text(st.Settings.Locale(), receipt.Summary)
			}
			v.Status, v.ReceiptID, v.SealedPayload = receipt.Status, receipt.ID, ""
			st.ConnectorReceipts = append(st.ConnectorReceipts, receipt)
			w := st.WorkItem(in.WorkItemID)
			if w != nil && w.ConnectorPending == in.ID && !sameAccount {
				w.ConnectorPending = ""
				w.Result = ""
				c.work.Settle(st, w, "interrupted", "Sign in to the original LoomX account to inspect this connector receipt.")
				return nil
			}
			if w != nil && w.ConnectorPending == in.ID {
				w.ConnectorPending = ""
				w.Result = receipt.Summary
				if receipt.Status == "unknown" || receipt.Status == "failed" {
					w.Result = ""
					status := "interrupted"
					if receipt.Status == "failed" {
						status = "failed"
					}
					c.work.Settle(st, w, status, receipt.Summary)
				} else {
					w.Status = "completed"
					w.ResultVersion++
					st.Deliveries = append(st.Deliveries, c.work.Delivery(st, w))
				}
			}
			c.work.SyncReplies(st)
			return nil
		})
	}
	if conn.OwnerID == "" {
		_ = settle(true)
	} else {
		_ = c.account.WithUser(func(current string) error { return settle(current == conn.OwnerID) })
	}
}
func (c *Service) failBeforeDispatch(in connectors.ConnectorIntent, reason string) {
	_ = c.store.Update("connector_action.rejected", "", in.OriginRunID, func(st *state.State) error {
		v := st.Intent(in.ID)
		if v != nil && (v.Status == "approved" || v.Status == "awaiting_approval" || v.Status == "deferred") {
			v.Status = "expired"
			v.SealedPayload = ""
			if ap := st.Approval(v.ApprovalID); ap != nil {
				ap.Status = "expired"
			}
			if w := st.WorkItem(v.WorkItemID); w != nil && w.ConnectorPending == v.ID {
				w.ConnectorPending = ""
				c.work.Settle(st, w, "cancelled", reason)
			}
		}
		return nil
	})
}
func (c *Service) resumeConnections() {
	view := c.store.BusinessView()
	if !slices.ContainsFunc(view.ConnectionRequests, func(q connectors.ConnectionRequest) bool {
		w := view.WorkItem(q.WorkItemID)
		if w == nil || w.ActiveRunID != q.OriginRunID || state.IsTerminal(w.Status) {
			return false
		}
		return q.Status == "pending" && time.Now().After(instant(q.Expires)) || canResumeConnection(&view, q)
	}) {
		return
	}
	_ = c.store.Update("connection_request.changed", "", "", func(st *state.State) error {
		for i := range st.ConnectionRequests {
			q := &st.ConnectionRequests[i]
			w := st.WorkItem(q.WorkItemID)
			if w == nil || w.ActiveRunID != q.OriginRunID || state.IsTerminal(w.Status) {
				continue
			}
			r := st.Run(q.OriginRunID)
			if q.Status == "pending" && time.Now().After(instant(q.Expires)) {
				q.Status = "expired"
				if r != nil && state.IsTerminal(r.Status) {
					w.ConnectorPending = ""
					c.work.Settle(st, w, "cancelled", "The connection request expired.")
				}
			}
			if !canResumeConnection(st, *q) {
				continue
			}
			for j := range st.ConnectionRequests {
				other := &st.ConnectionRequests[j]
				if other.WorkItemID == w.ID && other.Status == "selected" {
					other.Status = "resumed"
				}
			}
			w.ConnectorPending = ""
			c.work.Continue(st, w, *r, state.ID(), "", "The user selected a connector account and permissions. Use only the tools available for this turn and do not replay previous operations.")
		}
		return nil
	})
}

func canResumeConnection(st *state.State, q connectors.ConnectionRequest) bool {
	if q.Status != "selected" || st.EnvironmentHold != "" {
		return false
	}
	r := st.Run(q.OriginRunID)
	return r != nil && r.Phase == "connector_handoff" && state.IsTerminal(r.Status) &&
		!slices.ContainsFunc(st.ConnectionRequests, func(other connectors.ConnectionRequest) bool {
			return other.WorkItemID == q.WorkItemID && other.Status == "pending"
		})
}

func Recover(st *state.State) {
	expireConnectorApprovals(st, st.LocalState.Recover(st.Settings.Locale(), state.ID))
	if st.EnvironmentHold == state.RestoreEnvironmentHold {
		// Execution recovery settles connector waits with the rest of the Work.
		return
	}
	for i := range st.WorkItems {
		w := &st.WorkItems[i]
		if w.ConnectorPending != "" {
			w.ConnectorPending = ""
			if !state.IsTerminal(w.Status) {
				w.Status = "interrupted"
				w.Error = productcopy.Text(st.Settings.Locale(), "The restart invalidated pending connector work. Check the provider result before trying again.")
			}
		}
	}
}
