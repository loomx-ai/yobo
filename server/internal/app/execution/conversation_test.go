package execution

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestBotKeepsOneConversation(t *testing.T) {
	a := onboardingApp(t)
	st, _ := a.store.Snapshot()
	if len(st.Conversations) != 1 || st.Conversations[0].BotID != st.Bots[0].ID {
		t.Fatal("default Bot must already have a persistent conversation")
	}
	c := st.Conversations[0]
	for i := 0; i < 2; i++ {
		w := onboardingPost(a, "/v1/bots/"+c.BotID+"/introduction", "{}")
		var got Conversation
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.ID != c.ID {
			t.Fatal("introduction must reuse the persistent conversation", w.Body)
		}
	}
	w := onboardingPost(a, "/v1/conversations", `{"botId":"`+c.BotID+`"}`)
	if w.Code != http.StatusNotFound {
		t.Fatal("removed conversation creation API is still available", w.Code)
	}
	st, _ = a.store.Snapshot()
	if len(st.Conversations) != 1 || len(st.Runs) != 1 {
		t.Fatal("reopening a Bot created another conversation or introduction")
	}
}
