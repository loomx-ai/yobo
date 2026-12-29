package execution

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"yobo/server/internal/chat"
	"yobo/server/internal/state"
)

func TestModelHistoryPagesStayBeforeTheCurrentMessage(t *testing.T) {
	var st state.State
	st.Messages = []chat.Message{
		{ID: "first", ConversationID: "ours", Role: "user", Text: "first goal"},
		{ID: "foreign", ConversationID: "other", Role: "user", Text: "private"},
		{ID: "middle", ConversationID: "ours", Role: "assistant", Text: strings.Repeat("\u4f8b\U0001f600", 9000) + "END"},
		{ID: "exchange", ConversationID: "ours", Role: "assistant", Text: "internal", ExchangeKind: "handoff"},
		{ID: "last", ConversationID: "ours", Role: "user", Source: "device", Text: "latest constraint"},
		{ID: "current", ConversationID: "ours", Role: "user", RunID: "running", Text: "current request"},
		{ID: "later", ConversationID: "ours", Role: "user", Text: "queued request"},
	}
	messages, workResults := priorConversationMessages(&st, state.Run{ID: "running", ConversationID: "ours"})
	if len(workResults) != 0 {
		t.Fatal("a new user message was treated as a work result")
	}
	prompt := routerHistory(messages, true, true)
	if len(prompt) > 24000 || !utf8.ValidString(prompt) || !strings.Contains(prompt, "first goal") ||
		!strings.Contains(prompt, "before=last") || !strings.Contains(prompt, "source=device") || strings.Contains(prompt, "END") {
		t.Fatal("inline history did not preserve its scope, size or paging reference")
	}
	for _, id := range []string{"foreign", "exchange", "current", "later"} {
		if _, err := readHistoryPage(messages, json.RawMessage(`{"messageId":"`+id+`"}`)); err == nil {
			t.Fatalf("out-of-scope history %q was readable", id)
		}
	}
	result, err := readHistoryPage(messages, json.RawMessage(`{"before":"last"}`))
	if err != nil {
		t.Fatal(err)
	}
	var page struct {
		Messages []struct {
			ID         string `json:"id"`
			Text       string `json:"text"`
			NextOffset int    `json:"nextOffset"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(result), &page); err != nil || len(page.Messages) != 2 || page.Messages[0].ID != "middle" || page.Messages[1].ID != "first" {
		t.Fatalf("history cursor returned the wrong messages: %v", err)
	}
	var reconstructed strings.Builder
	item := page.Messages[0]
	reconstructed.WriteString(item.Text)
	for item.NextOffset != 0 {
		result, err := readHistoryPage(messages, json.RawMessage(marshal(map[string]any{"messageId": "middle", "offset": item.NextOffset})))
		if err != nil {
			t.Fatal(err)
		}
		page.Messages = nil
		if err := json.Unmarshal([]byte(result), &page); err != nil || len(page.Messages) != 1 || !utf8.ValidString(page.Messages[0].Text) {
			t.Fatalf("invalid message continuation: %v", err)
		}
		item = page.Messages[0]
		reconstructed.WriteString(item.Text)
	}
	if reconstructed.String() != st.Messages[2].Text {
		t.Fatal("paged message did not reconstruct the exact visible text")
	}
}
