package dingtalkchannel_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"yobo/server/internal/app/dingtalkchannel"
	"yobo/server/internal/app/dingtalkchannel/channeltest"
	"yobo/server/internal/chat"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/httpapi"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
)

func TestDingTalkNotificationReportsProactiveDirectSendRejection(t *testing.T) {
	a, s := newDingTalkTest(t)
	account, _, _ := s.Pair(t, "robot-a")
	m := channeltest.Message(account, "notify", false, "owner", "org", "hello")
	if err := s.Accept(s.Context, account, m); err != nil {
		t.Fatal(err)
	}
	receipt := hash(account.ID + "\x00" + m.ID)
	blocked := true
	s.Client.HTTP.Transport = channeltest.Transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/v1.0/oauth2/accessToken":
			return channeltest.Response(200, `{"accessToken":"fixture"}`), nil
		case "/v1.0/robot/oToMessages/batchSend":
			if blocked {
				return channeltest.Response(400, `{"code":"chatbotId.notAllow.sendOTO","message":"internal details"}`), nil
			}
			return channeltest.Response(200, `{"processQueryKey":"sent"}`), nil
		default:
			t.Fatalf("notification used an unexpected endpoint: %s", r.URL.Path)
			return nil, nil
		}
	})
	mux := http.NewServeMux()
	httpapi.RegisterDingTalk(mux, a.dingtalk)
	request := func(method, path, payload string) *httptest.ResponseRecorder {
		t.Helper()
		out := httptest.NewRecorder()
		mux.ServeHTTP(out, httptest.NewRequest(method, "/v1/channels/dingtalk"+path, strings.NewReader(payload)))
		return out
	}
	path := "/" + account.ID + "/notifications"
	sendTest := func() {
		t.Helper()
		s.Deliver()
		if out := request(http.MethodPost, path, marshal(object{"target": receipt, "test": true})); out.Code != http.StatusOK {
			t.Fatalf("could not queue test notification: %d %s", out.Code, out.Body)
		}
		s.Deliver()
	}
	check := func(state, reason string, verified bool) {
		t.Helper()
		var rows []struct {
			Targets    []dingtalk.NotificationTarget
			Deliveries []struct{ ID, State, FailureReason string }
		}
		out := request(http.MethodGet, "", "")
		if err := json.Unmarshal(out.Body.Bytes(), &rows); err != nil || len(rows) != 1 ||
			len(rows[0].Targets) != 1 || rows[0].Targets[0].Verified != verified || len(rows[0].Deliveries) != 1 {
			t.Fatalf("unexpected notification status: %d %s (%v)", out.Code, out.Body, err)
		}
		d := rows[0].Deliveries[0]
		if d.ID != receipt+":notification_test" || d.State != state || d.FailureReason != reason {
			t.Fatalf("unexpected test delivery: %+v, want state %q and reason %q", d, state, reason)
		}
	}
	sendTest()
	check("failed", "direct_send_blocked", false)
	if out := request(http.MethodPost, path, marshal(object{"target": receipt})); out.Code == http.StatusOK {
		t.Fatal("saved a destination that cannot receive notifications")
	}
	blocked = false
	sendTest()
	check("sent", "", true)
}

func TestDingTalkDeliveriesPointToTheirLocalMessages(t *testing.T) {
	a, _ := newDingTalkTest(t)
	if err := a.Store.Update("test", "", "", func(st *state.State) error {
		st.DingTalkAccounts = []dingtalk.Account{{ID: "robot"}}
		st.DingTalkReceipts = []dingtalk.Receipt{{ID: "receipt", Account: "robot", Conversation: "chat"}}
		st.Runs = []state.Run{{ID: "router", Role: "router", Status: "completed", Result: "reply", DingTalkReceipt: "receipt"}}
		st.Messages = []chat.Message{
			{ID: "reply", Role: "assistant", RunID: "router", ConversationID: "chat", Text: "reply"},
			{ID: "question", Role: "assistant", RunID: "router", ConversationID: "chat", Question: &chat.Question{}},
			{ID: "result", Role: "assistant", RunID: "worker", ConversationID: "chat", Files: []string{"zip"}},
			{ID: "other", Role: "assistant", ConversationID: "other-chat", Question: &chat.Question{}},
		}
		st.Deliveries = []work.Delivery{{ID: "delivery", MessageID: "result"}}
		for _, key := range []string{"router:end", "question:question", "delivery:result", "other:question", "tool:progress"} {
			dingtalk.QueueDelivery(&st.DingTalkOutbox, "receipt", key, "payload", dingtalk.Delivery{})
		}
		dingtalk.QueueDelivery(&st.DingTalkOutbox, "receipt", "delivery:file:zip", "file", dingtalk.Delivery{FileID: "zip"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	httpapi.RegisterDingTalk(mux, a.dingtalk)
	out := httptest.NewRecorder()
	mux.ServeHTTP(out, httptest.NewRequest(http.MethodGet, "/v1/channels/dingtalk", nil))
	var channels []dingtalkchannel.DingTalkChannel
	if err := json.Unmarshal(out.Body.Bytes(), &channels); err != nil || out.Code != http.StatusOK || len(channels) != 1 {
		t.Fatalf("unexpected response: %d %s (%v)", out.Code, out.Body, err)
	}
	want := map[string]string{
		"receipt:router:end": "reply", "receipt:question:question": "question", "receipt:delivery:result": "result",
		"receipt:delivery:file:zip": "result", "receipt:other:question": "", "receipt:tool:progress": "",
	}
	if len(channels[0].Deliveries) != len(want) {
		t.Fatalf("unexpected deliveries: %+v", channels[0].Deliveries)
	}
	for _, d := range channels[0].Deliveries {
		if messageID, ok := want[d.ID]; !ok || d.MessageID != messageID || (d.ID == "receipt:delivery:file:zip" && d.FileID != "zip") {
			t.Errorf("unexpected delivery link: %+v", d)
		}
	}
}
