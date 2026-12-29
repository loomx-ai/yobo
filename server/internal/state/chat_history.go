package state

import "yobo/server/internal/chat"

// A routine command commits before the Bot finishes replying. Show its receipt
// only if the turn ended without a reply, including for previously saved chats.
func (st *State) ChatMessages() []chat.Message {
	showReceipt := map[string]bool{}
	for _, m := range st.Messages {
		if m.Source == "routine_receipt" && m.RunID != "" {
			showReceipt[m.RunID] = true
		}
	}
	if len(showReceipt) == 0 {
		return st.Messages
	}
	for _, r := range st.Runs {
		if !IsTerminal(r.Status) {
			delete(showReceipt, r.ID)
		}
	}
	for _, m := range st.Messages {
		if m.Role == "assistant" && m.Source == "" && m.ExchangeKind == "" && m.Question == nil && m.Text != "" {
			delete(showReceipt, m.RunID)
		}
	}
	out := make([]chat.Message, 0, len(st.Messages))
	for _, m := range st.Messages {
		if m.Source != "routine_receipt" || m.RunID == "" || showReceipt[m.RunID] {
			out = append(out, m)
		}
	}
	return out
}
