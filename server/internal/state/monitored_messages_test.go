package state

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"yobo/server/internal/bots"
	"yobo/server/internal/chat"
	"yobo/server/internal/routines"
)

func TestMonitoredMessagesScopeAndPaging(t *testing.T) {
	trigger := routines.EventTrigger{DeviceID: "host", Profile: "corp:me", Kind: routines.EventDingTalkKind}
	st := State{
		Sync:          SyncState{EnvironmentID: "host"},
		Bots:          []bots.Bot{{ID: "bot"}, {ID: "other"}},
		Conversations: []chat.Conversation{{ID: "main", BotID: "bot"}, {ID: "elsewhere", BotID: "other"}},
		Routines: []routines.Routine{
			{ID: "im", BotID: "bot", ConversationID: "main", EventTrigger: &trigger},
			{ID: "oa", BotID: "bot", ConversationID: "main", EventTrigger: &trigger},
			{ID: "deleted", BotID: "bot", ConversationID: "main", Deleted: true, EventTrigger: &trigger},
			{ID: "private", BotID: "other", ConversationID: "elsewhere", EventTrigger: &trigger},
		},
	}
	add := func(task, id, payload string) *routines.EventReceipt {
		e := &routines.EventReceipt{Trigger: trigger, Payload: json.RawMessage(payload), SourceID: "private-source", SenderID: "private-sender"}
		st.Occurrences = append(st.Occurrences, routines.RoutineOccurrence{ID: id, RoutineID: task, Event: e})
		return e
	}
	add("im", "old", "").MessageID = "legacy"
	for i := range 30 {
		add("im", fmt.Sprint(i), `{"type":"user_im_message_receive_o2o_all","content":"Hello","forward_messages":[{"sender":"A","content":"Hi","message_id":"private-id"}]}`).MessageID = fmt.Sprint(i)
	}
	add("oa", "latest", `{"type":"user_oa_approval_task_created","title":"Access request","task_id":"private-id","content":"private-content"}`)
	st.ReleaseEventPayload(&st.Occurrences[len(st.Occurrences)-1])
	add("private", "private-task", "")
	add("deleted", "private-deleted", "")
	add("im", "private-profile", "").Trigger.Profile = "corp:other"
	add("im", "private-host", "").Trigger.DeviceID = "other"
	add("im", "private-kind", "").Trigger.Kind = "query"
	first := st.MonitoredMessages("main", "", "")
	if len(first.Messages) != 30 || first.Before != "1" || first.Messages[0].ID != "latest" ||
		first.Messages[0].Kind != "approval" || first.Messages[0].Message.Text != "Access request" ||
		first.Messages[1].Message.Forwarded[0] != "A: Hi" {
		t.Fatalf("wrong first page: %+v", first)
	}
	if raw, err := json.Marshal(first); err != nil || strings.Contains(string(raw), "private") || strings.Contains(string(raw), "corp:") {
		t.Fatalf("unexpected fields in response: %s, %v", raw, err)
	}
	add("im", "new", "").MessageID = "just-arrived"
	older := st.MonitoredMessages("main", "", first.Before)
	if len(older.Messages) != 2 || older.Messages[0].ID != "0" || older.Messages[1].Message != nil || older.Before != "" {
		t.Fatalf("new event disturbed the cursor or missing content was invented: %+v", older)
	}
	if len(st.MonitoredMessages("main", "oa", "").Messages) != 1 || len(st.MonitoredMessages("main", "private", "").Messages) != 0 ||
		len(st.MonitoredMessages("main", "oa", first.Before).Messages) != 0 {
		t.Fatal("task selection or cursor crossed scope")
	}
}

func TestMonitoredMessageRetention(t *testing.T) {
	st := State{}
	for i := range 12 {
		payload := fmt.Sprintf(`{"type":"user_im_message_receive_at","content":"%s"}`, strings.Repeat("x", 100<<10))
		e := &routines.EventReceipt{Payload: json.RawMessage(payload), Trigger: routines.EventTrigger{Kind: routines.EventDingTalkKind}, BusinessKey: "keep"}
		st.Occurrences = append(st.Occurrences, routines.RoutineOccurrence{RoutineID: "task", Event: e})
		if i == 0 {
			st.Occurrences[i].RoutineID = "separate"
		}
	}
	for i := len(st.Occurrences) - 1; i >= 0; i-- {
		st.ReleaseEventPayload(&st.Occurrences[i])
	}
	for i, o := range st.Occurrences {
		if (o.Event.Message == nil) != (i == 1) || o.Event.BusinessKey != "keep" || o.Event.Payload != nil {
			t.Fatalf("wrong retention at position %d", i)
		}
	}
}
