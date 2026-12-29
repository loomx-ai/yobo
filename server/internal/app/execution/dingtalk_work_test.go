package execution

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"yobo/server/internal/app/dingtalkchannel"
	"yobo/server/internal/app/dingtalkchannel/channeltest"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/httpapi"
)

func array(m object, key string) []any {
	values, _ := m[key].([]any)
	return values
}

func TestDingTalkFollowupQueuesRouterWhileWorkerRuns(t *testing.T) {
	for _, group := range []bool{false, true} {
		name := "direct"
		if group {
			name = "shared group"
		}
		t.Run(name, func(t *testing.T) {
			a, s := newDingTalkTest(t)
			account, botID, _ := s.Pair(t, "robot")
			if group {
				if err := s.Accept(s.Context, account, channeltest.Message(account, "enable", true, "owner", "org", "enable group")); err != nil {
					t.Fatal(err)
				}
				if err := s.Save(account.ID, dingtalk.Settings{Access: "owner", DefaultBot: botID, Groups: []dingtalk.Group{{
					ID: "group", Enabled: true, Access: "organization", Shared: true,
				}}}); err != nil {
					t.Fatal(err)
				}
			}
			send := func(id, sender, text string) {
				t.Helper()
				m := channeltest.Message(account, id, group, sender, "org", text)
				if err := s.Accept(s.Context, account, m); err != nil {
					t.Fatal(err)
				}
			}
			send("original", "owner", "Create a task")
			st, _ := a.store.Snapshot()
			a.execute = func(ctx context.Context, in engineInput) (string, error) {
				return in.Call(ctx, "start_work", json.RawMessage(`{"goal":"Create a task","input":"","expected":"Task link"}`))
			}
			a.process(s.Context, st.Runs[0])
			st, _ = a.store.Snapshot()
			if len(st.Runs) != 2 || st.Runs[1].Role != "worker" {
				t.Fatal("first message did not start a Worker")
			}
			worker := st.Runs[1]
			started := make(chan engineInput, 1)
			ctx, cancel := context.WithCancel(s.Context)
			a.execute = func(ctx context.Context, in engineInput) (string, error) {
				started <- in
				<-ctx.Done()
				return "", ctx.Err()
			}
			done := make(chan struct{})
			go func() { defer close(done); a.work(ctx, worker) }()
			t.Cleanup(func() { cancel(); <-done })
			var in engineInput
			select {
			case in = <-started:
			case <-time.After(time.Second):
				t.Fatal("Worker did not start")
			}
			wantRuns := 3
			if group {
				send("other-member", "member", "Do a different task")
				wantRuns++
			}
			const followup = "Also send the link in a private message"
			send("followup", "owner", followup)
			send("followup", "owner", followup) // Delivery retry.
			st, _ = a.store.Snapshot()
			if len(st.Runs) != wantRuns || len(st.Runs[1].Inputs) != 0 {
				t.Fatalf("follow-up did not queue one Router run: got %d runs and %d Worker inputs", len(st.Runs), len(st.Runs[1].Inputs))
			}
			select {
			case input := <-in.Followups:
				t.Fatalf("unexpected Worker input: %q", input.Prompt)
			default:
			}
			router := st.Runs[len(st.Runs)-1]
			receipt := dingtalkchannel.Receipt(&st, hash(account.ID+"\x00followup"))
			if receipt == nil || receipt.Run != router.ID || router.Role != "router" || router.Goal != followup {
				t.Fatal("follow-up was not recorded against its Router run")
			}
			next := channeltest.Message(account, "next", group, "owner", "org", "Start the next task")
			next.Text.IsReply = true
			next.Text.Reply = json.RawMessage(`{"msgId":"followup"}`)
			if err := s.Accept(s.Context, account, next); err != nil {
				t.Fatal(err)
			}
			st, _ = a.store.Snapshot()
			if quote := st.Messages[len(st.Messages)-1].Quote; quote == nil || quote.Text != followup {
				t.Fatalf("follow-up could not be quoted: %+v", quote)
			}
			if len(st.Runs) != wantRuns || len(st.Run(router.ID).Inputs) != 1 || len(st.Run(worker.ID).Inputs) != 0 {
				t.Fatal("the quoted message did not reach the queued Router")
			}
		})
	}
}

