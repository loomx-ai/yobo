package state

import (
	"yobo/server/internal/bots"
	"yobo/server/internal/chat"
	"yobo/server/internal/work"
)

func (st *State) Bot(id string) *bots.Bot {
	for i := range st.Bots {
		if st.Bots[i].ID == id {
			return &st.Bots[i]
		}
	}
	return nil
}

func (st *State) EnsureBotConversation(botID string) *chat.Conversation {
	if c := st.MainConversation(botID); c != nil {
		return c
	}
	st.Conversations = append(st.Conversations, chat.Conversation{ID: ID(), BotID: botID, Workdir: st.Settings.Workdir, Created: Now()})
	return &st.Conversations[len(st.Conversations)-1]
}

func (st *State) MainConversation(botID string) *chat.Conversation {
	for i := range st.Conversations {
		if st.Conversations[i].BotID == botID && st.Conversations[i].Source == "" {
			return &st.Conversations[i]
		}
	}
	return nil
}

func (st *State) Message(id string) *chat.Message {
	for i := range st.Messages {
		if st.Messages[i].ID == id {
			return &st.Messages[i]
		}
	}
	return nil
}

func (st *State) WorkItem(id string) *work.WorkItem {
	for i := range st.WorkItems {
		if st.WorkItems[i].ID == id {
			return &st.WorkItems[i]
		}
	}
	return nil
}

func (st *State) Conversation(id string) *chat.Conversation {
	for i := range st.Conversations {
		if st.Conversations[i].ID == id {
			return &st.Conversations[i]
		}
	}
	return nil
}
