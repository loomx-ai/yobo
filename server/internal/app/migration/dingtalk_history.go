package migration

import (
	"crypto/sha256"
	"fmt"
	"strings"

	"yobo/server/internal/chat"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/state"
)

func DingTalkHistory(st *state.State, m state.Migration, source, target dingtalk.Account) ([]chat.Conversation, []dingtalk.ConversationHistory, map[string]string) {
	type route struct {
		source string
		row    dingtalk.ConversationHistory
	}
	byID := map[string]chat.Conversation{}
	bySource := map[string]int{}
	for _, c := range st.Conversations {
		if c.BotID == m.Source.Bot && strings.HasPrefix(c.Source, "dingtalk:") {
			byID[c.ID] = c
			bySource[c.Source]++
		}
	}
	rows := map[string]dingtalk.ConversationHistory{}
	routes := map[string]route{}
	add := func(row dingtalk.ConversationHistory, t dingtalk.Target, canContinue bool) {
		c, exists := byID[row.ID]
		if !exists || row.AccountID != source.ID || row.Bot != m.Source.Bot || row.Chat == "" || row.Kind != "direct" && row.Kind != "group" {
			return
		}
		rows[row.ID] = row
		if !canContinue || bySource[c.Source] != 1 ||
			source.Workspace != "" && c.Workdir != source.Workspace || c.Source != "dingtalk:"+source.ConversationKey(m.Source.Bot, t) {
			return
		}
		// The next message still needs to satisfy the live wake policy.
		t.Mention = true
		if source.Match(t, func(bot string) bool { return bot == m.Source.Bot }).Bot != m.Source.Bot ||
			target.Match(t, func(bot string) bool { return bot == m.Target.Bot }).Bot != m.Target.Bot {
			return
		}
		if t.Kind == "group" {
			oldGroup, newGroup := source.Group(t.Conversation), target.Group(t.Conversation)
			if oldGroup.Epoch != newGroup.Epoch || oldGroup.Shared != newGroup.Shared {
				return
			}
		}
		routes[row.ID] = route{source: "dingtalk:" + target.ConversationKey(m.Target.Bot, t), row: row}
	}
	for _, row := range st.DingTalkHistory {
		add(row, DingTalkTarget(row, source.Org), true)
	}
	for _, p := range st.DingTalkReceipts {
		if p.Robot == source.ClientID {
			add(p.ConversationHistory(), p.Target, !p.Revoked)
		}
	}
	var conversations []chat.Conversation
	var history []dingtalk.ConversationHistory
	ids := make(map[string]string, len(rows))
	for _, c := range st.Conversations {
		row, exists := rows[c.ID]
		if !exists || ids[c.ID] != "" {
			continue
		}
		id := MappedID(m.ID, "conversation", c.ID)
		ids[c.ID] = id
		if current, found := routes[c.ID]; found {
			c.Source, row = current.source, current.row
		} else {
			c.Source = DetachedDingTalkSource(id)
			row.SenderID = ""
		}
		c.ID, c.BotID, c.Workdir, c.NeedsWorkdir = id, m.Target.Bot, "", false
		row.ID, row.Bot, row.AccountID = id, m.Target.Bot, target.ID
		conversations = append(conversations, c)
		history = append(history, row)
	}
	return conversations, history, ids
}

func DingTalkTarget(row dingtalk.ConversationHistory, org string) dingtalk.Target {
	return dingtalk.Target{Kind: row.Kind, Conversation: row.Chat, Staff: row.Sender, Sender: row.SenderID, Org: org, Mention: true}
}

func DetachedDingTalkSource(id string) string {
	// Live keys hash a JSON array. Keep historical conversation keys outside that input space.
	return fmt.Sprintf("dingtalk:%x", sha256.Sum256([]byte("history\x00"+id)))
}

func ValidDingTalkSource(account dingtalk.Account, c chat.Conversation, row dingtalk.ConversationHistory) bool {
	if row.SenderID == "" {
		return c.Source == DetachedDingTalkSource(c.ID)
	}
	t := DingTalkTarget(row, account.Org)
	return c.Source == "dingtalk:"+account.ConversationKey(c.BotID, t) && account.Match(t, func(bot string) bool { return bot == c.BotID }).Bot == c.BotID
}
