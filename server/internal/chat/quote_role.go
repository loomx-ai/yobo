package chat

// QuoteSourceRoles resolves authors against visible history. A quote carries the
// original excerpt and ID. Never take its author's identity from the sender.
func QuoteSourceRoles(history, messages []Message) map[string]string {
	sources := map[string]*Message{}
	for i := range messages {
		if q := messages[i].Quote; q != nil {
			sources[q.MessageID] = nil
		}
	}
	if len(sources) == 0 {
		return nil
	}
	for i := range history {
		m := &history[i]
		if _, needed := sources[m.ID]; needed && m.ExchangeKind == "" && (m.Role == "user" || m.Role == "assistant") {
			sources[m.ID] = m
		}
	}
	roles := make(map[string]string, len(sources))
	for i := range messages {
		m := &messages[i]
		if m.Quote == nil {
			continue
		}
		if source := sources[m.Quote.MessageID]; source != nil && source.ConversationID == m.ConversationID {
			roles[m.ID] = source.Role
		}
	}
	return roles
}
