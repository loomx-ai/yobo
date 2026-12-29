package state

import (
	"strings"
	"time"

	"yobo/server/internal/assistant"
	"yobo/server/internal/chat"
	"yobo/server/internal/dingtalk"
)

func (st *State) AssistantDingTalkCandidate(account *dingtalk.Account, receipt *dingtalk.Receipt) bool {
	return st.DingTalkAvailable(account) && account.CredentialVersion != "" &&
		receipt != nil && receipt.CredentialVersion == account.CredentialVersion &&
		st.Assistant.BotID != "" && receipt.Bot == st.Assistant.BotID && receipt.Target.Kind == "direct" &&
		receipt.Conversation != "" && receipt.Target.Conversation != "" && receipt.Target.Staff != "" &&
		account.CanNotify(receipt) && account.AllowsDelivery(receipt) &&
		account.Match(receipt.Target, func(id string) bool { return st.Bot(id) != nil }).Bot == st.Assistant.BotID
}

func (st *State) AssistantDingTalkBinding(scope *assistant.DingTalkTarget) *dingtalk.Receipt {
	if scope == nil {
		return nil
	}
	var account *dingtalk.Account
	for i := range st.DingTalkAccounts {
		if st.DingTalkAccounts[i].ID == scope.AccountID {
			account = &st.DingTalkAccounts[i]
			break
		}
	}
	if account == nil || account.CredentialVersion != scope.CredentialVersion || account.ClientID != scope.Robot ||
		account.Org != scope.Org || account.Owner != scope.Owner {
		return nil
	}
	for i := range st.DingTalkReceipts {
		p := &st.DingTalkReceipts[i]
		if p.ID == scope.ReceiptID && st.AssistantDingTalkCandidate(account, p) &&
			p.Target.Conversation == scope.Chat && p.Target.Staff == scope.Staff {
			return p
		}
	}
	return nil
}

func (st *State) AssistantObservationAllowed(m chat.Message) bool {
	if m.ID == "" || m.Role != "user" || m.Source != "dingtalk" || m.Text == "" ||
		m.Quote != nil || len(m.Files) != 0 || len(m.Mentions) != 0 || m.ExchangeKind != "" ||
		!st.Assistant.Enabled || !st.Assistant.Introduced {
		return false
	}
	scope := st.Assistant.DingTalkObservation
	anchor := st.AssistantDingTalkBinding(scope)
	if anchor == nil || scope.ObservationSince.IsZero() || anchor.Conversation != m.ConversationID {
		return false
	}
	c := st.Conversation(m.ConversationID)
	if c == nil || c.BotID != st.Assistant.BotID || !strings.HasPrefix(c.Source, "dingtalk:") {
		return false
	}
	for i := len(st.DingTalkReceipts) - 1; i >= 0; i-- {
		p := &st.DingTalkReceipts[i]
		if p.ChatMessageID != m.ID {
			continue
		}
		received, err := time.Parse(time.RFC3339Nano, p.ObservationReceivedAt)
		return p.ObservationText && err == nil && received.After(scope.ObservationSince) &&
			!p.Revoked && p.Run == m.RunID && p.Conversation == c.ID &&
			p.Bot == st.Assistant.BotID && p.Account == scope.AccountID && p.CredentialVersion == scope.CredentialVersion &&
			p.Robot == scope.Robot && p.Target.Kind == "direct" && p.Target.Sender == scope.Owner &&
			p.Target.Staff == scope.Staff && p.Target.Org == scope.Org && p.Target.Conversation == scope.Chat
	}
	return false
}
