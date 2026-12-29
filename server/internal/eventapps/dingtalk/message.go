package dingtalk

import "encoding/json"

// Message contains only the readable parts of a flattened event. Account,
// routing and execution metadata stay on the host.
type Message struct {
	Sender    string   `json:"sender,omitempty"`
	Text      string   `json:"text,omitempty"`
	Quote     string   `json:"quote,omitempty"`
	Forwarded []string `json:"forwarded,omitempty"`
}

func (m Message) Size() int {
	n := len(m.Sender) + len(m.Text) + len(m.Quote)
	for _, text := range m.Forwarded {
		n += len(text)
	}
	return n
}

type messagePart struct {
	Sender  string
	Content string
}

func (p messagePart) text() string {
	if p.Sender != "" && p.Content != "" {
		return p.Sender + ": " + p.Content
	}
	return p.Content
}

func DisplayMessage(payload json.RawMessage) *Message {
	var raw struct {
		Type      string
		Title     string
		Sender    string
		Content   string
		Quote     messagePart   `json:"quoted_message"`
		Forwarded []messagePart `json:"forward_messages"`
	}
	if len(payload) == 0 {
		return nil
	}
	// Optional fields can have an unexpected shape. Keep the readable fields
	// even if an optional quote or sender could not be decoded.
	_ = json.Unmarshal(payload, &raw)
	switch raw.Type {
	case ApprovalCreated:
		return &Message{Text: raw.Title}
	case Direct, Mention:
		m := &Message{Sender: raw.Sender, Text: raw.Content, Quote: raw.Quote.text()}
		for _, part := range raw.Forwarded {
			if text := part.text(); text != "" {
				m.Forwarded = append(m.Forwarded, text)
			}
		}
		return m
	}
	return nil
}
