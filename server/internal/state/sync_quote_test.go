package state

import (
	"encoding/json"
	"testing"
	"yobo/server/internal/chat"
)

func TestSyncQuoteAuthorTracksSourceVisibility(t *testing.T) {
	st := State{Sync: SyncState{Enabled: true}, Conversations: []chat.Conversation{{ID: "c", BotID: "b"}, {ID: "other", BotID: "b"}}, Messages: []chat.Message{
		{ID: "source", Role: "user", ConversationID: "c"},
		{ID: "quote", Role: "assistant", ConversationID: "c", Quote: &chat.MessageQuote{MessageID: "source"}},
		{ID: "other", Role: "assistant", ConversationID: "other", Quote: &chat.MessageQuote{MessageID: "source"}},
	}}
	role := func(o SyncObject) string {
		var m chat.Message
		if err := json.Unmarshal(o.Value, &m); err != nil {
			t.Fatal(err)
		}
		return m.QuoteSourceRole
	}
	full := syncObjects(&st, nil)
	if role(full["message/quote"]) != "user" || role(full["message/other"]) != "" {
		t.Fatal("quote author not scoped to conversation")
	}
	next := st
	next.Messages = append([]chat.Message(nil), st.Messages...)
	next.Messages[0].Role = "assistant"
	keys := projectionKeys(&st, &next, []historyChange{{kind: "message", id: "source", ordinal: 0}})
	if role(syncObjects(&next, keys)["message/quote"]) != "assistant" {
		t.Fatal("stale author after source update")
	}
}
