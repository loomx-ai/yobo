package execution

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"yobo/server/internal/app/dingtalkchannel"
	"yobo/server/internal/connectors"
	"yobo/server/internal/state"
)

var errApprovalExpired = errors.New("The approval deadline has expired.")

func (a *Service) waitApproval(ctx context.Context, r state.Run, name string, raw json.RawMessage, baseline string) error {
	if runApprovalMode(r) == "full" {
		return ctx.Err()
	}
	p := state.Approval{ID: state.ID(), RunID: r.ID, Tool: name, Arguments: raw, Digest: hash(name + string(raw) + baseline + r.ID), Baseline: baseline, Status: "pending", Created: state.Now(), Expires: time.Now().Add(30 * time.Minute).UTC().Format(time.RFC3339Nano)}
	if e := a.store.Update("approval.created", r.ConversationID, r.ID, func(st *state.State) error {
		v := st.Run(r.ID)
		if v == nil || terminal(v.Status) || v.Status == "cancelling" || ctx.Err() != nil {
			return errors.New("The Run has stopped.")
		}
		st.Approvals = append(st.Approvals, p)
		setRunState(st, v, "waiting_approval", v.Phase, "", nil)
		return nil
	}); e != nil {
		return e
	}
	ch, unsub := a.store.Subscribe()
	defer unsub()
	timer := time.NewTimer(30 * time.Minute)
	defer timer.Stop()
	for {
		st, _ := a.store.Snapshot()
		v := st.Approval(p.ID)
		if v == nil {
			return errors.New("Approval record not found.")
		}
		if v.Status == "approved" || v.Status == "rejected" {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if v.Status == "rejected" {
				return errors.New("The user rejected this operation. Do not bypass the rejection to perform the same operation.")
			}
			return nil
		}
		if v.Status == "expired" {
			return errApprovalExpired
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ch:
		case <-timer.C:
			if err := a.store.Update("approval.expired", r.ConversationID, r.ID, func(st *state.State) error {
				if p := st.Approval(p.ID); p != nil && (p.Status == "pending" || p.Status == "deferred") {
					p.Status = "expired"
				}
				return nil
			}); err != nil {
				return err
			}
		}
	}
}
func (a *Service) Resolve(id, digest, decision string) error {
	return a.resolveApproval(id, digest, decision, connectors.ApprovalActor{}, nil)
}

func (a *Service) ResolveSyncedApproval(id, digest, decision string, actor connectors.ApprovalActor, tx state.SyncTransaction) error {
	return a.resolveApproval(id, digest, decision, actor, &tx)
}

func (a *Service) resolveApproval(id, digest, decision string, actor connectors.ApprovalActor, tx *state.SyncTransaction) error {
	if decision != "approved" && decision != "rejected" && decision != "deferred" {
		return errors.New("Invalid approval decision.")
	}
	if a.connectors != nil {
		if handled, err := a.connectors.ResolveApprovalWithTransaction(id, digest, decision, actor, tx); handled {
			return err
		}
	}
	return a.store.Update("approval.resolved", "", "", tx.Wrap(state.SyncReceipt{}, func(st *state.State) error {
		p := st.Approval(id)
		if p == nil || p.Digest != digest {
			return errors.New("The approval does not exist or the operation has changed.")
		}
		r := st.Run(p.RunID)
		expiry, _ := time.Parse(time.RFC3339Nano, p.Expires)
		if r == nil || terminal(r.Status) || r.Status == "cancelling" || time.Now().After(expiry) {
			return errors.New("The Run has stopped or the approval is no longer valid.")
		}
		if r.DingTalkReceipt != "" && !dingtalkchannel.RunAllowed(st, *r) {
			return errors.New("DingTalk access was revoked.")
		}
		if p.Status == decision {
			return nil
		}
		if p.Status != "pending" && p.Status != "deferred" {
			return errors.New("The approval has already been handled.")
		}
		p.Status = decision
		if p.IntentID == "" && r.Status == "waiting_approval" && decision != "deferred" {
			// An expired native approval must stop the attempt before it can resume.
			for _, other := range st.Approvals {
				if other.RunID == r.ID && other.IntentID == "" && (other.Status == "pending" || other.Status == "deferred" || other.Status == "expired") {
					return nil
				}
			}
			setRunState(st, r, "running", r.Phase, "", nil)
		}
		return nil
	}))
}
