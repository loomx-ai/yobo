package dingtalkchannel

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"yobo/server/internal/assistant"
	"yobo/server/internal/chat"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/state"
)

const (
	assistantTargetTest = "assistant_target_test"
	assistantNotice     = "assistant_notice"
)

func currentAssistantTarget(st *state.State) (*assistant.DingTalkTarget, *dingtalk.Receipt) {
	target := st.Assistant.DingTalkTarget
	receipt := st.AssistantDingTalkBinding(target)
	if receipt == nil {
		return nil, nil
	}
	return target, receipt
}

func assistantDingTalkBinding(account *dingtalk.Account, receipt *dingtalk.Receipt) *assistant.DingTalkTarget {
	return &assistant.DingTalkTarget{
		AccountID: account.ID, ReceiptID: receipt.ID, Robot: account.ClientID, CredentialVersion: account.CredentialVersion,
		Org: receipt.Target.Org, Owner: account.Owner, Staff: receipt.Target.Staff, Chat: receipt.Target.Conversation,
		Version: state.ID(),
	}
}

func assistantTestKey(account *dingtalk.Account) string {
	return assistantTargetTest + ":" + hash(account.CredentialVersion)
}

func assistantTargetStatus(st *state.State, account *dingtalk.Account, receipt *dingtalk.Receipt) string {
	key := receipt.ID + ":" + assistantTestKey(account)
	for _, d := range st.DingTalkOutbox {
		if d.ID == key {
			if d.State == "sent" {
				return "verified"
			}
			return d.State
		}
	}
	return "unverified"
}

func (s *Service) TestAssistantTarget(accountID, receiptID string) error {
	return s.store.Update("assistant.dingtalk_target", "", "", func(st *state.State) error {
		account, receipt := Account(st, accountID), Receipt(st, receiptID)
		if !st.Assistant.Enabled || !st.Assistant.Introduced || !st.AssistantDingTalkCandidate(account, receipt) {
			return errors.New("Choose a private conversation with your assistant, then send a test.")
		}
		key := assistantTestKey(account)
		status := assistantTargetStatus(st, account, receipt)
		if status == "unknown" {
			return errors.New("The test result is unknown. Send a new private message and test that conversation again.")
		}
		if status == "failed" || status == "revoked" {
			for i := range st.DingTalkOutbox {
				d := &st.DingTalkOutbox[i]
				if d.ID == receiptID+":"+key {
					d.State, d.FailureReason = "pending", ""
					return nil
				}
			}
		}
		dingtalk.QueueDelivery(&st.DingTalkOutbox, receiptID, key, dingTalkCopy("Yobo assistant reminder test."), dingtalk.Delivery{
			Kind: assistantTargetTest, Proactive: true,
			Assistant: &dingtalk.AssistantDelivery{CredentialVersion: account.CredentialVersion},
		})
		return nil
	})
}

func (s *Service) SetAssistantTarget(accountID, receiptID string) error {
	return s.store.Update("assistant.dingtalk_target", "", "", func(st *state.State) error {
		if accountID == "" && receiptID == "" {
			st.Assistant.DingTalkTarget = nil
			revokeUnsentAssistantNotices(st)
			return nil
		}
		account, receipt := Account(st, accountID), Receipt(st, receiptID)
		if !st.Assistant.Enabled || !st.Assistant.Introduced || !st.AssistantDingTalkCandidate(account, receipt) ||
			assistantTargetStatus(st, account, receipt) != "verified" {
			return errors.New("Verify reminders in your private DingTalk conversation first.")
		}
		if current, _ := currentAssistantTarget(st); current != nil && current.ReceiptID == receiptID {
			return nil
		}
		st.Assistant.DingTalkTarget = assistantDingTalkBinding(account, receipt)
		revokeUnsentAssistantNotices(st)
		return nil
	})
}

func (s *Service) AssistantTargets() (*assistant.DingTalkTargetView, []assistant.DingTalkTargetView) {
	st, _ := s.store.Snapshot()
	return assistantDingTalkTargets(&st, st.Assistant.DingTalkTarget, false)
}

func assistantDingTalkTargets(st *state.State, stored *assistant.DingTalkTarget, observation bool) (*assistant.DingTalkTargetView, []assistant.DingTalkTargetView) {
	selected := st.AssistantDingTalkBinding(stored)
	out := []assistant.DingTalkTargetView{}
	var selection *assistant.DingTalkTargetView
	if stored != nil && selected == nil {
		selection = &assistant.DingTalkTargetView{AccountID: stored.AccountID, ReceiptID: stored.ReceiptID, Status: "authorization_changed"}
	}
	seen := map[[3]string]int{}
	for i := len(st.DingTalkReceipts) - 1; i >= 0; i-- {
		receipt := &st.DingTalkReceipts[i]
		account := Account(st, receipt.Account)
		if !st.AssistantDingTalkCandidate(account, receipt) {
			continue
		}
		label := receipt.SenderName
		if label == "" {
			label = receipt.Target.Staff
		}
		status := "verified"
		if !observation {
			status = assistantTargetStatus(st, account, receipt)
		}
		view := assistant.DingTalkTargetView{
			AccountID: account.ID, ReceiptID: receipt.ID, AccountName: account.Name, Recipient: label,
			Status: status,
		}
		isSelected := selected != nil && selected.ID == receipt.ID
		if isSelected {
			selection = &view
		}
		key := [3]string{account.ID, receipt.Target.Org, receipt.Target.Conversation}
		if j, ok := seen[key]; ok {
			if isSelected || out[j].Status == "unverified" && view.Status != "unverified" && view.Status != "unknown" {
				out[j] = view
			}
		} else if len(out) < 20 {
			seen[key] = len(out)
			out = append(out, view)
		}
	}
	return selection, out
}

