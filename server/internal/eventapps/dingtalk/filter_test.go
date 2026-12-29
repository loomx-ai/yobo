package dingtalk

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFilterUsesEventMetadataAndLiteralText(t *testing.T) {
	f := Filter{Types: []string{Direct, Mention}, SenderIDs: []string{"person"}, ConversationIDs: []string{"chat"}, ContainsAny: []string{"#release", "example.org"}}
	line := `{"type":"user_im_message_receive_at","event_id":"id","timestamp":1234,"sender_open_dingtalk_id":"person","conversation_id":"chat","message_id":"msg","content":"hello #release","subscribe_id":"local","forward_messages":[{"content":"original"}]}`
	e, ok := decodeEvent(line, "corp:me")
	if !ok || !f.Matches(e) || !e.Group || strings.Contains(string(e.Payload), "local") || !strings.Contains(string(e.Payload), "original") {
		t.Fatal("lost matching event or its forwarded content")
	}
	for _, change := range [][2]string{{"person", "somebody"}, {"chat", "elsewhere"}, {"hello #release", "any text"}, {"person", ""}} {
		event, ok := decodeEvent(strings.Replace(line, change[0], change[1], 1), "corp:me")
		if ok && f.Matches(event) {
			t.Fatal("unexpected match", change)
		}
	}
	for _, bad := range []string{
		`{}`, `{"types":["user_im_message_receive_at"]}`,
		`{"types":["unknown"],"senderOpenDingTalkIds":[],"conversationIds":[],"containsAny":[]}`,
		`{"types":["user_im_message_receive_at"],"senderOpenDingTalkIds":[""],"conversationIds":[],"containsAny":[]}`,
		`{"types":["user_oa_approval_task_created"],"senderOpenDingTalkIds":["person"],"conversationIds":[],"containsAny":[]}`,
	} {
		var filter Filter
		if json.Unmarshal([]byte(bad), &filter) != nil || filter.Valid() || filter.Matches(e) {
			t.Fatal("invalid filters must fail closed", bad)
		}
	}
}

func TestOATaskPreservesSourceFieldsWithoutLookingUpDetails(t *testing.T) {
	line := `{"type":"user_oa_approval_task_created","corp_id":"corp","event_id":"id","timestamp":1234,"process_instance_id":"instance","title":"A task","task_id":1234567890123456789}`
	f := Filter{Types: []string{ApprovalCreated}, SenderIDs: []string{}, ConversationIDs: []string{}, ContainsAny: []string{"task"}}
	e, ok := decodeEvent(line, "corp:me")
	if !ok || !f.Matches(e) || e.ObjectID != "instance" || !strings.Contains(string(e.Payload), "1234567890123456789") {
		t.Fatal("lost task identifiers or title")
	}
	if _, ok := decodeEvent(line, "different:me"); ok {
		t.Fatal("accepted another organization's task")
	}
}
