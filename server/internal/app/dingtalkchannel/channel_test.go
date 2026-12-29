package dingtalkchannel_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/websocket"

	"yobo/server/internal/app/dingtalkchannel"
	"yobo/server/internal/app/dingtalkchannel/channeltest"
	"yobo/server/internal/chat"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/httpapi"
	"yobo/server/internal/state"
	"yobo/server/internal/state/statetest"
	"yobo/server/internal/workspace"
)

func TestDingTalkDeleteDisconnectedAccountKeepsHistory(t *testing.T) {
	a, s := newDingTalkTest(t)
	account, _, _ := s.Pair(t, "robot-a")
	if err := s.Accept(s.Context, account, channeltest.Message(account, "first", false, "owner", "org", "keep this message")); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	httpapi.RegisterDingTalk(mux, a.dingtalk)
	path := "/v1/channels/dingtalk/" + account.ID
	call := func(method, path string) *httptest.ResponseRecorder {
		t.Helper()
		out := httptest.NewRecorder()
		mux.ServeHTTP(out, httptest.NewRequest(method, path, nil))
		return out
	}
	if res := call(http.MethodDelete, path); res.Code == http.StatusOK {
		t.Fatal("deleted a connected robot")
	}
	if res := call(http.MethodPost, path+"/disconnect"); res.Code != http.StatusOK {
		t.Fatalf("disconnect: %d %s", res.Code, res.Body)
	}
	if res := call(http.MethodDelete, path); res.Code != http.StatusOK {
		t.Fatalf("delete disconnected robot: %d %s", res.Code, res.Body)
	}
	if res := call(http.MethodGet, "/v1/channels/dingtalk"); res.Code != http.StatusOK || strings.TrimSpace(res.Body.String()) != "[]" {
		t.Fatalf("deleted robot still listed: %d %s", res.Code, res.Body)
	}
	st, _ := a.Store.Snapshot()
	if len(st.Runs) != 1 || st.Runs[0].Goal != "keep this message" || dingtalkchannel.RunAllowed(&st, st.Runs[0]) {
		t.Fatal("deletion lost history or left DingTalk access enabled")
	}
	if _, err := s.Connect(s.Context, dingtalk.Credentials{ClientID: account.ClientID, Secret: "new-test-secret"}); err != nil {
		t.Fatalf("deleted robot cannot be added again: %v", err)
	}
}

func TestDingTalkFirstAuthorizedMentionWorksInANewGroup(t *testing.T) {
	a, s := newDingTalkTest(t)
	account, primary, _ := s.Pair(t, "robot-a")
	accept := func(m dingtalk.Message) {
		t.Helper()
		if err := s.Accept(s.Context, account, m); err != nil {
			t.Fatal(err)
		}
	}
	accept(channeltest.Message(account, "untrusted", true, "other", "org", "hello"))
	ordinary := channeltest.Message(account, "plain", true, "owner", "org", "@robot hello")
	ordinary.Mention = false
	accept(ordinary)
	before, _ := a.Store.Snapshot()
	if len(before.Runs) != 0 || len(dingtalkchannel.Account(&before, account.ID).Groups) != 0 {
		t.Fatal("An unauthorized or unmentioned message opened the group")
	}
	accept(channeltest.Message(account, "first", true, "owner", "org", "first request"))
	after, _ := a.Store.Snapshot()
	group := dingtalkchannel.Account(&after, account.ID).Group("group")
	if group == nil || !group.Enabled || group.Shared || len(after.Runs) != 1 || after.Runs[0].Goal != "first request" || !dingtalkchannel.RunAllowed(&after, after.Runs[0]) {
		t.Fatalf("The first mention did not start work: group=%+v runs=%d", group, len(after.Runs))
	}
	disabled := *group
	disabled.Enabled = false
	if err := s.Save(account.ID, dingtalk.Settings{Access: "owner", DefaultBot: primary, Groups: []dingtalk.Group{disabled}}); err != nil {
		t.Fatal(err)
	}
	accept(channeltest.Message(account, "second", true, "owner", "org", "second request"))
	final, _ := a.Store.Snapshot()
	if len(final.Runs) != 1 || dingtalkchannel.Account(&final, account.ID).Group("group").Enabled {
		t.Fatal("A mention reopened a group disabled in settings")
	}
}

