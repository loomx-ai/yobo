package devicesync

import (
	"slices"
	"strings"
	"testing"

	"yobo/server/internal/app/migration"
	"yobo/server/internal/chat"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/state"
)

func TestMigrationDingTalkHistoryRoutesOnlyCurrentScopes(t *testing.T) {
	m := state.Migration{ID: "migration", Source: state.MigrationAddress{Bot: "old-bot"}, Target: state.MigrationAddress{Bot: "new-bot"}}
	source := dingtalk.Account{ID: "account", ClientID: "robot", Owner: "owner", Org: "org", DefaultBot: m.Source.Bot, Workspace: "/current", Groups: []dingtalk.Group{
		{ID: "group", Access: "organization", Epoch: "current", Enabled: true, Shared: true},
		{ID: "revoked", Access: "owner", Epoch: "current", Enabled: true},
	}}
	target := source
	target.ID, target.DefaultBot, target.Workspace = "new-account", m.Target.Bot, ""
	private := dingtalk.Target{Kind: "direct", Conversation: "private", Staff: "owner-staff", Sender: "owner", Org: source.Org}
	group := dingtalk.Target{Kind: "group", Conversation: "group", Staff: "other-staff", Sender: "other", Org: source.Org}
	revoked := private
	revoked.Kind, revoked.Conversation = "group", "revoked"
	oldGroup := source
	oldGroup.Groups = slices.Clone(source.Groups)
	oldGroup.Groups[0].Epoch = "old"
	oldWorkspace := source
	oldWorkspace.Workspace = "/past"
	duplicate := private
	duplicate.Conversation = "duplicate"
	orphan := private
	orphan.Conversation = "orphan"
	foreign := private
	foreign.Conversation = "foreign"
	st := state.State{}
	add := func(id string, account dingtalk.Account, t dingtalk.Target) dingtalk.Receipt {
		st.Conversations = append(st.Conversations, chat.Conversation{
			ID: id, BotID: m.Source.Bot, Source: "dingtalk:" + account.ConversationKey(m.Source.Bot, t), Workdir: account.Workspace,
		})
		return dingtalk.Receipt{Account: source.ID, Bot: m.Source.Bot, Conversation: id, Robot: source.ClientID, Target: t}
	}
	directReceipt := add("current-direct", source, private)
	groupHistory := add("current-group-import", source, group).ConversationHistory()
	st.DingTalkHistory = []dingtalk.ConversationHistory{groupHistory}
	staleGroupReceipt := add("stale-group", oldGroup, group)
	staleWorkspaceReceipt := add("stale-workspace", oldWorkspace, private)
	revokedReceipt := add("revoked-receipt", source, revoked)
	revokedReceipt.Revoked = true
	firstDuplicate := add("duplicate-1", source, duplicate)
	secondDuplicate := add("duplicate-2", source, duplicate)
	foreignReceipt := add("other-account", source, foreign)
	foreignReceipt.Account = "other"
	add("orphan", source, orphan)
	st.DingTalkReceipts = []dingtalk.Receipt{directReceipt, directReceipt, staleGroupReceipt, staleWorkspaceReceipt, revokedReceipt,
		firstDuplicate, secondDuplicate, foreignReceipt}

	conversations, history, ids := migration.DingTalkHistory(&st, m, source, target)
	expected := map[string]dingtalk.Target{
		"current-direct": private, "current-group-import": group,
		"stale-group": {}, "stale-workspace": {}, "revoked-receipt": {}, "duplicate-1": {}, "duplicate-2": {},
	}
	if len(conversations) != len(expected) || len(history) != len(expected) || len(ids) != len(expected) {
		t.Fatalf("expected one transcript per scoped source conversation, got %v and %v", conversations, history)
	}
	for oldID, route := range expected {
		id := migration.MappedID(m.ID, "conversation", oldID)
		i := slices.IndexFunc(conversations, func(c chat.Conversation) bool { return c.ID == id })
		if ids[oldID] != id || i < 0 {
			t.Fatalf("missing migrated transcript for %q", oldID)
		}
		c := conversations[i]
		row := history[i]
		if c.Workdir != "" || c.BotID != m.Target.Bot || row.ID != c.ID || row.AccountID != target.ID || row.Bot != c.BotID || row.Chat == "" {
			t.Fatalf("wrong migrated conversation or display scope for %q: %+v, %+v", oldID, c, row)
		}
		if !migration.ValidDingTalkSource(target, c, row) {
			t.Fatalf("the destination rejected its migrated conversation %q", oldID)
		}
		wrongSource := c
		wrongSource.Source = "dingtalk:" + target.ConversationKey(m.Target.Bot, foreign)
		if migration.ValidDingTalkSource(target, wrongSource, row) {
			t.Fatalf("the destination allowed %q to take another conversation's route", oldID)
		}
		if route.Conversation != "" {
			if c.Source != "dingtalk:"+target.ConversationKey(m.Target.Bot, route) || row.SenderID != route.Sender {
				t.Fatalf("current route for %q cannot continue: %+v, %+v", oldID, c, row)
			}
			continue
		}
		originalRoute := dingtalk.Target{Kind: row.Kind, Conversation: row.Chat, Sender: source.Owner, Org: source.Org}
		if !strings.HasPrefix(c.Source, "dingtalk:") || c.Source == "dingtalk:"+target.ConversationKey(m.Target.Bot, originalRoute) || row.SenderID != "" {
			t.Fatalf("stale or ambiguous scope %q can be continued: %+v, %+v", oldID, c, row)
		}
	}
	if st.Conversations[0].ID != "current-direct" || st.Conversations[0].Workdir != source.Workspace || st.DingTalkHistory[0] != groupHistory {
		t.Fatal("migration changed source history")
	}
}
