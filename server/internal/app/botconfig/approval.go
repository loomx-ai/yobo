package botconfig

import (
	"errors"
	"yobo/server/internal/bots"
	"yobo/server/internal/engine"
	"yobo/server/internal/state"
)

func ApprovalMode(b bots.Bot) string {
	if !engine.SupportsApprovalModes(b.Engine) {
		return ""
	}
	if b.ApprovalMode == "" {
		return "ask"
	}
	return b.ApprovalMode
}

func (a *Commands) SetBotApprovalMode(id string, p bots.SetApprovalModeInput) (saved bots.Bot, err error) {
	if !engine.ValidApprovalMode(p.ApprovalMode) {
		return bots.Bot{}, errors.New("Invalid approval mode.")
	}
	err = a.Store.Update("bot.approval.saved", "", "", func(st *state.State) error {
		b := st.Bot(id)
		if b == nil {
			return errors.New("Bot not found.")
		}
		if !engine.SupportsApprovalModes(b.Engine) {
			return errors.New("This engine does not support the selected approval mode.")
		}
		next := *b
		next.ApprovalMode = p.ApprovalMode
		if err := checkBotModelChange(st, *b, next); err != nil {
			return err
		}
		*b, saved = next, next
		return nil
	})
	return saved, err
}