func QueueAssistantNotice(st *state.State, notice assistant.Notice, item assistant.FollowUp, now time.Time) {
	target, receipt := currentAssistantTarget(st)
	if target == nil || !st.Assistant.Enabled || !st.Assistant.Introduced || !item.ExpiresAt.After(now) ||
		assistantNoticeDelivery(st, notice.ID) != nil {
		return
	}
	title := truncateRunes(strings.Join(strings.Fields(item.Title), " "), 120)
	text := escapeDingTalkTitle(title)
	if text != "" {
		text += "\n\n"
	}
	text += dingTalkCopy("Open this reminder in Yobo, or quote this message and reply Continue.")
	dingtalk.QueueDelivery(&st.DingTalkOutbox, receipt.ID, "assistant:"+notice.ID, text, dingtalk.Delivery{
		Kind: assistantNotice, MessageID: notice.MessageID, Proactive: true,
		Assistant: &dingtalk.AssistantDelivery{
			NoticeID: notice.ID, CredentialVersion: target.CredentialVersion, TargetVersion: target.Version,
		},
	})
}

func escapeDingTalkTitle(title string) string {
	var text strings.Builder
	for _, r := range title {
		if strings.ContainsRune("!#()*+-.<>[]_`|~\\", r) {
			text.WriteByte('\\')
		}
		text.WriteRune(r)
	}
	return text.String()
}

func assistantNoticeDelivery(st *state.State, noticeID string) *dingtalk.Delivery {
	for i := range st.DingTalkOutbox {
		d := &st.DingTalkOutbox[i]
		if d.Kind == assistantNotice && d.Assistant != nil && d.Assistant.NoticeID == noticeID {
			return d
		}
	}
	return nil
}

func AssistantDingTalkDelivery(st *state.State, noticeID string) (id, status string) {
	if d := assistantNoticeDelivery(st, noticeID); d != nil {
		return d.ID, d.State
	}
	return "", ""
}

var cloudReceiptID = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.+=@-]{0,199}$`)

func AssistantDingTalkReceipt(st *state.State, noticeID string) string {
	d := assistantNoticeDelivery(st, noticeID)
	if d != nil && d.State == "sent" {
		for _, part := range d.SentParts {
			for _, id := range part.IDs {
				if cloudReceiptID.MatchString(id) {
					return id
				}
			}
		}
	}
	return ""
}

func AssistantUsesDingTalk(st *state.State, noticeID string, now time.Time) bool {
	if d := assistantNoticeDelivery(st, noticeID); d != nil {
		switch d.State {
		case "sending", "sent", "unknown":
			return true
		case "pending", "failed":
			return assistantDeliveryAllowed(st, *d, now)
		}
	}
	return false
}

func revokeUnsentAssistantNotices(st *state.State) {
	for i := range st.DingTalkOutbox {
		d := &st.DingTalkOutbox[i]
		if d.Kind == assistantNotice && (d.State == "pending" || d.State == "failed") {
			d.State = "revoked"
		}
	}
}

func assistantDeliveryAllowed(st *state.State, d dingtalk.Delivery, now time.Time) bool {
	if d.Assistant == nil {
		return d.Kind != assistantNotice && d.Kind != assistantTargetTest
	}
	if !st.Assistant.Enabled || !st.Assistant.Introduced {
		return false
	}
	switch d.Kind {
	case assistantTargetTest:
		receipt := Receipt(st, d.Receipt)
		if receipt == nil {
			return false
		}
		account := Account(st, receipt.Account)
		return st.AssistantDingTalkCandidate(account, receipt) && account.CredentialVersion == d.Assistant.CredentialVersion
	case assistantNotice:
		target, receipt := currentAssistantTarget(st)
		notice := st.Assistant.Notice(d.Assistant.NoticeID)
		return target != nil && receipt.ID == d.Receipt &&
			target.Version == d.Assistant.TargetVersion && target.CredentialVersion == d.Assistant.CredentialVersion &&
			notice != nil && st.Assistant.SyncEnabled == (notice.DeliveryEpoch > 0) && st.Assistant.CanSignal(*notice, now) &&
			st.AssistantNoticeCurrent(d.Assistant.NoticeID, now) &&
			slices.ContainsFunc(st.Messages, func(m chat.Message) bool { return m.ID == d.MessageID && m.Unread })
	}
	return false
}
