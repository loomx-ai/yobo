package execution

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"yobo/server/internal/app/dingtalkchannel"
	"yobo/server/internal/app/dingtalkchannel/channeltest"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/httpapi"
)

func TestDingTalkDeliveryStreamsCardWithoutAStoreEvent(t *testing.T) {
	a, s := newDingTalkTest(t)
	account, primary, _ := s.Pair(t, "robot")
	if err := s.Save(account.ID, dingtalk.Settings{Access: "owner", DefaultBot: primary, Reply: dingtalk.ReplySettings{
		Mode: "card", Template: "fixture.schema", NoReaction: true,
	}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Accept(s.Context, account, channeltest.Message(account, "stream", false, "owner", "org", "hello")); err != nil {
		t.Fatal(err)
	}
	st, _ := a.store.Snapshot()
	r := st.Runs[0]
	if err := a.status(r.ID, "running", r.Phase, "", nil); err != nil {
		t.Fatal(err)
	}
	s.Deliver()
	_, before := a.store.Snapshot()

	cardUpdates := 0
	s.Client.HTTP.Transport = channeltest.Transport(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/v1.0/oauth2/accessToken":
			return channeltest.Response(200, `{"accessToken":"fixture"}`), nil
		case "/v1.0/card/instances", "/v1.0/card/instances/deliver":
			return channeltest.Response(200, `{"success":true}`), nil
		case "/v1.0/card/streaming":
			cardUpdates++
			return channeltest.Response(200, `{"success":true}`), nil
		default:
			t.Fatalf("unexpected card request: %s", req.URL.Path)
			return nil, nil
		}
	})
	a.progress(r.ID, "First streamed reply")
	_, after := a.store.Snapshot()
	if before != after {
		t.Fatal("streamed text unexpectedly advanced the persistent event sequence")
	}
	s.Deliver()
	st, _ = a.store.Snapshot()
	receipt := dingtalkchannel.Receipt(&st, r.DingTalkReceipt)
	if cardUpdates != 1 || receipt.CardState != "visible" || receipt.CardLast != "First streamed reply" {
		t.Fatalf("card did not receive in-memory reply: updates=%d, state=%s, text=%q", cardUpdates, receipt.CardState, receipt.CardLast)
	}
}

func TestDingTalkRetryKeepsMessageAndOnlyResendsFailedSegment(t *testing.T) {
	a, s := newDingTalkTest(t)
	account, _, _ := s.Pair(t, "robot")
	incoming := channeltest.Message(account, "original", false, "owner", "org", "hello")
	incoming.Staff = ""
	if err := s.Accept(s.Context, account, incoming); err != nil {
		t.Fatal(err)
	}
	st, _ := a.store.Snapshot()
	r := st.Runs[0]
	first, second := strings.Repeat("a", 1800), "second segment"
	answer := first + second
	if err := a.message(r.ConversationID, r.ID, "assistant", answer); err != nil {
		t.Fatal(err)
	}
	st, _ = a.store.Snapshot()
	reply := st.Runs[0].DingTalkReplyMessage
	if err := a.store.Update("test", "", "", func(st *State) error {
		st.Messages = append(st.Messages, Message{ID: "same-text", RunID: r.ID, Role: "assistant", ConversationID: r.ConversationID, Text: answer})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.status(r.ID, "completed", "done", answer, nil); err != nil {
		t.Fatal(err)
	}
	var sends []string
	s.Client.HTTP.Transport = channeltest.Transport(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/v1.0/oauth2/accessToken":
			return channeltest.Response(200, `{"accessToken":"fixture"}`), nil
		case "/robot/sendBySession":
			var body struct{ Markdown struct{ Text string } }
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			sends = append(sends, body.Markdown.Text)
			switch len(sends) {
			case 2:
				return channeltest.Response(400, "{}"), nil
			case 3:
				return channeltest.Response(503, "{}"), nil
			default:
				return channeltest.Response(200, `{"errcode":0}`), nil
			}
		default:
			t.Fatalf("unexpected network call: %s", req.URL.Path)
			return nil, nil
		}
	})
	s.Deliver()
	s.Deliver()
	mux := http.NewServeMux()
	httpapi.RegisterDingTalk(mux, a.dingtalk)
	read := func() dingtalkchannel.DingTalkDeliveryStatus {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/channels/dingtalk", nil))
		var channels []dingtalkchannel.DingTalkChannel
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &channels) != nil || len(channels[0].Deliveries) != 1 {
			t.Fatalf("unexpected status: %d %s", w.Code, w.Body)
		}
		return channels[0].Deliveries[0]
	}
	d := read()
	if reply == "" || d.MessageID != reply || d.State != "failed" || !d.CanRetry {
		t.Fatalf("failed delivery was not attached to the original message: %+v", d)
	}
	retry := func() int {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/channels/dingtalk/deliveries/"+d.ID+"/retry", nil))
		return w.Code
	}
	if code := retry(); code != 200 {
		t.Fatal("could not retry failed segment", code)
	}
	s.Deliver()
	s.Deliver()
	if len(sends) != 3 || sends[0] != first || sends[1] != second || sends[2] != second {
		t.Fatal("delivery resent a segment that was already sent")
	}
	if got := read(); got.MessageID != reply || got.State != "unknown" || got.CanRetry || retry() != 400 {
		t.Fatalf("uncertain delivery should not be resent: %+v", got)
	}
}