func TestDingTalkQuestionsAcceptOrdinaryReplies(t *testing.T) {
	for _, quoted := range []bool{false, true} {
		name := "option"
		if quoted {
			name = "quote"
		}
		t.Run(name, func(t *testing.T) {
			a, s := newDingTalkTest(t)
			account, _, _ := s.Pair(t, "robot")
			if err := s.Accept(s.Context, account, channeltest.Message(account, "request", true, "owner", "org", "Create a work item")); err != nil {
				t.Fatal(err)
			}
			st, _ := a.store.Snapshot()
			a.execute = func(ctx context.Context, in engineInput) (string, error) {
				return in.Call(ctx, "ask_user", json.RawMessage(`{"message":"","question":"Choose a project","options":["Project A","Project B"],"multiSelect":false}`))
			}
			a.process(s.Context, st.Runs[0])
			s.Client.HTTP.Transport = channeltest.Transport(func(req *http.Request) (*http.Response, error) {
				switch req.URL.Path {
				case "/v1.0/oauth2/accessToken":
					return channeltest.Response(200, `{"accessToken":"fixture"}`), nil
				case "/v1.0/robot/groupMessages/send":
					var body object
					_ = json.NewDecoder(req.Body).Decode(&body)
					params := decode([]byte(str(body, "msgParam")))
					if str(params, "text") != "Choose a project\nProject A\nProject B" {
						t.Fatalf("unexpected question output: %v", params)
					}
					return channeltest.Response(200, `{"openMsgId":"question-message"}`), nil
				default:
					t.Fatalf("unexpected request: %s", req.URL.Path)
					return nil, context.Canceled
				}
			})
			s.Deliver()
			reply := channeltest.Message(account, "reply", true, "owner", "org", "Project A")
			if quoted {
				reply.Text.Content = "Project C, please"
				reply.OriginalMsgID = "question-message"
			}
			unrelated := reply
			unrelated.ID, unrelated.Chat = "other-group", "other-group"
			if err := s.Accept(s.Context, account, unrelated); err != nil {
				t.Fatal(err)
			}
			st, _ = a.store.Snapshot()
			if st.Messages[1].Question.Answer != "" {
				t.Fatal("another group answered this question")
			}
			if err := s.Accept(s.Context, account, reply); err != nil {
				t.Fatal(err)
			}
			st, _ = a.store.Snapshot()
			next := st.Runs[len(st.Runs)-1]
			if st.Messages[1].Question.Answer != reply.Text.Content || !strings.Contains(next.Goal, st.Runs[0].Goal) || !strings.Contains(next.Goal, reply.Text.Content) {
				t.Fatalf("answer did not continue the original request: %q", next.Goal)
			}
		})
	}
}

func TestDingTalkGroupWorkReturnsLinkAndMentionsVerifiedMember(t *testing.T) {
	testDingTalkGroupWorkResult(t)
}

func TestDingTalkRevocationBeforeHandoff(t *testing.T) {
	for _, role := range []string{"router", "worker"} {
		t.Run(role, func(t *testing.T) {
			a, s := newDingTalkTest(t)
			account, _, _ := s.Pair(t, "robot")
			msg := channeltest.Message(account, "request", false, "owner", "org", "Check the notes")
			if err := s.Accept(s.Context, account, msg); err != nil {
				t.Fatal(err)
			}
			st, _ := a.store.Snapshot()
			root := st.Runs[0]
			a.execute = func(_ context.Context, in engineInput) (string, error) {
				router := strings.Contains(in.Instructions, "You are Yobo's Router.")
				if (router && role == "router") || (!router && role == "worker") {
					if err := a.store.Update("fixture", "", "", func(st *State) error {
						dingtalkchannel.Receipt(st, root.DingTalkReceipt).Revoked = true
						return nil
					}); err != nil {
						t.Fatal(err)
					}
				}
				if router {
					return in.Call(s.Context, "start_work", json.RawMessage(`{"goal":"Check","input":"","expected":"summary"}`))
				}
				return "Contents from the notes", nil
			}
			a.process(s.Context, root)
			st, _ = a.store.Snapshot()
			if role == "router" {
				if len(st.WorkItems) != 0 || st.Run(root.ID).Status != "failed" {
					t.Fatal("revoked Router dispatched work")
				}
				return
			}
			a.work(s.Context, st.Runs[1])
			st, _ = a.store.Snapshot()
			if w := st.WorkItems[0]; w.Status != "failed" || w.Result != "" || st.Run(w.ActiveRunID).Report != nil {
				t.Fatal("revoked Worker published its result", w)
			}
		})
	}
}

