package connectors

import (
	"encoding/json"
	"testing"
)

func TestSaveBotGrantWithStaleRevisionLeavesPermissionsIntact(t *testing.T) {
	st := LocalState{
		Connections: []Connection{{ID: "account", Status: "active", Revision: 4}},
		ConnectionGrants: []ConnectionGrant{
			{ID: "one-work", BotID: "bot", ConnectionID: "account", WorkItemID: "work", Revision: 1, Actions: []string{"mail_read_message"}},
			{ID: "persistent", BotID: "bot", ConnectionID: "account", Revision: 2, Actions: []string{"mail_read_message"}},
		},
		ConnectorIntents: []ConnectorIntent{{ID: "intent", BotID: "bot", ConnectionID: "account", Status: "approved", SealedPayload: "sealed"}},
	}
	before, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	expired, err := st.SaveBotGrant("bot", "account", 4, ConnectionGrantInput{ExpectedRevision: 1}, func() string {
		t.Fatal("a stale edit must not create a grant")
		return ""
	})
	if err == nil || len(expired) != 0 {
		t.Fatalf("stale edit returned approvals %v and error %v", expired, err)
	}
	after, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatal("stale edit modified existing grants or intents")
	}
}
