package dingtalkchannel

import (
	"slices"
	"strings"
	"time"

	"yobo/server/internal/dingtalk"
	"yobo/server/internal/state"
)

func assistantContinuation(text string) bool {
	switch strings.ToLower(strings.Trim(strings.TrimSpace(text), ".!\u3002\uff01")) {
	case "continue", "continue working", "\u7ee7\u7eed", "\u7ee7\u7eed\u5904\u7406", "\u7e7c\u7e8c", "\u7e7c\u7e8c\u8655\u7406":
		return true
	}
	return false
}

func assistantDingTalkReply(st *state.State, inbound dingtalk.Receipt, text string, quote dingtalk.Quote) (string, bool) {
	if !quote.Present || !assistantContinuation(text) {
		return "", false
	}
	account := Account(st, inbound.Account)
	target, receipt := currentAssistantTarget(st)
	configured := st.Assistant.DingTalkTarget
	sameChat := configured != nil && configured.AccountID == inbound.Account && configured.Chat == inbound.Target.Conversation
	exact := ""
	possiblyAssistant, multiple := false, false
	for _, delivery := range st.DingTalkOutbox {
		proof := delivery.Assistant
		if delivery.Kind != assistantNotice || proof == nil || proof.NoticeID == "" {
			continue
		}
		if quote.Preview != "" && (quote.Preview == delivery.Text || strings.HasPrefix(delivery.Text, quote.Preview+"\n")) {
			possiblyAssistant = true
		}
		for _, part := range delivery.SentParts {
			if part.QuoteTitle != "" && part.QuoteTitle == quote.Preview {
				possiblyAssistant = true
			}
			if !slices.ContainsFunc(part.IDs, func(id string) bool { return slices.Contains(quote.IDs, id) }) {
				continue
			}
			possiblyAssistant = true
			if target == nil || delivery.Receipt != receipt.ID || delivery.State != "sent" ||
				proof.TargetVersion != target.Version || proof.CredentialVersion != target.CredentialVersion {
				continue
			}
			if exact != "" && exact != proof.NoticeID {
				multiple = true
			}
			exact = proof.NoticeID
		}
	}
	if !possiblyAssistant {
		if !sameChat {
			return "", false
		}
		if len(quote.IDs) > 0 && receipt != nil {
			candidate := inbound
			candidate.Conversation = receipt.Conversation
			if findDingTalkQuote(st, candidate, dingtalk.Quote{IDs: quote.IDs}) != "" {
				return "", false
			}
		}
	}
	if account == nil || inbound.Target.Kind != "direct" || !account.AllowsDestination(inbound.Target) ||
		inbound.Target.Sender != account.Owner {
		return "", true
	}
	if target != nil && receipt != nil && exact != "" && !multiple &&
		inbound.CredentialVersion == target.CredentialVersion && inbound.Target.Staff == target.Staff &&
		sameDingTalkSender(inbound, receipt) {
		run, err := st.ContinueAssistantNotice(exact, text, "dingtalk:"+inbound.ID, time.Now())
		if err == nil && run.ID != "" {
			dingtalk.QueueNotice(&st.DingTalkOutbox, inbound.ID, "assistant_continue", dingTalkCopy("Continuing in Yobo."))
			return run.ID, true
		}
	}
	dingtalk.QueueNotice(&st.DingTalkOutbox, inbound.ID, "assistant_continue", dingTalkCopy("Open the original reminder in Yobo to continue."))
	return "", true
}
