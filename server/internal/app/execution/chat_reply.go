package execution

import (
	"slices"
	"strings"

	"yobo/server/internal/chat"
	"yobo/server/internal/state"
)

func recordChatMessage(st *state.State, r *state.Run, m chat.Message, position chat.StreamPosition) {
	m.Unread = m.Role == "assistant"
	if m.Unread && position.ID != "" {
		m.ID, m.Created = position.ID, position.Created
		st.Messages = slices.Insert(st.Messages, chat.ReplyInsertIndex(st.Messages, m.ConversationID, m.Created), m)
	} else {
		m.ID, m.Created = state.ID(), state.Now()
		st.Messages = append(st.Messages, m)
	}
	if m.Unread && r != nil && r.Role == "router" && r.DingTalkReceipt != "" {
		r.DingTalkReplyMessage = m.ID
	}
}

func (a *Service) commitChatMessage(id string, apply func(*state.State) error) error {
	return a.replies.Split(func(split func(runID string) (string, chat.StreamPosition)) error {
		return a.store.Update("message.accepted", id, "", func(st *state.State) error {
			count := len(st.Messages)
			if err := apply(st); err != nil || len(st.Messages) <= count {
				return err
			}
			for i := range st.Runs {
				run := &st.Runs[i]
				if run.ConversationID != id || terminal(run.Status) || run.Status == "cancelling" || run.Role == "worker" || run.Phase == "worker" {
					continue
				}
				if text, pos := split(run.ID); pos.ID != "" {
					recordChatMessage(st, run, chat.Message{ConversationID: id, RunID: run.ID, Role: "assistant", Text: text}, pos)
				}
			}
			return nil
		})
	})
}

func (a *Service) finishReply(r state.Run, phase, text string, runErr error) {
	a.commitReply(r, phase, text, runErr, false)
}

func (a *Service) commitReply(r state.Run, phase, text string, runErr error, direct bool) {
	// A follow-up can commit after the native turn closes its input channel.
	a.mu.Lock()
	defer a.mu.Unlock()
	reply, position := a.replies.Final(r.ID, text)
	err := a.store.Update("run.updated", r.ConversationID, r.ID, func(st *state.State) error {
		current := st.Run(r.ID)
		if current == nil || terminal(current.Status) {
			return nil
		}
		if current.Status == "cancelling" {
			setRunState(st, current, "cancelled", "stopped", "", nil)
		} else {
			if strings.TrimSpace(reply) != "" {
				if direct {
					st.MarkDirectReply(current.ID)
				}
				recordChatMessage(st, current, chat.Message{ConversationID: r.ConversationID, RunID: r.ID, Role: "assistant", Text: reply}, position)
			}
			setRunState(st, current, "completed", phase, text, runErr)
		}
		syncExchangeReplies(st)
		return nil
	})
	if err != nil {
		_ = a.status(r.ID, "failed", "persist", "", err)
	}
}

func (a *Service) progress(id, text string) {
	a.replies.Append(id, text, func() chat.StreamPosition { return chat.StreamPosition{ID: state.ID(), Created: state.Now()} })
}

func (a *Service) clearProgress(id string) {
	a.replies.Clear(id)
}
