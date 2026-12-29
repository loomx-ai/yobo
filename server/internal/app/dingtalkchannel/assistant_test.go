package dingtalkchannel_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"yobo/server/internal/app/dingtalkchannel"
	"yobo/server/internal/app/dingtalkchannel/channeltest"
	"yobo/server/internal/assistant"
	"yobo/server/internal/chat"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/state"
)

func TestAssistantDingTalkVerifiedPrivateDeliveryAndExactContinuation(t *testing.T) {
	a, s, account := assistantDingTalkFixture(t)
	requests := 0
	installAssistantDingTalkTransport(t, s, account, func(text string) (int, string) {
		requests++
		switch requests {
		case 1:
			if !strings.Contains(text, "Yobo assistant reminder test.") {
				t.Errorf("unexpected verification: %q", text)
			}
			return 200, `{"processQueryKey":"test-key"}`
		case 2:
			if !strings.Contains(text, "Review the release") || strings.Contains(text, "Private desktop evidence") {
				t.Errorf("wrong reminder body: %q", text)
			}
			return 200, `{"processQueryKey":"reminder-key","openMsgId":"reminder-remote"}`
		default:
			t.Errorf("unexpected private delivery %d: %q", requests, text)
			return 500, `{}`
		}
	})
	receipt := hash(account.ID + "\x00private-chat")
	if err := s.SetAssistantTarget(account.ID, receipt); err == nil {
		t.Fatal("ordinary chat authorized assistant delivery without testing")
	}
	if err := s.TestAssistantTarget(account.ID, receipt); err != nil {
		t.Fatal(err)
	}
	if err := s.TestAssistantTarget(account.ID, receipt); err != nil {
		t.Fatal(err)
	}
	s.Deliver()
	selected, targets := s.AssistantTargets()
	if selected != nil || len(targets) != 1 || targets[0].Status != "verified" || targets[0].ReceiptID != receipt {
		t.Fatalf("the confirmed test did not expose the target: selected=%+v, targets=%+v", selected, targets)
	}
	if err := s.SetAssistantTarget(account.ID, receipt); err != nil {
		t.Fatal(err)
	}
	saveAssistantDingTalkNotice(t, a.Store)
	st, _ := a.Store.Snapshot()
	if !dingtalkchannel.AssistantUsesDingTalk(&st, "notice", time.Now()) {
		t.Fatal("pending mirror did not take precedence over a system banner")
	}
	s.Deliver()
	st, _ = a.Store.Snapshot()
	if requests != 2 {
		t.Fatalf("wanted one test and one reminder, got %d requests", requests)
	}
	if _, status := dingtalkchannel.AssistantDingTalkDelivery(&st, "notice"); status != "sent" {
		t.Fatalf("the mirror lacks its confirmed receipt: %s", status)
	}
	if id := dingtalkchannel.AssistantDingTalkReceipt(&st, "notice"); id != "reminder-remote" && id != "reminder-key" {
		t.Fatalf("the mirror lacks a usable remote identifier: %q", id)
	}
	base := len(st.Runs)
	for _, reply := range []struct {
		name, sender, key string
		group             bool
	}{
		{name: "only-preview", sender: "owner"},
		{name: "wrong-owner", sender: "other", key: "reminder-key"},
		{name: "group", sender: "owner", key: "reminder-key", group: true},
	} {
		m := channeltest.Message(account, reply.name, reply.group, reply.sender, "org", "\u7ee7\u7eed")
		m.OriginalProcessQueryKey, m.Text.IsReply = reply.key, true
		m.Text.Reply = json.RawMessage(`{"msgType":"markdown","content":{"text":"Review the release"}}`)
		if err := s.Accept(s.Context, account, m); err != nil {
			t.Fatal(err)
		}
	}
	st, _ = a.Store.Snapshot()
	if len(st.Runs) != base || len(st.Runs[0].Inputs) != 0 || st.Assistant.Notice("notice").RunID != "" {
		t.Fatal("an ambiguous or unauthorized quote reached an active run")
	}

	m := channeltest.Message(account, "exact", false, "owner", "org", "\u7ee7\u7eed")
	m.OriginalProcessQueryKey = "reminder-key"
	errs := make(chan error, 2)
	var concurrent sync.WaitGroup
	concurrent.Go(func() { errs <- s.Accept(s.Context, account, m) })
	concurrent.Go(func() {
		errs <- a.Store.Update("message.accepted", "", "", func(st *state.State) error {
			_, err := st.ContinueAssistantNotice("notice", "Continue", "desktop", time.Now())
			return err
		})
	})
	concurrent.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	m.ID = "exact-again"
	if err := s.Accept(s.Context, account, m); err != nil {
		t.Fatal(err)
	}
	st, _ = a.Store.Snapshot()
	run := st.Run(st.Assistant.Notice("notice").RunID)
	if len(st.Runs) != base+1 || run == nil || run.ConversationID != st.MainConversation(st.Assistant.BotID).ID ||
		len(st.Runs[0].Inputs) != 0 || st.Assistant.Item("item").Status != assistant.Done {
		t.Fatalf("continuation did not resolve exactly one desktop run: new runs=%d, run=%+v", len(st.Runs)-base, run)
	}
}

