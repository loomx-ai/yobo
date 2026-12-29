package botconfig

import (
	"context"
	"errors"
	"strings"

	"yobo/server/internal/bots"
	"yobo/server/internal/engine"
	"yobo/server/internal/state"
)

type SyncPatch struct {
	Engine       *string `json:"engine,omitempty"`
	Model        *string `json:"model,omitempty"`
	Instructions *string `json:"instructions,omitempty"`
	ApprovalMode *string `json:"approvalMode,omitempty"`
}

func (a *Commands) PatchSyncedBot(_ context.Context, id string, p SyncPatch, guard state.SyncTransaction) error {
	return a.Store.Update("bot.saved", "", "", guard.Wrap(state.SyncReceipt{BotID: id}, func(st *state.State) error {
		current := st.Bot(id)
		if current == nil {
			return state.ErrSyncForbidden
		}
		next := *current
		if p.Engine != nil {
			next.Engine = *p.Engine
			if current.Engine != next.Engine {
				next.Model, next.ReasoningEffort, next.ServiceTier = "", "", ""
			}
		}
		if p.Model != nil {
			if next.Model != *p.Model {
				next.ReasoningEffort, next.ServiceTier = "", ""
			}
			next.Model = *p.Model
		}
		if p.Instructions != nil {
			if len(*p.Instructions) > 16000 {
				return errors.New("Bot instructions are too long.")
			}
			next.Instructions = *p.Instructions
		}
		if p.ApprovalMode != nil {
			if !engine.ValidApprovalMode(*p.ApprovalMode) || !engine.SupportsApprovalModes(next.Engine) {
				return errors.New("Invalid approval mode.")
			}
			next.ApprovalMode = *p.ApprovalMode
		}
		if p.Engine != nil || p.Model != nil {
			if err := a.validateBotModel(&next, st.AgentDefaultModels[next.Engine], false); err != nil {
				return err
			}
			next.ModelNeedsSelection = false
		}
		if err := checkBotModelChange(st, *current, next); err != nil {
			return err
		}
		*current = next
		return nil
	}))
}

type SyncCreate struct {
	Name   string `json:"name"`
	Engine string `json:"engine,omitempty"`
	Color  string `json:"color,omitempty"`
	Avatar string `json:"avatar,omitempty"`
}

func (a *Commands) CreateSyncedBot(input SyncCreate, peer bool, guard state.SyncTransaction) error {
	if err := bots.ValidateAvatar(input.Avatar); err != nil {
		return err
	}
	input.Name = strings.TrimSpace(input.Name)
	if err := bots.ValidateName(input.Name); err != nil {
		return err
	}
	id := state.ID()
	err := a.Store.Update("bot.saved", "", "", guard.Wrap(state.SyncReceipt{BotID: id}, func(st *state.State) error {
		b := bots.Bot{ID: id, Name: input.Name, Engine: input.Engine, Color: input.Color, Avatar: input.Avatar}
		if peer && st.AgentDefaultModels[b.Engine] == "" {
			for i := len(st.Bots) - 1; i >= 0; i-- {
				preferred := st.Bots[i]
				if preferred.Engine == b.Engine {
					b.Model, b.ReasoningEffort, b.ServiceTier = preferred.Model, preferred.ReasoningEffort, preferred.ServiceTier
					break
				}
			}
		} else if !peer {
			b.Engine, b.Color = st.Settings.DefaultEngine, "purple"
			if b.Engine == "" {
				b.Engine = "codex"
			}
		}
		if err := a.insertBot(st, &b); err != nil {
			return err
		}
		if peer {
			st.Settings.DefaultEngine = b.Engine
		} else {
			st.Sync.SharedBots = append(st.Sync.SharedBots, id)
		}
		return nil
	}))
	if err == nil {
		a.Wake()
	}
	return err
}
