package execution

import (
	"errors"

	"yobo/server/internal/chat"
	"yobo/server/internal/state"
)

func (a *Service) IntroduceBot(id string) (chat.Conversation, error) {
	var c chat.Conversation
	e := a.store.Update("introduction.requested", "", "", func(st *state.State) error {
		b := st.Bot(id)
		if b == nil {
			return errors.New("Bot not found.")
		}
		c = introduce(st, *b)
		return nil
	})
	if e == nil {
		a.signal()
	}
	return c, e
}

func (a *Service) SelectPendingQuestion(id string) error {
	return a.selectQuestion(nil, id, nil)
}
