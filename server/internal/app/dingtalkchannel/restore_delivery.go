package dingtalkchannel

import (
	"reflect"
	"slices"
	"time"

	"yobo/server/internal/dingtalk"
	"yobo/server/internal/state"
)

// ReconcileRestoredDeliveries records the outcome of deliveries associated with
// the selected backup before recovery invalidates their Runs' delivery authority.
func ReconcileRestoredDeliveries(restored, origin *state.State) {
	if len(restored.DingTalkReceipts) == 0 {
		return
	}
	queue := dingtalk.IndexDeliveries(&restored.DingTalkOutbox)
	collectReplies(restored, time.Time{}, func(receipt, id, text string, delivery dingtalk.Delivery) *dingtalk.Delivery {
		// Only reconstruct stable result or question deliveries. Other notices
		// enter reconciliation when the backup already contains their outbox row.
		switch delivery.Kind {
		case "end", "result", "question":
		case "notice":
			if !delivery.Proactive {
				return nil
			}
		default:
			return nil
		}
		queued := queue(receipt, id, text, delivery)
		if queued != nil {
			queued.State = "unknown"
		}
		return queued
	})
	sent := make(map[string]dingtalk.Delivery)
	if origin != nil {
		for _, previous := range origin.DingTalkOutbox {
			if previous.State == "sent" {
				sent[previous.ID] = previous
			}
		}
	}
	for i := range restored.DingTalkOutbox {
		delivery := &restored.DingTalkOutbox[i]
		switch delivery.State {
		case "pending", "sending", "failed", "unknown":
		case "revoked":
			// Assistant test actions can reactivate a revoked row by ID.
			if delivery.Kind != assistantTargetTest {
				continue
			}
			delivery.State = "unknown"
		default:
			continue
		}
		previous, found := sent[delivery.ID]
		if !found || !sameDeliveryPayload(*delivery, previous) ||
			delivery.FileID != "" && !sameDeliveryArtifact(restored, origin, delivery.FileID) {
			continue
		}
		target := Receipt(restored, delivery.Receipt)
		previousTarget := Receipt(origin, delivery.Receipt)
		if target == nil || previousTarget == nil || target.Account != previousTarget.Account ||
			target.CredentialVersion != previousTarget.CredentialVersion || target.MessageID != previousTarget.MessageID ||
			target.Destination() != previousTarget.Destination() || target.Target.Org != previousTarget.Target.Org ||
			target.Target.Sender != previousTarget.Target.Sender {
			continue
		}
		delivery.State, delivery.FailureReason = "sent", ""
		delivery.Offset, delivery.SentParts = previous.Offset, previous.SentParts
	}
}

func sameDeliveryPayload(current, previous dingtalk.Delivery) bool {
	current.WorkDeliveryID, previous.WorkDeliveryID = current.WorkDelivery(), previous.WorkDelivery()
	current.Kind, previous.Kind = current.Purpose(), previous.Purpose()
	// Local message links and sender progress do not affect the provider payload.
	current.MessageID, previous.MessageID = "", ""
	current.State, previous.State = "", ""
	current.FailureReason, previous.FailureReason = "", ""
	current.Offset, previous.Offset = 0, 0
	current.SentParts, previous.SentParts = nil, nil
	return reflect.DeepEqual(current, previous)
}

func sameDeliveryArtifact(restored, origin *state.State, id string) bool {
	match := func(f state.StoredFile) bool { return f.ID == id }
	current := slices.IndexFunc(restored.Files, match)
	previous := slices.IndexFunc(origin.Files, match)
	if current < 0 || previous < 0 {
		return false
	}
	a, b := restored.Files[current], origin.Files[previous]
	return a.Checksum != "" && a.Checksum == b.Checksum && a.Name == b.Name && a.DingTalkVoice == b.DingTalkVoice
}
