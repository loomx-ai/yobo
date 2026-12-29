package dingtalkchannel

import (
	"errors"
	"slices"
	"time"

	"yobo/server/internal/assistant"
	"yobo/server/internal/state"
)

func (s *Service) SetAssistantObservation(accountID, receiptID string) error {
	return s.store.Update("assistant.dingtalk_observation", "", "", func(st *state.State) error {
		var scope *assistant.DingTalkTarget
		if accountID != "" || receiptID != "" {
			account, receipt := Account(st, accountID), Receipt(st, receiptID)
			if !st.Assistant.Enabled || !st.Assistant.Introduced || !st.AssistantDingTalkCandidate(account, receipt) {
				return errors.New("Choose your verified private conversation with the assistant.")
			}
			scope = assistantDingTalkBinding(account, receipt)
		}
		old := st.Assistant.DingTalkObservation
		if old == nil && scope == nil || old != nil && scope != nil &&
			!old.ObservationSince.IsZero() && st.AssistantDingTalkBinding(old) != nil &&
			old.AccountID == scope.AccountID && old.CredentialVersion == scope.CredentialVersion &&
			old.Robot == scope.Robot && old.Org == scope.Org && old.Chat == scope.Chat && old.Owner == scope.Owner && old.Staff == scope.Staff {
			return nil
		}
		if old != nil {
			clearDingTalkObservation(st, old)
		}
		if scope != nil {
			scope.ObservationSince = time.Now().UTC()
		}
		st.Assistant.DingTalkObservation = scope
		st.Assistant.Generation++
		return nil
	})
}

func (s *Service) AssistantObservationTargets() (*assistant.DingTalkTargetView, []assistant.DingTalkTargetView) {
	st, _ := s.store.Snapshot()
	return assistantDingTalkTargets(&st, st.Assistant.DingTalkObservation, true)
}

func clearDingTalkObservation(st *state.State, old *assistant.DingTalkTarget) {
	anchor := Receipt(st, old.ReceiptID)
	if anchor == nil {
		return
	}
	fromScope := func(id string) bool {
		m := st.Message(id)
		return m != nil && m.ConversationID == anchor.Conversation && m.Source == "dingtalk"
	}
	now := time.Now().UTC()
	for i := range st.Assistant.Items {
		if item := &st.Assistant.Items[i]; item.Actionable() && fromScope(item.EvidenceMessageID) {
			item.Close(assistant.Cancelled, "DingTalk observation access changed.", now)
		}
	}
	st.Assistant.Preferences = slices.DeleteFunc(st.Assistant.Preferences, func(p assistant.Preference) bool {
		return fromScope(p.EvidenceMessageID)
	})
}