func TestAssistantDingTalkRechecksAuthorizationBeforeTheProviderSend(t *testing.T) {
	a, s, account := assistantDingTalkFixture(t)
	installAssistantDingTalkTransport(t, s, account, func(text string) (int, string) {
		return 200, `{"processQueryKey":"test-key"}`
	})
	verifyAssistantDingTalkTarget(t, s, account)
	saveAssistantDingTalkNotice(t, a.Store)
	s.Client.HTTP.Transport = channeltest.Transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/v1.0/oauth2/accessToken" {
			if err := s.SetAssistantTarget("", ""); err != nil {
				t.Error(err)
			}
			return channeltest.Response(200, `{"accessToken":"fixture"}`), nil
		}
		t.Errorf("after revocation, request reached %s", r.URL.Path)
		return nil, errors.New("unexpected send")
	})
	s.Deliver()
	st, _ := a.Store.Snapshot()
	_, status := dingtalkchannel.AssistantDingTalkDelivery(&st, "notice")
	if status != "revoked" || st.Message("desktop-notice") == nil {
		t.Fatalf("revocation lost the original or left a valid send: %s", status)
	}
}

func TestAssistantDingTalkDoesNotResendAnUnknownDelivery(t *testing.T) {
	a, s, account := assistantDingTalkFixture(t)
	requests := 0
	installAssistantDingTalkTransport(t, s, account, func(text string) (int, string) {
		requests++
		if requests == 1 {
			return 200, `{"processQueryKey":"test-key"}`
		}
		return 502, `{}`
	})
	verifyAssistantDingTalkTarget(t, s, account)
	saveAssistantDingTalkNotice(t, a.Store)
	s.Deliver()
	st, _ := a.Store.Snapshot()
	id, status := dingtalkchannel.AssistantDingTalkDelivery(&st, "notice")
	if requests != 2 || status != "unknown" || !dingtalkchannel.AssistantUsesDingTalk(&st, "notice", time.Now()) ||
		st.Message("desktop-notice") == nil {
		t.Fatalf("lost original or uncertain send: requests=%d, status=%s", requests, status)
	}
	if err := s.Retry(id); err == nil {
		t.Fatal("unknown send was retried")
	}
	s.Deliver()
	if requests != 2 {
		t.Fatalf("an ambiguous response triggered another send: %d", requests)
	}
}