func TestDingTalkGroupPermissionsAreIndependent(t *testing.T) {
	a, s := newDingTalkTest(t)
	account, primary, _ := s.Pair(t, "robot-a")
	send := func(id, chat, sender, org string) {
		t.Helper()
		m := channeltest.Message(account, id, chat != "", sender, org, id)
		if chat != "" {
			m.Chat = chat
		}
		if err := s.Accept(s.Context, account, m); err != nil {
			t.Fatal(err)
		}
	}
	send("open-a", "group-a", "owner", "org")
	send("open-b", "group-b", "owner", "org")
	st, _ := a.Store.Snapshot()
	channel := dingtalkchannel.Account(&st, account.ID)
	groupA, groupB := *channel.Group("group-a"), *channel.Group("group-b")
	groupA.Access, groupA.Members = "members", []string{"staff-zhang"}
	groupB.Access, groupB.Members = "members", []string{"staff-li"}
	settings := dingtalk.Settings{Access: "owner", DefaultBot: primary, Groups: []dingtalk.Group{groupA, groupB}}
	if err := s.Save(account.ID, settings); err != nil {
		t.Fatal(err)
	}
	send("li-in-a", "group-a", "li", "org")
	send("zhang-in-b", "group-b", "zhang", "org")
	send("owner-not-listed", "group-a", "owner", "org")
	send("other-org", "group-a", "zhang", "other")
	send("li-in-dm", "", "li", "org")
	send("zhang-in-a", "group-a", "zhang", "org")
	send("li-in-b", "group-b", "li", "org")
	st, _ = a.Store.Snapshot()
	if len(st.Runs) != 4 || st.Runs[2].Goal != "zhang-in-a" || st.Runs[3].Goal != "li-in-b" {
		t.Fatalf("wrong senders reached the default Bot: %+v", st.Runs)
	}
	for _, id := range []string{"li-in-a", "zhang-in-b", "owner-not-listed", "other-org"} {
		p := dingtalkchannel.Receipt(&st, hash(account.ID+"\x00"+id))
		if p == nil || p.Webhook != "" || p.Run != "" {
			t.Fatalf("unauthorized group message gained reply access: %s", id)
		}
	}
	if len(st.DingTalkOutbox) != 0 {
		t.Fatal("rejected messages queued a reply")
	}
	settings.Access, settings.Groups = "organization", nil
	if err := s.Save(account.ID, settings); err != nil {
		t.Fatal(err)
	}
	send("li-in-a-again", "group-a", "li", "org")
	send("li-in-new", "new-group", "li", "org")
	send("li-in-dm-again", "", "li", "org")
	st, _ = a.Store.Snapshot()
	if len(st.Runs) != 5 || st.Runs[4].Goal != "li-in-dm-again" || dingtalkchannel.Account(&st, account.ID).Group("new-group") != nil {
		t.Fatal("private chat permissions affected group access")
	}
	groupA.Members = nil
	settings.Groups = []dingtalk.Group{groupA}
	if err := s.Save(account.ID, settings); err == nil {
		t.Fatal("accepted an empty group allowlist")
	}
	groupA.Members = []string{"staff-li"}
	settings.Groups = []dingtalk.Group{groupA}
	if err := s.Save(account.ID, settings); err != nil {
		t.Fatal(err)
	}
	st, _ = a.Store.Snapshot()
	if dingtalkchannel.RunAllowed(&st, st.Runs[2]) || !dingtalkchannel.RunAllowed(&st, st.Runs[3]) {
		t.Fatal("changing group A did not revoke only its removed sender")
	}
}