func testDingTalkGroupWorkResult(t *testing.T) {
	a, s := newDingTalkTest(t)
	account, _, _ := s.Pair(t, "robot")
	m := channeltest.Message(account, "request", true, "owner", "org", testChinese["DingTalk create work item"])
	m.SenderNick = testChinese["DingTalk sender name"]
	member := testChinese["DingTalk mentioned member"]
	quote := testChinese["DingTalk quoted work item"]
	if err := json.Unmarshal([]byte(`[{"dingtalkId":"encrypted-member","staffId":"verified-staff"}]`), &m.AtUsers); err != nil {
		t.Fatal(err)
	}
	m.Text.IsReply = true
	m.Text.Reply = json.RawMessage(marshal(object{"msgType": "text", "msgId": "original", "content": object{"text": quote}}))
	if err := s.Accept(s.Context, account, m); err != nil {
		t.Fatal(err)
	}
	st, _ := a.store.Snapshot()
	link := "https://example.com/work-items/123"
	seen := 0
	a.execute = func(ctx context.Context, in engineInput) (string, error) {
		seen++
		if in.OutputSchema != nil {
			t.Fatal("unexpected output schema", in.Engine, in.OutputSchema)
		}
		if !strings.Contains(in.Prompt, m.Text.Content) || !strings.Contains(in.Prompt, quote) || !strings.Contains(in.Prompt, marshal(object{"name": member, "staffId": "verified-staff"})) {
			t.Fatalf("call %d lost the message, its mention or its quote: %s", seen, in.Prompt)
		}
		if seen == 1 {
			return in.Call(ctx, "start_work", json.RawMessage(`{"goal":"Create a work item","input":"","expected":"work item link"}`))
		}
		s.Deliver()
		summary := testChinese["DingTalk assigned work item"] + "(" + link + ")"
		if _, err := in.Call(ctx, "report_work", json.RawMessage(`{"outcome":"result","summary":"created","dingTalkAt":{"staffId":"all"}}`)); err == nil {
			t.Fatal("allowed a mention of everyone")
		}
		_, err := in.Call(ctx, "report_work", json.RawMessage(marshal(object{"outcome": "result", "summary": "created", "dingTalkAt": object{"staffId": "verified-staff"}})))
		return summary, err
	}
	mentions, thinking := 0, 0
	s.Client.HTTP.Transport = channeltest.Transport(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/v1.0/oauth2/accessToken":
			return channeltest.Response(200, `{"accessToken":"fixture"}`), nil
		case "/topapi/v2/user/get":
			var body object
			_ = json.NewDecoder(req.Body).Decode(&body)
			if str(body, "userid") != "verified-staff" {
				t.Fatal("the lookup must use the actual mention")
			}
			return channeltest.Response(200, marshal(object{"errcode": 0, "result": object{"name": member}})), nil
		case "/v1.0/robot/emotion/reply":
			var body object
			_ = json.NewDecoder(req.Body).Decode(&body)
			if str(body, "openMsgId") != m.ID {
				t.Fatal("reaction was not applied to the original user message")
			}
			if emotion := str(body, "emotionName"); emotion == "" || str(obj(body, "textEmotion"), "text") != emotion {
				t.Fatal("reaction payload lost its display text")
			}
			if str(body, "emotionName") == uiCopy("zh-CN", "Thinking") {
				thinking++
			}
			return channeltest.Response(200, `{"errcode":0}`), nil
		case "/v1.0/robot/emotion/recall":
			return channeltest.Response(200, `{"errcode":0}`), nil
		case "/v1.0/robot/groupMessages/send":
			t.Fatal("the proactive group API can accept the message without mentioning anyone")
			return nil, context.Canceled
		case "/robot/sendBySession":
			var body object
			_ = json.NewDecoder(req.Body).Decode(&body)
			ids := array(obj(body, "at"), "atUserIds")
			text := str(obj(body, "markdown"), "text")
			if len(ids) != 1 || ids[0] != "verified-staff" || !strings.Contains(text, link) || !strings.HasPrefix(text, "@verified-staff ") {
				t.Fatalf("webhook lost the link or mention: %v", body)
			}
			mentions++
			return channeltest.Response(200, `{"errcode":0,"openMsgId":"work-reply"}`), nil
		default:
			t.Fatalf("unexpected request: %s", req.URL.Path)
			return nil, context.Canceled
		}
	})
	a.process(s.Context, st.Runs[0])
	st, _ = a.store.Snapshot()
	if got := httpapi.ProjectState(st).Messages[0].Text; got != testChinese["DingTalk create work item with mention"] {
		t.Fatalf("chat history did not restore the mention inline: %q", got)
	}
	a.work(s.Context, st.Runs[1])
	if seen != 2 || thinking != 1 {
		t.Fatalf("expected Router and Worker calls and one thinking reaction, got %d calls and %d reactions", seen, thinking)
	}
	for range 4 {
		s.Deliver()
	}
	if mentions != 1 {
		t.Fatalf("expected one reply with a real mention, got %d", mentions)
	}
}
