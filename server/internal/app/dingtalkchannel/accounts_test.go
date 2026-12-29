package dingtalkchannel

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/state"
)

type testTransport func(*http.Request) (*http.Response, error)

func (f testTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func response(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func TestDingTalkLooksUpOnlyItsOwnRobotName(t *testing.T) {
	account := dingtalk.Account{ID: "account", ClientID: "robot-a", Name: "robot-a", Groups: []dingtalk.Group{{ID: "enabled-chat", Enabled: true}}}
	store, err := state.Open(t.TempDir(), func() state.State { return state.State{DingTalkAccounts: []dingtalk.Account{account}} }, func(*state.State) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	client := dingtalk.NewClient()
	channel := Service{store: store}
	listeners := dingtalk.NewListeners(client, func(dingtalk.Account) (string, error) { return "secret", nil }, nil, channel.saveRobotName)
	client.HTTP.Transport = testTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/v1.0/oauth2/accessToken":
			return response(200, `{"accessToken":"fixture"}`), nil
		case "/v1.0/robot/getBotListInGroup":
			var p struct {
				Chat string `json:"openConversationId"`
			}
			if err := json.NewDecoder(r.Body).Decode(&p); err != nil || p.Chat != "enabled-chat" || r.Header.Get("x-acs-dingtalk-access-token") != "fixture" {
				t.Fatalf("wrong group lookup: %+v, %v", p, err)
			}
			return response(200, `{"chatbotInstanceVOList":[{"robotCode":"other","name":"Other robot"},{"robotCode":"robot-a","name":"Release robot"}]}`), nil
		default:
			t.Fatalf("unexpected request: %s", r.URL.Path)
			return nil, context.Canceled
		}
	})
	listeners.LookupRobotName(context.Background(), account, "enabled-chat")
	st, _ := store.Snapshot()
	if got := Account(&st, account.ID).Name; got != "Release robot" {
		t.Fatalf("unexpected robot name %q", got)
	}
	if err := store.Update("test.rename", "", "", func(st *state.State) error {
		Account(st, account.ID).Name = "Local alias"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	listeners.LookupRobotName(context.Background(), account, "enabled-chat")
	st, _ = store.Snapshot()
	if got := Account(&st, account.ID).Name; got != "Local alias" {
		t.Fatalf("lookup replaced the local alias: %q", got)
	}
}