func TestDingTalkUpgradeKeepsExistingGroupAccess(t *testing.T) {
	a, s := newDingTalkTest(t)
	account, primary, _ := s.Pair(t, "robot-a")
	if err := a.Store.Update("test.legacy", "", "", func(st *state.State) error {
		channel := dingtalkchannel.Account(st, account.ID)
		channel.Access, channel.Members = "members", []string{"staff-member"}
		channel.Groups = []dingtalk.Group{{ID: "group", Enabled: true}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	reopen(t, a, s)
	if err := s.Save(account.ID, dingtalk.Settings{Access: "owner", DefaultBot: primary}); err != nil {
		t.Fatal(err)
	}
	for _, sender := range []string{"member", "owner", "other"} {
		if err := s.Accept(s.Context, account, channeltest.Message(account, sender, true, sender, "org", sender)); err != nil {
			t.Fatal(err)
		}
	}
	st, _ := a.Store.Snapshot()
	if len(st.Runs) != 2 || st.Runs[0].Goal != "member" || st.Runs[1].Goal != "owner" {
		t.Fatal("upgrade changed which senders can use the existing group")
	}
}

func TestDingTalkRoutingIsolationAndDurableAck(t *testing.T) {
	a, s := newDingTalkTest(t)
	account, primary, secondary := s.Pair(t, "robot-a")
	other, _, _ := s.Pair(t, "robot-b")
	accept := func(ac dingtalk.Account, m dingtalk.Message) {
		t.Helper()
		data, _ := json.Marshal(m)
		ack, _ := ackDingTalkTestFrame(s, ac, dingtalk.Frame{Type: "CALLBACK", Headers: map[string]string{"messageId": state.ID(), "topic": dingtalk.BotTopic}, Data: string(data)})
		if ack["code"] != 200 {
			t.Fatalf("bad ack: %v", ack)
		}
	}
	accept(account, channeltest.Message(account, "before-enable", true, "untrusted", "org", "hi"))
	accept(account, channeltest.Message(account, "enable", true, "owner", "org", "enable group"))
	rules := []dingtalk.Rule{{Kind: "group", Sender: "staff-member", Bot: secondary}, {Kind: "group", Bot: primary}, {Kind: "group", Conversation: "group", Bot: secondary}}
	group := dingtalk.Group{ID: "group", Enabled: true, Access: "members", Members: []string{"staff-member"}, IncludeOwner: true}
	settings := dingtalk.Settings{Access: "owner", DefaultBot: primary, Rules: rules, Groups: []dingtalk.Group{group}}
	if err := s.Save(account.ID, settings); err != nil {
		t.Fatal(err)
	}
	if got := dingtalk.RuleWarnings(rules); len(got) != 1 || got[0] != "3:2:shadowed" {
		t.Fatalf("warnings: %v", got)
	}
	accept(account, channeltest.Message(account, "cross-org", true, "member", "other-org", "hi"))
	plain := channeltest.Message(account, "plain", true, "member", "org", "@robot hi")
	plain.Mention = false
	accept(account, plain)
	first := channeltest.Message(account, "same-business-id", true, "member", "org", "first")
	first.SenderNick = "  Group member  "
	accept(account, first)
	accept(account, first)
	accept(account, channeltest.Message(account, "owner", true, "owner", "org", "second"))
	accept(other, channeltest.Message(other, "same-business-id", false, "owner", "org", "third"))
	before, _ := a.Store.Snapshot()
	if len(before.Runs) != 3 {
		t.Fatalf("expected three runs, got %d", len(before.Runs))
	}
	for i, r := range before.Runs {
		want := primary
		if i == 0 {
			want = secondary
		}
		if r.BotID != want || r.ApprovalMode != "full" || !dingtalkchannel.RunAllowed(&before, r) {
			t.Fatalf("run scope: %+v", r)
		}
		if strings.Contains(r.Goal, "@robot") {
			t.Fatal("accepted a false mention")
		}
	}
	reopen(t, a, s)
	settings.Rules = nil
	if err := s.Save(account.ID, settings); err != nil {
		t.Fatal(err)
	}
	accept(account, first)
	accept(account, channeltest.Message(account, "after-route-change", true, "member", "org", "fourth"))
	after, _ := a.Store.Snapshot()
	if len(after.Runs) != 4 || after.Runs[0].BotID != secondary || after.Runs[3].BotID != primary || after.Runs[0].ConversationID == after.Runs[3].ConversationID {
		t.Fatal("a changed route rewrote an accepted run or joined its history")
	}
	if after.Runs[1].ConversationID == after.Runs[3].ConversationID {
		t.Fatal("group members shared history by default")
	}
	if messages := httpapi.ProjectState(after).Messages; len(messages) != 4 || messages[0].SenderName != "Group member" || messages[1].SenderName != "" {
		t.Fatalf("sender names did not persist by message after reopening: %+v", messages)
	}
	for _, c := range after.Conversations {
		if strings.HasPrefix(c.Source, "dingtalk:") && c.Workdir == after.Settings.Workdir {
			t.Fatal("a channel reused the desktop directory")
		}
	}
	if p := dingtalkchannel.Receipt(&after, after.Runs[0].DingTalkReceipt); p.Target.Conversation != "group" || p.Webhook == "" || strings.Contains(p.Webhook, "private-token") {
		t.Fatalf("wrong reply destination or unprotected webhook: %+v", p)
	}
	settings.Groups[0].Access = "owner"
	if err := s.Save(account.ID, settings); err != nil {
		t.Fatal(err)
	}
	revoked, _ := a.Store.Snapshot()
	if dingtalkchannel.RunAllowed(&revoked, revoked.Runs[0]) || !dingtalkchannel.RunAllowed(&revoked, revoked.Runs[1]) {
		t.Fatal("member revocation affected the wrong run")
	}
}

func TestDingTalkWebhookExpiryAndAmbiguousDelivery(t *testing.T) {
	a, s := newDingTalkTest(t)
	account, _, _ := s.Pair(t, "robot-a")
	m := channeltest.Message(account, "reply", false, "owner", "org", "hello")
	m.Expires = time.Now().Add(-time.Minute).UnixMilli()
	if err := s.Accept(s.Context, account, m); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.Update("test.reply", "", "", func(st *state.State) error {
		st.DingTalkOutbox = nil
		st.Runs[0].Status, st.Runs[0].Result = "completed", "hello back"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sends := 0
	s.Client.HTTP.Transport = channeltest.Transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/v1.0/oauth2/accessToken" {
			return channeltest.Response(200, `{"accessToken":"fixture-token"}`), nil
		}
		if r.URL.Path != "/v1.0/robot/oToMessages/batchSend" {
			t.Fatalf("wrong send endpoint: %s", r.URL.Path)
		}
		var payload struct {
			UserIDs []string `json:"userIds"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		if len(payload.UserIDs) != 1 || payload.UserIDs[0] != "staff-owner" {
			t.Fatalf("wrong delivery target: %+v", payload)
		}
		sends++
		return nil, context.DeadlineExceeded
	})
	s.Deliver()
	s.Deliver()
	st, _ := a.Store.Snapshot()
	if sends != 1 || len(st.Runs) != 1 || st.Runs[0].Status != "completed" || len(st.DingTalkOutbox) != 1 || st.DingTalkOutbox[0].State != "unknown" {
		t.Fatalf("ambiguous send was not isolated: sends %d, deliveries %+v", sends, st.DingTalkOutbox)
	}
}

func TestDingTalkAckFollowsCommit(t *testing.T) {
	a, s := newDingTalkTest(t)
	account, _, _ := s.Pair(t, "robot-a")
	m := channeltest.Message(account, "after-storage-error", false, "owner", "org", "hello")
	data, _ := json.Marshal(m)
	frame := dingtalk.Frame{Type: "CALLBACK", Headers: map[string]string{"messageId": "callback-id", "topic": dingtalk.BotTopic}, Data: string(data)}
	db := testSQLite(t, a.dataDir)
	if _, err := db.Exec(`CREATE TRIGGER test_reject_receive BEFORE UPDATE ON state BEGIN SELECT RAISE(ABORT,'forced commit failure'); END`); err != nil {
		t.Fatal(err)
	}
	ack, _ := ackDingTalkTestFrame(s, account, frame)
	if ack["code"] != 500 {
		t.Fatalf("acknowledged an uncommitted message: %+v", ack)
	}
	if _, err := db.Exec(`DROP TRIGGER test_reject_receive`); err != nil {
		t.Fatal(err)
	}
	ack, _ = ackDingTalkTestFrame(s, account, frame)
	st, _ := a.Store.Snapshot()
	if ack["code"] != 200 || len(st.Runs) != 1 {
		t.Fatalf("redelivery did not commit: %+v", ack)
	}
}

func TestDingTalkTwoStreamConnectionsAndReconnect(t *testing.T) {
	a, s := newDingTalkTest(t)
	first, _, _ := s.Pair(t, "robot-a")
	second, _, _ := s.Pair(t, "robot-b")
	accounts := map[string]dingtalk.Account{first.ClientID: first, second.ClientID: second}
	var mu sync.Mutex
	visits := map[string]int{}
	acknowledged := make(chan string, 5)
	socket := httptest.NewTLSServer(websocket.Handler(func(ws *websocket.Conn) {
		client := ws.Request().URL.Query().Get("ticket")
		account := accounts[client]
		mu.Lock()
		visits[client]++
		visit := visits[client]
		mu.Unlock()
		ping := dingtalk.Frame{Type: "SYSTEM", Headers: map[string]string{"topic": "ping", "messageId": "heartbeat"}, Data: `{"opaque":"fixture"}`}
		if err := websocket.JSON.Send(ws, ping); err != nil {
			return
		}
		var pong struct {
			Code int
			Data string
		}
		if err := websocket.JSON.Receive(ws, &pong); err != nil || pong.Code != 200 || pong.Data != ping.Data {
			t.Errorf("ping response: %+v %v", pong, err)
			return
		}
		m := channeltest.Message(account, "same-message", false, "owner", "org", "shared listener")
		body, _ := json.Marshal(m)
		if err := websocket.JSON.Send(ws, dingtalk.Frame{Type: "CALLBACK", Headers: map[string]string{"topic": dingtalk.BotTopic, "messageId": state.ID()}, Data: string(body)}); err != nil {
			return
		}
		var ack struct{ Code int }
		if err := websocket.JSON.Receive(ws, &ack); err != nil || ack.Code != 200 {
			t.Errorf("callback response: %+v %v", ack, err)
			return
		}
		acknowledged <- client
		if client == first.ClientID && visit == 1 {
			_ = websocket.JSON.Send(ws, dingtalk.Frame{Type: "SYSTEM", Headers: map[string]string{"topic": "disconnect"}})
		}
		_, _ = io.Copy(io.Discard, ws)
	}))
	t.Cleanup(socket.Close)
	host, _ := url.Parse(socket.URL)
	s.Client.Dial = func(ctx context.Context, c *websocket.Config) (*websocket.Conn, error) {
		c.Location.Host = host.Host
		c.TlsConfig = socket.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
		return c.DialContext(ctx)
	}
	s.Client.HTTP.Transport = channeltest.Transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/v1.0/gateway/connections/open":
			var payload struct {
				ClientID      string
				Subscriptions []struct{ Topic string }
			}
			_ = json.NewDecoder(r.Body).Decode(&payload)
			if len(payload.Subscriptions) != 1 || payload.Subscriptions[0].Topic != dingtalk.BotTopic {
				t.Errorf("wrong subscription: %+v", payload)
			}
			return channeltest.Response(200, fmt.Sprintf(`{"endpoint":"wss://wss-open-connection.dingtalk.com/connect","ticket":%q}`, payload.ClientID)), nil
		case "/v1.0/oauth2/accessToken":
			return channeltest.Response(200, `{"accessToken":"fixture"}`), nil
		default:
			return channeltest.Response(200, `{"success":true}`), nil
		}
	})
	s.Start()
	t.Cleanup(s.Close)
	timeout := time.After(5 * time.Second)
	for i := 0; i < 3; i++ {
		select {
		case <-acknowledged:
		case <-timeout:
			t.Fatal("two Stream connections did not recover the disconnected account")
		}
	}
	st, _ := a.Store.Snapshot()
	mu.Lock()
	defer mu.Unlock()
	if visits[first.ClientID] != 2 || visits[second.ClientID] != 1 || len(st.Runs) != 2 {
		t.Fatalf("Stream reconnect affected another account or duplicated a Run: visits %v, runs %d", visits, len(st.Runs))
	}
}

func TestDingTalkQuotedReplyReachesTheBot(t *testing.T) {
	for _, tc := range []struct {
		name, payload, quote string
	}{
		{"text", `{"msgtype":"text","text":{"content":"Which message?","isReplyMsg":true,"repliedMsg":{"msgType":"text","content":"{\"text\":\"The original message\"}"}}}`, "The original message"},
		{"text with separate preview", `{"msgtype":"text","text":{"content":"Which message?","isReplyMsg":true,"repliedMsg":{"msgType":"text","content":{"text":"Preview","content":"The original message"}}}}`, "The original message"},
		{"card preview in rich text", `{"msgtype":"richText","content":{"richText":[{"text":"Which message?"}],"isReplyMsg":true,"repliedMsg":{"msgType":"interactiveCard","content":{"text":"Card preview"}}}}`, "Card preview"},
		{"card with rendered text", `{"msgtype":"text","text":{"content":"Which message?","isReplyMsg":true,"repliedMsg":{"msgType":"interactiveCard","content":{"text":"Yobo","cardContent":[{"elementType":"LIST","children":[{"elementType":"RICHTEXT","children":[{"elementType":"UNKNOWN","value":"layout"},{"elementType":"TEXT","value":"Actual card body"}]}]}]}}}}`, "Actual card body"},
		{"quoted chat record", `{"msgtype":"text","text":{"content":"Which message?","repliedMsg":{"msgType":"chatRecord","content":{"chatRecord":[{"senderName":"Lin","content":{"text":"The original message"}}]}}}}`, "Forwarded chat record\nLin: The original message"},
		{"quoted chat record summary", `{"msgtype":"richText","content":{"richText":[{"text":"Which message?"}],"isReplyMsg":true,"repliedMsg":{"msgType":"chatRecord","content":{"summary":"Lin: [message]"}}}}`, "Forwarded chat record\nPreview only (DingTalk did not provide the original messages):\nLin: [message]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, s := newDingTalkTest(t)
			account, _, _ := s.Pair(t, "robot")
			m := channeltest.Message(account, "reply", false, "owner", "org", "")
			if err := json.Unmarshal([]byte(tc.payload), &m); err != nil {
				t.Fatal(err)
			}
			if err := s.Accept(s.Context, account, m); err != nil {
				t.Fatal(err)
			}
			st, _ := a.Store.Snapshot()
			quotedJSON, _ := json.Marshal(tc.quote)
			if len(st.Runs) != 1 || !strings.HasPrefix(st.Runs[0].Goal, "Which message?\n") || !strings.Contains(st.Runs[0].Goal, string(quotedJSON)) {
				t.Fatalf("quote missing from request: %+v", st.Runs)
			}
			last := st.Messages[len(st.Messages)-1]
			if last.Text != "Which message?" || last.Quote == nil || last.Quote.Text != tc.quote {
				t.Fatalf("quote missing from message: %+v", last)
			}
		})
	}
}

func TestDingTalkForwardedChatRecord(t *testing.T) {
	for _, tc := range []struct {
		name, payload, want string
	}{
		{"records", `{"title":"Group history","summary":"Lin: [message]","records":[{"senderName":"Lin","content":"Decision A"},{"senderNick":"Bo","message":"Decision B"}]}`, "Forwarded chat record: Group history\nLin: Decision A\nBo: Decision B"},
		{"encoded messages", `"{\"messages\":\"[{\\\"sender\\\":\\\"Bo\\\",\\\"text\\\":\\\"Decision B\\\"}]\"}"`, "Forwarded chat record\nBo: Decision B"},
		{"summary", `{"title":"Group history","summary":"Lin: [message]\nBo: Decision B","chatRecord":[]}`, "Forwarded chat record: Group history\nPreview only (DingTalk did not provide the original messages):\nLin: [message]\nBo: Decision B"},
		{"empty", `{"title":"Group history","summary":"[]","records":"[]"}`, ""},
		{"absent", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, s := newDingTalkTest(t)
			account, _, _ := s.Pair(t, "robot")
			m := channeltest.Message(account, "forward", false, "owner", "org", "")
			m.MsgType, m.Content = "chatRecord", json.RawMessage(tc.payload)
			if err := s.Accept(s.Context, account, m); err != nil {
				t.Fatal(err)
			}
			st, _ := a.Store.Snapshot()
			if tc.want == "" {
				if len(st.Runs) != 0 || len(st.DingTalkOutbox) != 1 || !strings.Contains(st.DingTalkOutbox[0].Text, "No readable text in the forwarded chat record") {
					t.Fatalf("empty record should get a specific reply without calling the Bot: %+v", st.DingTalkOutbox)
				}
				return
			}
			recordJSON, _ := json.Marshal(tc.want)
			if len(st.Runs) != 1 || !strings.Contains(st.Runs[0].Goal, string(recordJSON)) || st.Messages[len(st.Messages)-1].Text != tc.want {
				t.Fatalf("forwarded text missing from the Bot request or chat: %+v", st.Runs)
			}
		})
	}
}

func TestDingTalkQuoteRecoversTheExactDeliveredMessage(t *testing.T) {
	a, s := newDingTalkTest(t)
	account, _, _ := s.Pair(t, "robot")
	if err := s.Accept(s.Context, account, channeltest.Message(account, "request", false, "owner", "org", "hello")); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.Update("test.result", "", "", func(st *state.State) error {
		st.Runs[0].Status, st.Runs[0].Result = "completed", "The actual answer"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s.Client.HTTP.Transport = channeltest.Transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/v1.0/oauth2/accessToken":
			return channeltest.Response(200, `{"accessToken":"fixture"}`), nil
		case "/v1.0/robot/oToMessages/batchSend":
			return channeltest.Response(200, `{"errcode":0,"processQueryKey":"sent-answer-key","openMsgId":"sent-answer-id"}`), nil
		default:
			t.Fatalf("unexpected endpoint: %s", r.URL.Path)
			return nil, context.Canceled
		}
	})
	s.Deliver()
	for _, tc := range []struct{ id, chat, key, original, want string }{
		{"same-chat-by-query-key", "dm-owner", "sent-answer-key", "", "The actual answer"},
		{"same-chat-by-replied-msg-id", "dm-owner", "", "sent-answer-id", "The actual answer"},
		{"other-chat", "different-chat", "", "sent-answer-id", "Yobo"},
	} {
		m := channeltest.Message(account, tc.id, false, "owner", "org", "")
		m.Chat, m.OriginalProcessQueryKey = tc.chat, tc.key
		m.Text.Content, m.Text.IsReply = "What did I quote?", true
		m.Text.Reply, _ = json.Marshal(object{"msgType": "markdown", "msgId": tc.original, "content": object{"text": "Yobo"}})
		if err := s.Accept(s.Context, account, m); err != nil {
			t.Fatal(err)
		}
		st, _ := a.Store.Snapshot()
		last := st.Messages[len(st.Messages)-1]
		if last.Quote == nil || last.Quote.Text != tc.want || !strings.Contains(st.Runs[len(st.Runs)-1].Goal, tc.want) {
			t.Fatalf("%s: wrong quote: %+v", tc.id, last.Quote)
		}
	}
}

func TestDingTalkWebhookOnlyReplyCanBeQuoted(t *testing.T) {
	a, s := newDingTalkTest(t)
	account, _, _ := s.Pair(t, "robot")
	m := channeltest.Message(account, "original", false, "owner", "org", "hello")
	m.Staff = ""
	if err := s.Accept(s.Context, account, m); err != nil {
		t.Fatal(err)
	}
	const answer = "Here is a detailed answer, longer than the title and with the original content."
	if err := a.Store.Update("test.result", "", "", func(st *state.State) error {
		st.Runs[0].Status, st.Runs[0].Result = "completed", answer
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var title string
	s.Client.HTTP.Transport = channeltest.Transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/v1.0/oauth2/accessToken":
			return channeltest.Response(200, `{"accessToken":"fixture"}`), nil
		case "/robot/sendBySession":
			var body struct{ Markdown struct{ Title, Text string } }
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Markdown.Text != answer {
				t.Fatalf("wrong webhook reply: %+v, %v", body, err)
			}
			title = body.Markdown.Title
			return channeltest.Response(200, `{"errcode":0}`), nil
		default:
			t.Fatalf("unexpected endpoint: %s", r.URL.Path)
			return nil, context.Canceled
		}
	})
	s.Deliver()
	quoted := func(id, chatID string) *chat.MessageQuote {
		t.Helper()
		m.ID, m.Chat, m.Text.Content, m.Text.IsReply = id, chatID, "What did I quote?", true
		m.Text.Reply, _ = json.Marshal(object{"msgType": "markdown", "msgId": "not-returned-by-webhook", "content": object{"text": title}})
		if err := s.Accept(s.Context, account, m); err != nil {
			t.Fatal(err)
		}
		st, _ := a.Store.Snapshot()
		return st.Messages[len(st.Messages)-1].Quote
	}
	if got := quoted("same-chat", m.Chat); got == nil || got.Text != answer {
		t.Fatalf("a webhook quote must restore the sent body, got %+v", got)
	}
	if got := quoted("different-chat", "other-dm"); got != nil && got.Text == answer {
		t.Fatal("the webhook reference escaped its conversation")
	}
}

func TestDingTalkMediaStagesBeforeExecuting(t *testing.T) {
	testDingTalkMedia(t, false)
}

func TestDingTalkMediaSurvivesUnconfirmedCommit(t *testing.T) {
	testDingTalkMedia(t, true)
}

func testDingTalkMedia(t *testing.T, interrupt bool) {
	t.Helper()
	a, s := newDingTalkTest(t)
	account, _, _ := s.Pair(t, "robot-a")
	if err := os.MkdirAll(filepath.Join(a.dataDir, "files"), 0700); err != nil {
		t.Fatal(err)
	}
	m := channeltest.Message(account, "media", false, "owner", "org", "")
	m.MsgType = "picture"
	m.Content = json.RawMessage(`{"downloadCode":"media-secret","fileName":"photo.png"}`)
	if err := s.Accept(s.Context, account, m); err != nil {
		t.Fatal(err)
	}
	before, _ := a.Store.Snapshot()
	p := dingtalkchannel.Receipt(&before, before.Runs[0].DingTalkReceipt)
	if before.Runs[0].Status != "preparing" || p.Media == "" || strings.Contains(p.Media, "media-secret") {
		t.Fatal("media was not durably staged")
	}
	s.Client.HTTP.Transport = channeltest.Transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/v1.0/oauth2/accessToken":
			return channeltest.Response(200, `{"accessToken":"fixture"}`), nil
		case "/v1.0/robot/messageFiles/download":
			return channeltest.Response(200, `{"downloadUrl":"https://media.dingtalk.com/photo"}`), nil
		case "/photo":
			if r.Header.Get("x-acs-dingtalk-access-token") != "" {
				t.Fatal("leaked the API token to the download host")
			}
			return channeltest.Response(200, "\x89PNG\r\n\x1a\nfixture"), nil
		default:
			return channeltest.Response(404, "{}"), nil
		}
	})
	if interrupt {
		unblock := statetest.BlockConfirmation(t, a.dataDir)
		s.PrepareMedia()
		if !a.Store.SyncRecoveryPending() {
			t.Fatal("attachment did not reach the pending commit")
		}
		s.Client.HTTP.Transport = channeltest.Transport(func(*http.Request) (*http.Response, error) {
			t.Fatal("retried a download while the original commit was unconfirmed")
			return nil, context.Canceled
		})
		s.PrepareMedia()
		unblock()
		reopen(t, a, s)
	} else {
		s.PrepareMedia()
	}
	after, _ := a.Store.Snapshot()
	if len(after.Files) != 1 || len(after.Runs[0].Files) != 1 || after.Runs[0].Status != "queued" || after.Files[0].ConversationID != after.Runs[0].ConversationID {
		t.Fatalf("attachment was not scoped to the queued run: %+v", after.Runs[0])
	}
	if after.Files[0].ID != after.Runs[0].Files[0] || dingtalkchannel.Receipt(&after, p.ID).Media != "" ||
		after.Files[0].Checksum != hash("\x89PNG\r\n\x1a\nfixture") {
		t.Fatal("the committed Run must reference the downloaded attachment")
	}
	if err := workspace.VerifyChecksum(after.Files[0].LocalPath, after.Files[0].Checksum); err != nil {
		t.Fatal(err)
	}
}

func TestDingTalkCredentialSurvivesUnconfirmedCommit(t *testing.T) {
	a, s := newDingTalkTest(t)
	account, _, _ := s.Pair(t, "robot")
	unblock := statetest.BlockConfirmation(t, a.dataDir)
	credentials := dingtalk.Credentials{Replace: account.ID, ClientID: account.ClientID, Secret: "replacement-secret"}
	next, err := s.Connect(s.Context, credentials)
	if !errors.Is(err, state.ErrStoreCheckpoint) {
		t.Fatalf("expected an unconfirmed credential change, got %v", err)
	}
	rejected, err := s.Connect(s.Context, credentials)
	if !errors.Is(err, state.ErrStoreCheckpoint) || s.HasMigrationCredential(rejected.ID, rejected.CredentialVersion) {
		t.Fatal("an already halted write retained an unused credential")
	}
	unblock()
	reopen(t, a, s)
	after, _ := a.Store.ReadOnly()
	if current := dingtalkchannel.Account(&after, account.ID); current == nil || current.CredentialVersion != next.CredentialVersion {
		t.Fatal("credential rotation was missing after restart")
	}
	secret, err := s.MigrationCredential(state.MigrationDingTalk{Account: account.ID, ClientID: account.ClientID})
	if err != nil || secret != credentials.Secret {
		t.Fatal("the current credential could not be read after restart")
	}
}

func TestDingTalkUnreadableAttachmentFinishesRun(t *testing.T) {
	a, s := newDingTalkTest(t)
	account, _, _ := s.Pair(t, "robot-a")
	m := channeltest.Message(account, "unreadable-media", false, "owner", "org", "")
	m.MsgType = "picture"
	m.Content = json.RawMessage(`{"downloadCode":"missing","fileName":"photo.png"}`)
	s.Client.HTTP.Transport = channeltest.Transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/v1.0/oauth2/accessToken" {
			return channeltest.Response(200, `{"accessToken":"fixture"}`), nil
		}
		return channeltest.Response(404, "{}"), nil
	})
	if err := s.Accept(s.Context, account, m); err != nil {
		t.Fatal(err)
	}
	s.PrepareMedia()
	st, _ := a.Store.Snapshot()
	if len(st.Runs) != 1 {
		t.Fatalf("expected one Run, got %d", len(st.Runs))
	}
	r := st.Runs[0]
	if r.Status != "completed" || r.StartState != "ended" || r.FinishedAt == "" || r.FinishedAt != r.Updated {
		t.Fatalf("unreadable attachment did not finish Run: %+v", r)
	}
	if len(st.Messages) != 1 || st.Messages[0].Text != "Attachment could not be downloaded." {
		t.Fatalf("expected attachment failure in the conversation: %+v", st.Messages)
	}
}

func TestDingTalkCardFallsBackOnlyAfterConfirmedRejection(t *testing.T) {
	for _, ambiguous := range []bool{false, true} {
		t.Run(fmt.Sprint(ambiguous), func(t *testing.T) {
			a, s := newDingTalkTest(t)
			account, primary, _ := s.Pair(t, "robot-a")
			if err := s.Save(account.ID, dingtalk.Settings{Access: "owner", DefaultBot: primary, Reply: dingtalk.ReplySettings{Mode: "auto", Template: "fixture.schema"}}); err != nil {
				t.Fatal(err)
			}
			if err := s.Accept(s.Context, account, channeltest.Message(account, "result", false, "owner", "org", "hello")); err != nil {
				t.Fatal(err)
			}
			if err := a.Store.Update("test.result", "", "", func(st *state.State) error {
				st.DingTalkOutbox = nil
				st.Runs[0].Status, st.Runs[0].Result = "completed", "answer"
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			markdown := 0
			s.Client.HTTP.Transport = channeltest.Transport(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/v1.0/oauth2/accessToken":
					return channeltest.Response(200, `{"accessToken":"fixture"}`), nil
				case "/v1.0/card/instances":
					return channeltest.Response(200, `{"success":true}`), nil
				case "/v1.0/card/instances/deliver":
					if ambiguous {
						return nil, context.DeadlineExceeded
					}
					return channeltest.Response(403, `{}`), nil
				case "/robot/sendBySession":
					markdown++
					return channeltest.Response(200, `{"errcode":0}`), nil
				case "/v1.0/robot/oToMessages/batchSend":
					return channeltest.Response(403, `{}`), nil
				default:
					t.Fatalf("unexpected delivery endpoint %s", r.URL.Path)
					return nil, context.Canceled
				}
			})
			s.Deliver()
			s.Deliver()
			st, _ := a.Store.Snapshot()
			expectedState, expectedSends := "sent", 1
			if ambiguous {
				expectedState, expectedSends = "unknown", 0
			}
			if st.DingTalkOutbox[0].State != expectedState || markdown != expectedSends {
				t.Fatalf("card fallback state=%s, Markdown sends=%d", st.DingTalkOutbox[0].State, markdown)
			}
		})
	}
}
