package dingtalk

import "testing"

func TestConversationKeyPreservesDingTalkRoutes(t *testing.T) {
	for _, tt := range []struct {
		name   string
		kind   string
		chat   string
		shared bool
		key    string
	}{
		{name: "direct", kind: "direct", chat: "private", key: "059edd1e3f0b4f94f768380c85320d27e9ae775e9a818f18732f4891b3b2cc0f"},
		{name: "separate group", kind: "group", chat: "group", key: "e718dd76b3088a8adb89f3cca42cde8e2da07eeafe3c82c3648a6b3d859933bb"},
		{name: "shared group", kind: "group", chat: "group", shared: true, key: "dda39371833519030e81d18a7414cd0389add299826e4ea4c39d2ea41aa3a306"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a := Account{ID: "account", Workspace: "/workspace", Groups: []Group{{ID: "group", Epoch: "first", Shared: tt.shared}}}
			if got := a.ConversationKey("bot", Target{Kind: tt.kind, Conversation: tt.chat, Sender: "sender"}); got != tt.key {
				t.Fatalf("existing conversation key changed: got %s, want %s", got, tt.key)
			}
		})
	}
}
