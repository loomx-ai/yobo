package execution

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"yobo/server/internal/app/dingtalkchannel"
	"yobo/server/internal/app/dingtalkchannel/channeltest"
	"yobo/server/internal/chat"
	"yobo/server/internal/dingtalk"
)

func TestDingTalkPlainClarificationContinuesTheSameWork(t *testing.T) {
	for _, scenario := range []string{"continue", "already handled", "new topic", "ambiguous", "different sender", "expired"} {
		t.Run(scenario, func(t *testing.T) {
			a, s := newDingTalkTest(t)
			account, botID, _ := s.Pair(t, "robot")
			shared := scenario == "different sender"
			if shared {
				if err := s.Accept(s.Context, account, channeltest.Message(account, "enable", true, "owner", "org", "enable group")); err != nil {
					t.Fatal(err)
				}
				if err := s.Save(account.ID, dingtalk.Settings{Access: "owner", DefaultBot: botID, Groups: []dingtalk.Group{{
					ID: "group", Enabled: true, Access: "organization", Shared: true,
				}}}); err != nil {
					t.Fatal(err)
				}
			}
			snapshot := func() State {
				st, _ := a.store.Snapshot()
				return st
			}
			send := func(id, text string) Run {
				t.Helper()
				sender := "owner"
				if shared && id == "clarification" {
					sender = "member"
				}
				if err := s.Accept(s.Context, account, channeltest.Message(account, id, shared, sender, "org", text)); err != nil {
					t.Fatal(err)
				}
				st := snapshot()
				return st.Runs[len(st.Runs)-1]
			}
			report := func(outcome, summary, question string) func(context.Context, engineInput) (string, error) {
				return func(ctx context.Context, in engineInput) (string, error) {
					return in.Call(ctx, "report_work", json.RawMessage(marshal(object{"outcome": outcome, "summary": summary, "question": question})))
				}
			}
			makeWork := func(id, goal, outcome, summary, question string) WorkItem {
				router := send(id, goal)
				a.execute = func(ctx context.Context, in engineInput) (string, error) {
					_, err := in.Call(ctx, "start_work", json.RawMessage(marshal(object{"goal": goal, "input": "", "expected": "one result"})))
					return "", err
				}
				a.process(s.Context, router)
				st := snapshot()
				worker := st.Runs[len(st.Runs)-1]
				a.execute = report(outcome, summary, question)
				a.work(s.Context, worker)
				a.flushDeliveries()
				st = snapshot()
				return *st.WorkItem(worker.WorkItemID)
			}
			const link = "https://example.com/work/123"
			const partial = "Recipient located, delivery channel still unclear."
			const question = "Which group should I look in?"
			const outcome = "Sent the existing work item link privately."
			created := makeWork("create", "Create a work item", "result", "Created "+link, "")
			pending := makeWork("share", "Find the recipient and share the work item link", "needs_input", partial, question)
			if pending.Status != "waiting_input" {
				t.Fatalf("work did not ask a question: %+v", pending)
			}
			expectQuestion := func(st State, answer, resolution string) {
				t.Helper()
				for _, m := range st.Messages {
					if m.ID == pending.QuestionID && m.Question != nil && m.Question.Answer == answer && m.Question.Resolution == resolution {
						return
					}
				}
				t.Fatalf("question did not record answer %q and resolution %q", answer, resolution)
			}
			if scenario == "expired" {
				at := instant(pending.InputDeadline).Add(time.Second)
				if err := a.store.Update("fixture", "", "", func(st *State) error {
					dingtalkchannel.CollectReplies(st, time.Now())
					for i := range st.DingTalkOutbox {
						d := &st.DingTalkOutbox[i]
						if d.MessageID == pending.QuestionID {
							d.State = "failed"
						}
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				a.SuperviseWork(at)
				a.flushDeliveries()
				st := snapshot()
				expectQuestion(st, "[failed]", chat.QuestionExpired)
				dingtalkchannel.CollectReplies(&st, at)
				if len(st.Deliveries) != 1 || st.WorkItem(pending.ID).Status != "failed" ||
					slices.ContainsFunc(st.DingTalkOutbox, func(d dingtalk.Delivery) bool {
						return d.Text == partial || d.MessageID == pending.QuestionID && d.State != "revoked"
					}) {
					t.Fatal("expiry queued a result or allowed the expired question to be resent")
				}
				return
			}
			var completed WorkItem
			switch scenario {
			case "already handled":
				completed = makeWork("sent", "Send the existing work item link privately", "result", outcome, "")
			case "ambiguous":
				makeWork("another", "Find another person and share another link", "needs_input", partial, question)
			}
			text := testChinese["DingTalk private message clarification"]
			if scenario == "new topic" {
				text = "What day is it?"
			}
			router := send("clarification", text)
			a.execute = func(ctx context.Context, in engineInput) (string, error) {
				canResolve := slices.ContainsFunc(in.Tools, func(tool ToolSpec) bool { return tool.Name == dingtalkchannel.ResolveWorkQuestionTool })
				if shared {
					if canResolve || strings.Contains(in.Prompt, pending.QuestionID) {
						t.Fatal("work question leaked to another group member")
					}
					return "Please send the work item link.", nil
				}
				if !strings.Contains(in.Prompt, pending.QuestionID) || !strings.Contains(in.Prompt, link) ||
					!canResolve {
					t.Fatal("the Router did not receive the pending question and the confirmed link")
				}
				if scenario == "new topic" {
					return "Today is Wednesday.", nil
				}
				if scenario == "ambiguous" {
					return "Please quote the question you are answering.", nil
				}
				args := object{"question_id": pending.QuestionID, "work_id": created.ID}
				if scenario == "already handled" {
					args["already_done"] = true
					if _, err := in.Call(ctx, dingtalkchannel.ResolveWorkQuestionTool, json.RawMessage(marshal(args))); err == nil {
						t.Fatal("an earlier partial result cannot resolve the question")
					}
					args["work_id"] = completed.ID
				}
				_, err := in.Call(ctx, dingtalkchannel.ResolveWorkQuestionTool, json.RawMessage(marshal(args)))
				return "This Router text should not be published.", err
			}
			a.process(s.Context, router)
			st := snapshot()
			w := st.WorkItem(pending.ID)
			switch scenario {
			case "continue":
				expectQuestion(st, text, "")
				if _, err := a.ContinueWork(w.ID, WorkInput{RequestID: ID(), QuestionID: pending.QuestionID, Text: "Late desktop answer"}, false); err == nil {
					t.Fatal("desktop replaced a question already answered by DingTalk")
				}
				st = snapshot()
				expectQuestion(st, text, "")
				w = st.WorkItem(pending.ID)
				next := st.Run(w.ActiveRunID)
				if len(st.WorkItems) != 2 || len(w.RunIDs) != 2 || next.Status != "queued" ||
					!strings.Contains(next.Input, link) || !strings.Contains(next.Input, text) || next.DingTalkReceipt != router.DingTalkReceipt {
					t.Fatalf("the original work was not continued with the confirmed link: %+v", next)
				}
				a.execute = report("result", outcome, "")
				a.work(s.Context, *next)
				expectQuestion(snapshot(), text, chat.QuestionHandled)
			case "already handled":
				expectQuestion(st, "[completed]", chat.QuestionHandled)
				if len(st.WorkItems) != 3 || len(w.RunIDs) != 1 || w.Status != "completed" {
					t.Fatal("a confirmed later result did not close the old work in place")
				}
			default:
				expectQuestion(st, "", "")
				if w.Status != "waiting_input" {
					t.Fatal("unrelated or ambiguous input consumed the question")
				}
				return
			}
			send("clarification", text) // A retried callback must not continue the question again.
			a.SuperviseWork(instant(pending.InputDeadline).Add(time.Second))
			a.flushDeliveries()
			st = snapshot()
			dingtalkchannel.CollectReplies(&st, time.Now())
			replies, results, inbound := 0, 0, 0
			for _, m := range st.Messages {
				switch m.Text {
				case outcome:
					replies++
				case text:
					inbound++
				case partial, "This Router text should not be published.":
					t.Fatalf("published an extra reply: %s", m.Text)
				}
			}
			for _, d := range st.DingTalkOutbox {
				if d.Text == outcome {
					results++
				}
			}
			if replies != 1 || results != 1 || inbound != 1 {
				t.Fatalf("expected one input, one visible result and one outbound result, got %d/%d/%d", inbound, replies, results)
			}
		})
	}
}
