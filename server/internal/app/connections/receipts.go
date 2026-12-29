package connections

import (
	"context"
	"errors"
	"time"

	"yobo/server/internal/connectors"
	"yobo/server/internal/connectors/hosted"
	"yobo/server/internal/productcopy"
	"yobo/server/internal/state"
)

// ReconcileRestoredReceipts only looks up outcomes independently retained by hosted providers.
// The restored action remains quarantined until a provider confirms the original outcome.
func (c *Service) ReconcileRestoredReceipts(ctx context.Context) {
	owner := c.linkOwner()
	if owner == "" || !c.store.SyncRecoveryPending() {
		return
	}
	snapshot, _ := c.store.Snapshot()
	if snapshot.Sync.RecoveryID == "" || snapshot.EnvironmentHold == "" {
		return
	}
	for i := range snapshot.ConnectorIntents {
		intent := &snapshot.ConnectorIntents[i]
		if intent.Status != "unknown" || intent.RecoveryReviewClosed {
			continue
		}
		if ctx.Err() != nil || c.linkOwner() != owner || !c.store.SyncRecoveryPending() {
			return
		}
		lookup, cancel := context.WithTimeout(ctx, 5*time.Second)
		_, _ = c.checkReceipt(lookup, owner, &snapshot, intent.ID)
		cancel()
	}
}

// CloseRecoveryReview acknowledges an unknown outcome without changing the execution record.
func (c *Service) CloseRecoveryReview(id, reviewID string) error {
	return c.store.Update("connector_action.recovery_review_closed", "", "", func(st *state.State) error {
		intent := st.Intent(id)
		if intent == nil || intent.Status != "unknown" || reviewID == "" || intent.RecoveryReviewID != reviewID {
			return errors.New("This recovery review has changed. Refresh and check the current result.")
		}
		intent.RecoveryReviewClosed = true
		return nil
	})
}

func (c *Service) CheckReceipt(ctx context.Context, id string) (connectors.ConnectorReceipt, error) {
	owner := c.linkOwner()
	snapshot, _ := c.store.Snapshot()
	return c.checkReceipt(ctx, owner, &snapshot, id)
}

func (c *Service) checkReceipt(ctx context.Context, owner string, snapshot *state.State, id string) (connectors.ConnectorReceipt, error) {
	in := snapshot.Intent(id)
	notFound := errors.New("No hosted receipt is available for this action.")
	if owner == "" || in == nil {
		return connectors.ConnectorReceipt{}, notFound
	}
	conn := snapshot.Connection(in.ConnectionID)
	if conn == nil || conn.OwnerID != owner || conn.RemoteID == "" {
		return connectors.ConnectorReceipt{}, notFound
	}
	if in.Status != "unknown" || (in.ReceiptID == "" && snapshot.Sync.RecoveryID == "") {
		return connectors.ConnectorReceipt{}, notFound
	}
	p, ok := c.provider(conn.AppID).(*hosted.Provider)
	if !ok {
		return connectors.ConnectorReceipt{}, notFound
	}

	receipt, err := p.Recover(ctx, owner, id)
	if err != nil {
		return connectors.ConnectorReceipt{}, err
	}
	err = c.withLinkOwner(owner, func() error {
		return c.store.Update("connector_action."+receipt.Status, "", in.OriginRunID, func(st *state.State) error {
			current := st.Intent(id)
			if st.Sync.DataEpoch != snapshot.Sync.DataEpoch || st.Sync.RecoveryID != snapshot.Sync.RecoveryID ||
				current == nil || current.Status != "unknown" || current.ReceiptID != in.ReceiptID ||
				current.ConnectionID != in.ConnectionID || current.ConnectionRevision != in.ConnectionRevision ||
				current.OriginRunID != in.OriginRunID || current.WorkItemID != in.WorkItemID {
				return notFound
			}
			connection := st.Connection(current.ConnectionID)
			if connection == nil || connection.OwnerID != owner || connection.RemoteID != conn.RemoteID || connection.AppID != conn.AppID {
				return notFound
			}
			receipt.Summary = productcopy.Text(st.Settings.Locale(), receipt.Summary)
			for i := range st.ConnectorReceipts {
				saved := &st.ConnectorReceipts[i]
				if saved.IntentID != id {
					continue
				}
				if current.ReceiptID == "" {
					return notFound
				}
				if saved.ID != current.ReceiptID || saved.Status != "unknown" {
					continue
				}
				saved.Status, saved.ProviderID, saved.URL = receipt.Status, receipt.ProviderID, receipt.URL
				saved.Summary = receipt.Summary
				current.Status, receipt = saved.Status, *saved
				return nil
			}
			if current.ReceiptID != "" {
				return notFound
			}
			// A backup can predate the local receipt for an operation the provider already ran.
			receipt.ID, receipt.Created = state.ID(), state.Now()
			receipt.IntentID, receipt.WorkItemID, receipt.ConnectionID = current.ID, current.WorkItemID, current.ConnectionID
			current.Status, current.ReceiptID = receipt.Status, receipt.ID
			st.ConnectorReceipts = append(st.ConnectorReceipts, receipt)
			return nil
		})
	})
	if err != nil {
		return connectors.ConnectorReceipt{}, err
	}
	return receipt, nil
}
