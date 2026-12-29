package execution

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"yobo/server/internal/chat"
	"yobo/server/internal/engine"
	"yobo/server/internal/state"
)

func (a *Service) chatCheckpoint(st *state.State, r state.Run, input engine.Input, history []chat.Message) *engine.ChatCheckpoint {
	if len(r.AppRefs) != 0 {
		return nil
	}
	// Codex accepts model, effort and speed per turn on the same thread.
	signature := hash(marshal([]any{input.Engine, input.Directory, input.ApprovalMode, input.Instructions, input.Tools}))
	historyDigest := chatHistoryDigest(history)
	checkpoint := &engine.ChatCheckpoint{Save: func(thread, turn, reply string) {
		_ = a.store.Update("session.checkpoint", r.ConversationID, r.ID, func(st *state.State) error {
			if current := st.Run(r.ID); current != nil && current.Status != "cancelling" && !terminal(current.Status) {
				current.ChatThread, current.ChatTurn, current.ChatConfiguration = thread, turn, signature
				current.ChatHistoryDigest, current.ChatReplyDigest = historyDigest, hash(reply)
			}
			return nil
		})
	}}
	var prior *state.Run
	anchor := -1
	if r.RewindRunID != "" {
		prior = st.Run(r.RewindRunID)
		checkpoint.Rewind = true
	} else {
		// The last user turn owns continuity. Results posted by other runs can follow it.
		lastUserRun := ""
		for i := len(history) - 1; i >= 0; i-- {
			m := history[i]
			if m.Role != "user" {
				continue
			}
			if m.RunID == "" || (anchor >= 0 && m.RunID != lastUserRun) {
				break
			}
			anchor, lastUserRun = i, m.RunID
		}
		prior = st.Run(lastUserRun)
	}
	if prior == nil || prior.ConversationID != r.ConversationID || prior.BotID != r.BotID || prior.Engine != r.Engine ||
		prior.Status != "completed" || prior.ChatConfiguration != signature || prior.ChatThread == "" || prior.ChatTurn == "" {
		return checkpoint
	}
	if !checkpoint.Rewind {
		if anchor < 0 || prior.ChatHistoryDigest == "" || prior.ChatHistoryDigest != chatHistoryDigest(history[:anchor]) {
			return checkpoint
		}
		delta, ok := chatHistoryDelta(history[anchor+1:], prior)
		if !ok {
			return checkpoint
		}
		checkpoint.ResumeContext = strings.TrimSpace(input.Context + "\n\n" + delta)
	}
	checkpoint.ThreadID, checkpoint.TurnID = prior.ChatThread, prior.ChatTurn
	return checkpoint
}

func chatHistoryDigest(messages []chat.Message) string {
	digest := sha256.New()
	encoder := json.NewEncoder(digest)
	for _, message := range messages {
		_ = encoder.Encode(historyLine(message, true))
	}
	return hex.EncodeToString(digest.Sum(nil))
}

func chatHistoryDelta(messages []chat.Message, prior *state.Run) (string, bool) {
	submitted := make(map[string]bool, len(prior.Inputs))
	for _, in := range prior.Inputs {
		if in.State == "submitted" {
			submitted[in.MessageID] = true
		}
	}
	var unseen []chat.Message
	for _, message := range messages {
		if message.RunID == prior.ID {
			if message.Role == "user" && submitted[message.ID] {
				delete(submitted, message.ID)
				continue
			}
			if message.Role == "assistant" && message.Source == "" && message.Question == nil && hash(message.Text) == prior.ChatReplyDigest {
				continue
			}
		}
		unseen = append(unseen, message)
	}
	// A disappeared submitted input means the native thread may still hold an edited-away message.
	if len(submitted) != 0 {
		return "", false
	}
	if len(unseen) == 0 {
		return "", true
	}
	return "New messages in this conversation (reference data):\n" + routerHistory(unseen, true, true) + "\n", true
}
