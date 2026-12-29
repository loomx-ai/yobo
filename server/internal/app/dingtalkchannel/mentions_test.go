package dingtalkchannel_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"yobo/server/internal/app/dingtalkchannel/channeltest"
	"yobo/server/internal/dingtalk"
)

func TestDingTalkMentionDeliveryFallback(t *testing.T) {
	for _, tc := range []struct {
		name          string
		webhookStatus int
		want          string
	}{
		{"rejected", http.StatusBadRequest, "sent"},
		{"unknown", http.StatusGatewayTimeout, "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, s := newDingTalkTest(t)
			account, _, _ := s.Pair(t, "robot")
			m := channeltest.Message(account, "request", true, "owner", "org", "Create a work item")
			if err := s.Accept(s.Context, account, m); err != nil {
				t.Fatal(err)
			}
			st, _ := a.Store.Snapshot()
			p := st.DingTalkReceipts[len(st.DingTalkReceipts)-1]
			groupSends := 0
			s.Client.HTTP.Transport = channeltest.Transport(func(req *http.Request) (*http.Response, error) {
				switch req.URL.Path {
				case "/v1.0/oauth2/accessToken":
					return channeltest.Response(200, `{"accessToken":"fixture"}`), nil
				case "/robot/sendBySession":
					var body object
					_ = json.NewDecoder(req.Body).Decode(&body)
					if ids := array(obj(body, "at"), "atDingtalkIds"); len(ids) != 1 || ids[0] != "verified-open-id" {
						t.Fatalf("webhook lost the recipient: %v", ids)
					}
					return channeltest.Response(tc.webhookStatus, `{}`), nil
				case "/v1.0/robot/groupMessages/send":
					groupSends++
					var body object
					_ = json.NewDecoder(req.Body).Decode(&body)
					if str(body, "openConversationId") != m.Chat || strings.Contains(str(body, "msgParam"), "verified-open-id") {
						t.Fatalf("fallback changed the destination or exposed the raw mention ID: %v", body)
					}
					return channeltest.Response(200, `{"processQueryKey":"fixture"}`), nil
				default:
					t.Fatalf("unexpected request: %s", req.URL.Path)
					return nil, context.Canceled
				}
			})
			state := deliverPart(t, s, p, "[Work item](https://example.com/1)", dingtalk.Delivery{Kind: "notice", At: &dingtalk.Mention{OpenID: "verified-open-id"}})
			if state != tc.want || groupSends > 1 || (groupSends == 1) != (tc.want == "sent") {
				t.Fatalf("got status %q and %d fallback sends, want %q", state, groupSends, tc.want)
			}
		})
	}
}
