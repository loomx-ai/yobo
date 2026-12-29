package execution

import (
	"errors"

	"yobo/server/internal/state"
)

// Called under Service.mu inside the send transaction: validation failures leave
// history intact, and dispatch cannot start work between the check and rewind.
func (a *Service) rewindMessage(st *state.State, conversationID, messageID, currentEngine string) (string, error) {
	last := -1
	for i, m := range st.Messages {
		if m.ConversationID == conversationID && m.Role == "user" && m.ExchangeKind == "" {
			last = i
		}
	}
	if last < 0 || st.Messages[last].ID != messageID {
		return "", errors.New("Only the last user message can be edited. Refresh and try again.")
	}
	if st.Messages[last].Historical {
		return "", state.ErrMigrationLocked
	}
	rewind := st.Messages[last].RunID
	if err := st.Run(rewind).CheckEditHarness(currentEngine); err != nil {
		return "", err
	}
	// Delegated work can execute in another Bot's conversation.
	if st.EditBusy(func(id string) bool { return a.active[id] != nil })[conversationID] {
		return "", errors.New("Finish or stop current work before editing the last message.")
	}
	turn := map[string]bool{rewind: true}
	for changed := true; changed; {
		changed = false
		for _, r := range st.Runs {
			if r.ParentID != "" && turn[r.ParentID] && !turn[r.ID] {
				turn[r.ID], changed = true, true
			}
		}
	}
	// Execution records and files remain as evidence of effects already performed.
	messages := st.Messages[:last:last]
	for _, m := range st.Messages[last+1:] {
		// Deliveries from other work and standalone notices can arrive after
		// the user's last message. Only rewind replies owned by this turn.
		if m.ConversationID != conversationID || m.Reminder != nil || m.RunID == "" || !turn[m.RunID] {
			messages = append(messages, m)
		}
	}
	st.Messages = messages
	if c := st.MainConversation(st.Assistant.BotID); c != nil && c.ID == conversationID {
		st.InvalidateAssistantEvidence(messageID)
	}
	// A Run with accumulated input may have sent several visible user messages
	// to one native turn. Rebuild from the product history in that case.
	for _, m := range messages {
		if m.ConversationID == conversationID && m.Role == "user" && m.RunID == rewind {
			return "", nil
		}
	}
	return rewind, nil
}
