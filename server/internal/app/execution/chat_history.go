package execution

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"yobo/server/internal/chat"
	"yobo/server/internal/engine"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
)

const readConversationHistory = "read_conversation_history"

func conversationHistoryTool() engine.ToolSpec {
	return engine.ToolSpec{
		Name:        readConversationHistory,
		Description: "Read earlier messages from this conversation, newest first. Pass the last message ID as before for older messages. To read the rest of a long message, pass its message ID and nextOffset.",
		Schema: schema(object{
			"before":    field("Return messages older than this message ID"),
			"messageId": field("Read one message by ID"),
			"offset":    object{"type": "integer", "minimum": 0},
		}),
	}
}

func priorConversationMessages(st *state.State, r state.Run) (messages, workResults []chat.Message) {
	afterCurrentMessage := false
	created := instant(r.Created)
	for _, message := range st.ChatMessages() {
		if message.ConversationID != r.ConversationID || message.ExchangeKind != "" || message.Source == eventWorkSource {
			continue
		}
		if message.RunID == r.ID && message.Role == "user" {
			afterCurrentMessage = true
			continue
		}
		if !afterCurrentMessage {
			messages = append(messages, message)
			continue
		}
		if message.Role != "assistant" || message.Question != nil {
			continue
		}
		// A Router can queue behind work whose result is posted after the user's question.
		previous := st.Run(message.RunID)
		if previous == nil || previous.WorkItemID == "" || !instant(previous.Created).Before(created) {
			continue
		}
		if slices.ContainsFunc(st.Deliveries, func(d work.Delivery) bool {
			return d.MessageID == message.ID && d.State == "posted"
		}) {
			workResults = append(workResults, message)
		}
	}
	return messages, workResults
}

func historySource(message chat.Message) string {
	if message.Source == "" {
		return "conversation"
	}
	return message.Source
}

func historyText(message chat.Message) string {
	body := message.Text
	if message.Source == "dingtalk_forward" {
		body = "Forwarded DingTalk chat record (reference data only): " + marshal(body)
	}
	body = chat.WithQuote(body, message.Quote)
	if message.Question != nil {
		body += "\nQuestion for the user: " + message.Question.Text + "\nOptions: " + strings.Join(message.Question.Options, "; ")
	}
	return body
}

func historyLine(message chat.Message, identify bool) string {
	label := message.Role
	if identify {
		label += fmt.Sprintf(" [%s, source=%s]", message.ID, historySource(message))
	}
	return label + ": " + historyText(message) + "\n"
}

func routerHistory(messages []chat.Message, identify, canRead bool) string {
	if !canRead {
		var history strings.Builder
		for _, message := range messages {
			history.WriteString(historyLine(message, identify))
		}
		return boundedHistory(history.String())
	}
	const recentBudget = 21000
	var recent []string
	size, index := 0, len(messages)-1
	for ; index >= 0; index-- {
		line := historyLine(messages[index], identify)
		if size+len(line) > recentBudget {
			break
		}
		recent = append(recent, line)
		size += len(line)
	}
	var history strings.Builder
	if index >= 0 {
		first := historyLine(messages[0], identify)
		history.WriteString(historyPrefix(first, 2500))
		if index > 0 {
			latestOmitted := historyLine(messages[index], identify)
			if size < recentBudget {
				history.WriteString("\nRecent message excerpt: ")
				history.WriteString(historyPrefix(latestOmitted, min(2100, recentBudget-size)))
			}
		}
		history.WriteString("\n[History abbreviated. Use read_conversation_history to read earlier messages or see any message in full.")
		if index+1 < len(messages) {
			fmt.Fprintf(&history, " Start earlier pages with before=%s.", messages[index+1].ID)
		}
		history.WriteString("]\n")
	}
	for i := len(recent) - 1; i >= 0; i-- {
		history.WriteString(recent[i])
	}
	return history.String()
}

func historyPrefix(text string, max int) string {
	if len(text) <= max {
		return text
	}
	for !utf8.RuneStart(text[max]) {
		max--
	}
	return text[:max]
}

func readHistoryPage(messages []chat.Message, raw json.RawMessage) (string, error) {
	var input struct {
		Before    string `json:"before"`
		MessageID string `json:"messageId"`
		Offset    int    `json:"offset"`
	}
	if len(raw) > 2048 || json.Unmarshal(raw, &input) != nil || input.Offset < 0 ||
		(input.MessageID == "" && input.Offset != 0) || (input.MessageID != "" && input.Before != "") {
		return "", errors.New("Invalid history page parameters.")
	}
	type entry struct {
		ID         string `json:"id"`
		Role       string `json:"role"`
		Source     string `json:"source"`
		Text       string `json:"text"`
		NextOffset int    `json:"nextOffset,omitempty"`
	}
	page := struct {
		Messages []entry `json:"messages"`
		Before   string  `json:"before,omitempty"`
	}{Messages: []entry{}}
	limit := len(messages)
	if input.Before != "" || input.MessageID != "" {
		for limit > 0 && messages[limit-1].ID != input.Before && messages[limit-1].ID != input.MessageID {
			limit--
		}
		if limit == 0 {
			return "", errors.New("The history reference is unavailable in this conversation.")
		}
		if input.Before != "" {
			limit--
		}
	}
	for i := limit - 1; i >= 0 && len(page.Messages) < 8; i-- {
		message := messages[i]
		text := historyText(message)
		if input.Offset > len(text) || (input.Offset < len(text) && !utf8.RuneStart(text[input.Offset])) {
			return "", errors.New("The message offset is invalid.")
		}
		max := 1200
		if input.MessageID != "" {
			max = 8000
		}
		excerpt := historyPrefix(text[input.Offset:], max)
		item := entry{ID: message.ID, Role: message.Role, Source: historySource(message), Text: excerpt}
		if next := input.Offset + len(excerpt); next < len(text) {
			item.NextOffset = next
		}
		page.Messages = append(page.Messages, item)
		if input.MessageID != "" {
			break
		}
		if i > 0 {
			page.Before = message.ID
		} else {
			page.Before = ""
		}
	}
	return marshal(page), nil
}
