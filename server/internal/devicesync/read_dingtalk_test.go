package devicesync

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"

	"yobo/server/internal/chat"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/state"
)

func TestRemoteDingTalkConversationsAreScopedToTheBot(t *testing.T) {
	f, reader, denied := newFixture(t), newTestDevice(), newTestDevice()
	f.addDevice(t, reader, []string{state.SyncView})
	f.addDevice(t, denied, nil)
	// A shared Bot grant allows channel history, but personal listener content
	// is only available to the owner's paired desktop group.
	st := f.store.BusinessView()
	device, _ := st.Sync.Device(reader.id)
	path := "/sync/v1/conversations/talk/monitored-messages?dataEpoch=" + st.Sync.DataEpoch +
		"&authorizationVersion=" + strconv.FormatUint(device.AuthorizationVersion, 10)
	wantStatus(t, call(f.remote, reader.request("GET", path, f.environment, nil)), 403)
	const earlier, later = "2026-12-02T01:00:00Z", "2026-12-02T02:00:00Z"
	err := f.store.Update("test.dingtalk.history", "", "", func(st *state.State) error {
		st.Conversations = append(st.Conversations,
			chat.Conversation{ID: "imported", BotID: "bot", Source: "dingtalk:old", Created: earlier},
			chat.Conversation{ID: "new", BotID: "bot", Source: "dingtalk:new", Created: later},
			chat.Conversation{ID: "unshared-channel", BotID: "private", Source: "dingtalk:private", Created: later},
		)
		st.DingTalkHistory = []dingtalk.ConversationHistory{{Conversation: dingtalk.Conversation{
			ID: "imported", Bot: "bot", Kind: "direct", Sender: "member", Chat: "external-chat-id",
		}, AccountID: "internal-account-id", SenderID: "internal-sender-id"}}
		st.DingTalkReceipts = []dingtalk.Receipt{{Conversation: "new", Bot: "bot", Webhook: "old-webhook",
			Target: dingtalk.Target{Kind: "group", Conversation: "external-group-id"}, GroupName: "Project group"}}
		st.Messages = append(st.Messages,
			chat.Message{ID: "old-message", ConversationID: "imported", Role: "user", Text: "Imported DingTalk history", Created: earlier, Historical: true})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, scope := range []string{"talk", "imported", "new"} {
		res := call(f.remote, reader.request("GET", "/sync/v1/conversations/"+scope, f.environment, nil))
		wantStatus(t, res, 200)
		detail := parseResponse[struct {
			BotID                 string
			Channel               bool
			DingTalkConversations []dingTalkConversationSummary
			Messages              []state.SyncObject
		}](t, res)
		want := []dingTalkConversationSummary{
			{ID: "new", Created: later, Kind: "group", Name: "Project group"},
			{ID: "imported", Created: earlier, Kind: "direct", Sender: "member"},
		}
		if detail.BotID != "bot" || detail.Channel != (scope != "talk") || !slices.Equal(detail.DingTalkConversations, want) {
			t.Fatalf("unexpected DingTalk projection in %s: %+v", scope, detail)
		}
		if scope == "imported" && (len(detail.Messages) != 1 || !strings.Contains(string(detail.Messages[0].Value), "Imported DingTalk history")) {
			t.Fatalf("imported transcript unavailable: %+v", detail.Messages)
		}
		for _, private := range []string{"unshared-channel", "external-chat-id", "external-group-id", "internal-account-id", "internal-sender-id", "old-webhook"} {
			if strings.Contains(res.Body.String(), private) {
				t.Fatalf("private data %q in %s", private, scope)
			}
		}
		wantStatus(t, call(f.remote, denied.request("GET", "/sync/v1/conversations/"+scope, f.environment, nil)), 403)
	}
	wantStatus(t, call(f.remote, reader.request("GET", "/sync/v1/conversations/unshared-channel", f.environment, nil)), 403)
	if err := f.store.ReadSync(func(r state.SyncReader) error {
		for _, scope := range []string{"talk", "imported", "new"} {
			rows, err := r.Objects(scope, "conversation", "", 1)
			if err != nil || len(rows) != 1 {
				t.Fatalf("missing conversation projection for %s: %v", scope, err)
			}
			var value struct{ DingTalkConversationCount int }
			if err := json.Unmarshal(rows[0].Value, &value); err != nil || value.DingTalkConversationCount != 2 {
				t.Fatalf("missing channel count for %s: %s", scope, rows[0].Value)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