func TestAssistantDingTalkDefersBeforeClaimAndAfterTokenWhenQuiet(t *testing.T) {
	a, s, account := assistantDingTalkFixture(t)
	installAssistantDingTalkTransport(t, s, account, func(text string) (int, string) {
		return 200, `{"processQueryKey":"test-key"}`
	})
	verifyAssistantDingTalkTarget(t, s, account)
	saveAssistantDingTalkNotice(t, a.Store)
	quiet := func(on bool) {
		t.Helper()
		if err := a.Store.Update("assistant.settings", "", "", func(st *state.State) error {
			st.Assistant.QuietStart, st.Assistant.QuietEnd = "00:00", "00:00"
			if on {
				now := time.Now().UTC()
				st.Assistant.QuietStart = now.Add(-time.Hour).Format("15:04")
				st.Assistant.QuietEnd = now.Add(time.Hour).Format("15:04")
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	tokens := 0
	s.Client.HTTP.Transport = channeltest.Transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/v1.0/oauth2/accessToken" {
			tokens++
			quiet(true)
			return channeltest.Response(200, `{"accessToken":"fixture"}`), nil
		}
		t.Errorf("quiet hours allowed a request to %s", r.URL.Path)
		return nil, errors.New("unexpected send")
	})
	quiet(true)
	s.Deliver()
	if tokens != 0 {
		t.Fatal("quiet delivery obtained a token")
	}
	quiet(false)
	s.Deliver()
	st, _ := a.Store.Snapshot()
	_, status := dingtalkchannel.AssistantDingTalkDelivery(&st, "notice")
	if tokens != 1 || status != "pending" {
		t.Fatalf("quiet started after token: %d tokens, %s delivery", tokens, status)
	}
	quiet(false)
	sends := 0
	installAssistantDingTalkTransport(t, s, account, func(text string) (int, string) {
		sends++
		return 200, `{"processQueryKey":"sent-after-quiet"}`
	})
	s.Deliver()
	st, _ = a.Store.Snapshot()
	if id := dingtalkchannel.AssistantDingTalkReceipt(&st, "notice"); sends != 1 || id != "sent-after-quiet" {
		t.Fatalf("quiet delivery did not resume with one send: %d, %q", sends, id)
	}
}

func TestAssistantDingTalkRetryNeedsCoordinationForAdmittedNotices(t *testing.T) {
	a, s, account := assistantDingTalkFixture(t)
	installAssistantDingTalkTransport(t, s, account, func(string) (int, string) {
		return 200, `{"processQueryKey":"test-key"}`
	})
	verifyAssistantDingTalkTarget(t, s, account)
	saveAssistantDingTalkNotice(t, a.Store)
	for _, enabled := range []bool{true, false} {
		var id string
		if err := a.Store.Update("fixture.failed_send", "", "", func(st *state.State) error {
			st.Assistant.SyncEnabled = enabled
			st.Assistant.SyncOwner, st.Assistant.SourceOwner = "owner", "owner"
			st.Assistant.LeaseEpoch, st.Assistant.LeaseUntil = 1, time.Now().Add(time.Hour)
			st.Assistant.Notice("notice").DeliveryEpoch = 1
			id, _ = dingtalkchannel.AssistantDingTalkDelivery(st, "notice")
			for i := range st.DingTalkOutbox {
				if d := &st.DingTalkOutbox[i]; d.ID == id {
					d.State = "failed"
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := s.Retry(id); err == nil {
			t.Fatalf("retry bypassed coordinated admission with sync enabled=%t", enabled)
		}
	}
}

func TestAssistantDingTalkRecoveryKeepsOneOriginalAcrossSendBoundaries(t *testing.T) {
	for _, stage := range []struct {
		before, after string
		sends         int
	}{
		{before: "pending", after: "sent", sends: 1},
		{before: "sending", after: "unknown", sends: 0},
	} {
		t.Run(stage.before, func(t *testing.T) {
			a, s, account := assistantDingTalkFixture(t)
			installAssistantDingTalkTransport(t, s, account, func(text string) (int, string) {
				return 200, `{"processQueryKey":"test-key"}`
			})
			verifyAssistantDingTalkTarget(t, s, account)
			saveAssistantDingTalkNotice(t, a.Store)
			if err := a.Store.Update("fixture.crash", "", "", func(st *state.State) error {
				st.Runs[0].Status = "completed"
				mirror, _ := dingtalkchannel.AssistantDingTalkDelivery(st, "notice")
				for i := range st.DingTalkOutbox {
					if st.DingTalkOutbox[i].ID == mirror {
						st.DingTalkOutbox[i].State = stage.before
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			reopen(t, a, s)
			if err := a.Store.Update("dingtalk.recovered", "", "", func(st *state.State) error {
				dingtalk.RecoverDeliveries(st.DingTalkOutbox, st.DingTalkReceipts)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			calls := 0
			installAssistantDingTalkTransport(t, s, account, func(text string) (int, string) {
				calls++
				return 200, `{"processQueryKey":"receipt-after-restart"}`
			})
			s.Deliver()
			s.Deliver()
			st, _ := a.Store.Snapshot()
			_, status := dingtalkchannel.AssistantDingTalkDelivery(&st, "notice")
			originals := 0
			for _, m := range st.Messages {
				if m.ID == "desktop-notice" {
					originals++
				}
			}
			if calls != stage.sends || status != stage.after || originals != 1 {
				t.Fatalf("unexpected restart: %d sends, state %s, %d originals", calls, status, originals)
			}
		})
	}
}

func TestAssistantDingTalkObservationRequiresItsOwnScopeAndPlainTextProvenance(t *testing.T) {
	a, s, account := assistantDingTalkFixture(t)
	receipt := hash(account.ID + "\x00private-chat")
	installAssistantDingTalkTransport(t, s, account, func(string) (int, string) {
		return 200, `{"processQueryKey":"test-key"}`
	})
	verifyAssistantDingTalkTarget(t, s, account)
	st, _ := a.Store.Snapshot()
	first := *st.Message(dingtalkchannel.Receipt(&st, receipt).ChatMessageID)
	if st.AssistantObservationAllowed(first) {
		t.Fatal("delivery verification granted permission to observe chat")
	}
	base := st.Assistant.ChatRevision
	if err := s.SetAssistantObservation(account.ID, receipt); err != nil {
		t.Fatal(err)
	}
	st, _ = a.Store.Snapshot()
	if st.AssistantObservationAllowed(first) || st.Assistant.DingTalkObservation.ObservationSince.IsZero() {
		t.Fatal("enablement retroactively granted access to the receipt used for verification")
	}

	forward := channeltest.Message(account, "forwarded", false, "owner", "org", "")
	forward.MsgType = "chatRecord"
	forward.Content = json.RawMessage(`{"chatRecord":[{"senderName":"Colleague","content":{"text":"A deadline"}}]}`)
	if err := s.Accept(s.Context, account, forward); err != nil {
		t.Fatal(err)
	}
	quoted := channeltest.Message(account, "quoted", false, "owner", "org", "Quoted text belongs to someone else")
	quoted.Text.IsReply = true
	quoted.Text.Reply = json.RawMessage(`{"msgType":"text","content":{"text":"A forwarded deadline"}}`)
	if err := s.Accept(s.Context, account, quoted); err != nil {
		t.Fatal(err)
	}
	group := channeltest.Message(account, "group", true, "owner", "org", "A group deadline")
	if err := s.Accept(s.Context, account, group); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAssistantObservation(account.ID, hash(account.ID+"\x00group")); err == nil {
		t.Fatal("group history was authorized")
	}
	if err := s.Accept(s.Context, account, channeltest.Message(account, "observed", false, "owner", "org", "My next deadline")); err != nil {
		t.Fatal(err)
	}
	st, _ = a.Store.Snapshot()
	var observed []string
	for _, m := range st.Messages {
		if st.AssistantObservationAllowed(m) {
			observed = append(observed, m.Text)
		}
	}
	if len(observed) != 1 || observed[0] != "My next deadline" || st.Assistant.ChatRevision != base+1 {
		t.Fatalf("observation escaped its authorized plain-text scope: %q", observed)
	}
	current := *st.Message(dingtalkchannel.Receipt(&st, hash(account.ID+"\x00observed")).ChatMessageID)
	forged := current
	forged.ID = "wrong-message"
	if st.AssistantObservationAllowed(forged) {
		t.Fatal("message without a matching inbound receipt was observed")
	}
	if err := s.SetAssistantTarget("", ""); err != nil {
		t.Fatal(err)
	}
	st, _ = a.Store.Snapshot()
	if !st.AssistantObservationAllowed(current) {
		t.Fatal("the independent observation permission changed when mirroring was disabled")
	}
	if err := s.SetAssistantObservation("", ""); err != nil {
		t.Fatal(err)
	}
	st, _ = a.Store.Snapshot()
	if st.AssistantObservationAllowed(current) {
		t.Fatal("revoked observation proof was still accepted")
	}
}

func assistantDingTalkFixture(t *testing.T) (*channelServer, *channeltest.Fixture, dingtalk.Account) {
	t.Helper()
	a, s := newDingTalkTest(t)
	account, _, _ := s.Pair(t, "private-robot")
	if err := s.Accept(s.Context, account, channeltest.Message(account, "private-chat", false, "owner", "org", "Hello")); err != nil {
		t.Fatal(err)
	}
	mainDir := t.TempDir()
	if err := a.Store.Update("assistant.introduced", "", "", func(st *state.State) error {
		st.Assistant.Enabled, st.Assistant.Introduced = true, true
		st.Assistant.TimeZone, st.Assistant.QuietStart, st.Assistant.QuietEnd = "UTC", "00:00", "00:00"
		st.MainConversation(st.Assistant.BotID).Workdir = mainDir
		st.Runs[0].Status = "running"
		dingtalkchannel.Account(st, account.ID).Reply.NoReaction = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return a, s, account
}

func verifyAssistantDingTalkTarget(t *testing.T, s *channeltest.Fixture, account dingtalk.Account) {
	t.Helper()
	id := hash(account.ID + "\x00private-chat")
	if err := s.TestAssistantTarget(account.ID, id); err != nil {
		t.Fatal(err)
	}
	s.Deliver()
	if err := s.SetAssistantTarget(account.ID, id); err != nil {
		t.Fatal(err)
	}
}

func saveAssistantDingTalkNotice(t *testing.T, store *state.Store) {
	t.Helper()
	now := time.Now().UTC()
	if err := store.Update("assistant.published", "", "", func(st *state.State) error {
		c := st.MainConversation(st.Assistant.BotID)
		item := assistant.FollowUp{Item: assistant.Item{
			ID: "item", NoticeID: "notice", Title: "Review the release", Status: assistant.Notified, ExpiresAt: now.Add(time.Hour),
		}, EvidenceMessageID: "evidence", Version: 1}
		notice := assistant.Notice{ID: "notice", ItemID: "item", MessageID: "desktop-notice", Version: 1, Published: now}
		st.Messages = append(st.Messages,
			chat.Message{ID: "evidence", ConversationID: c.ID, Role: "user", Text: "Private desktop evidence"},
			chat.Message{ID: notice.MessageID, ConversationID: c.ID, Role: "assistant", Text: item.Title, Unread: true},
		)
		st.Assistant.Items = append(st.Assistant.Items, item)
		st.Assistant.Notices = append(st.Assistant.Notices, notice)
		dingtalkchannel.QueueAssistantNotice(st, notice, item, now)
		dingtalkchannel.QueueAssistantNotice(st, notice, item, now)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func installAssistantDingTalkTransport(t *testing.T, s *channeltest.Fixture, account dingtalk.Account, send func(string) (int, string)) {
	t.Helper()
	s.Client.HTTP.Transport = channeltest.Transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/v1.0/oauth2/accessToken":
			return channeltest.Response(200, `{"accessToken":"fixture"}`), nil
		case "/v1.0/robot/oToMessages/batchSend":
			var request struct {
				RobotCode string
				UserIDs   []string
				MsgParam  string
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.RobotCode != account.ClientID ||
				len(request.UserIDs) != 1 || request.UserIDs[0] != "staff-owner" {
				t.Errorf("bad recipient: %+v, %v", request, err)
				return nil, errors.New("invalid recipient")
			}
			status, response := send(request.MsgParam)
			return channeltest.Response(status, response), nil
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
			return nil, errors.New("unexpected endpoint")
		}
	})
}
