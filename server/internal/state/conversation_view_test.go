package state

import (
	"testing"

	"yobo/server/internal/bots"
	"yobo/server/internal/chat"
)

func TestConversationViewFollowsDelegatedWorkWithoutPublishingPrivateRuns(t *testing.T) {
	st := State{
		Bots:          []bots.Bot{{ID: "bot", Engine: "codex"}},
		Conversations: []chat.Conversation{{ID: "chat", BotID: "bot"}},
		Messages:      []chat.Message{{ID: "user", RunID: "router", ConversationID: "chat", Role: "user"}},
		Runs: []Run{
			{ID: "router", BotID: "bot", Engine: "qoder", ConversationID: "chat", Status: "waiting_dependency"},
			{ID: "worker", BotID: "peer", ParentID: "router", ConversationID: "chat", WorkItemID: "work", Status: "running"},
			{ID: "unrelated", BotID: "peer", ConversationID: "private", Status: "running"},
		},
	}
	view := func() ConversationView { return st.ConversationViews()["chat"] }
	v := view()
	if len(v.Progress) != 1 || v.ProgressRunID != "router" || v.Progress["router"].ChildWorking ||
		!v.EditBlocked || v.EditHarness != "qoder" || v.EditMessageID != "user" {
		t.Fatalf("incorrect owner view: %+v", v)
	}
	st.Runs[1].Status = "waiting_input"
	if view().Progress["router"].Status != "waiting_input" {
		t.Fatal("missing delegated question")
	}
	st.Approvals = []Approval{{RunID: "worker", Status: "deferred"}}
	if view().Progress["router"].Status != "waiting_approval" || view().StopVersion != v.StopVersion {
		t.Fatal("approval must take priority without changing stop targets")
	}
	st.Runs[1].Status = "cancelling"
	if view().Progress["router"].Status != "waiting_dependency" {
		t.Fatal("a stopping worker cannot accept approval")
	}
	st.Runs[0].Status = "completed"
	st.Runs[1].Status = "running"
	targets, err := st.StopTargets("chat", view().StopVersion)
	if err != nil || len(targets) != 1 || targets[0].ID != "worker" || !view().EditBlocked {
		t.Fatalf("dispatch lost the delegated work: %v, %v", targets, err)
	}
	st.Runs[1].Status = "completed"
	if v := view(); v.EditBlocked || v.StopVersion != "" || v.ProgressRunID != "" {
		t.Fatalf("unrelated private work affected the conversation: %+v", v)
	}
}

func TestConversationViewChoosesCurrentRouterBeforeWorkerAndQueue(t *testing.T) {
	st := State{
		Conversations: []chat.Conversation{{ID: "chat", BotID: "bot"}},
		Runs: []Run{
			{ID: "first", BotID: "bot", ConversationID: "chat", Status: "running"},
			{ID: "last", BotID: "bot", ConversationID: "chat", Status: "running"},
			{ID: "worker", BotID: "bot", ConversationID: "chat", Status: "running", ParentID: "first", Role: "worker"},
			{ID: "queue", BotID: "bot", ConversationID: "chat", Status: "queued"},
		},
		Messages: []chat.Message{{ID: "user", RunID: "first", Role: "user", ConversationID: "chat"}},
	}
	v := st.ConversationViews()["chat"]
	if v.ProgressRunID != "first" || !v.Progress["first"].ChildWorking || !v.Progress["worker"].Nested {
		t.Fatalf("missing current router and child: %+v", v)
	}
	st.Messages[0].RunID = "queue"
	if v := st.ConversationViews()["chat"]; v.ProgressRunID != "last" {
		t.Fatalf("queued turn hid running reply: %+v", v)
	}
}
