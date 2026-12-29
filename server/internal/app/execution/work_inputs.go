package execution

import (
	"time"

	"yobo/server/internal/app/botconfig"
	"yobo/server/internal/chat"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
)

// A retained Run proves what happened, not that its Bot can execute again.
// Delegated work needs both the executing Bot and the originating conversation.
func checkAttemptOwner(st *state.State, previous *state.Run) error {
	c := st.Conversation(previous.ConversationID)
	if previous.Historical || st.MigrationLocked(previous.BotID) || c != nil && st.MigrationLocked(c.BotID) {
		return state.ErrMigrationLocked
	}
	if st.Bot(previous.BotID) == nil || c == nil || st.Bot(c.BotID) == nil {
		return botconfig.ErrBotNotFound
	}
	return nil
}

func queueWorkInstruction(st *state.State, w *work.WorkItem, p work.Input, digest string) error {
	if err := w.QueueInstruction(p.RequestID, digest, chat.WithQuote(p.Text, p.Quote), state.Now()); err != nil {
		return err
	}
	st.Messages = append(st.Messages, chat.Message{ID: state.ID(), ConversationID: w.ConversationID, RunID: w.ActiveRunID, Role: "user", Text: p.Text, Source: "work_input", Created: state.Now(), Quote: p.Quote})
	return nil
}

// The old call has ended before this transaction creates a successor. The
// successor uses its saved configuration and a new native session, never replay.
func continueWorkState(st *state.State, w *work.WorkItem, previous state.Run, requestID, digest, text string) state.Run {
	return st.ContinueWork(w, previous, requestID, digest, text, time.Now())
}
