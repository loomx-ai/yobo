package botconfig

import (
	"context"
	"errors"
	"strings"

	"yobo/server/internal/bots"
	"yobo/server/internal/chat"
	"yobo/server/internal/engine"
	"yobo/server/internal/state"
)

type Commands struct {
	Store     *state.Store
	Engines   *engine.Host
	Introduce func(*state.State, bots.Bot) chat.Conversation
	Wake      func()
}

// SaveBot retains the full-document save used by creation and advanced editing.
// Execution choices are validated before taking the store lock; whether they
// may change is decided against the current Bot and Runs in the transaction.
func (a *Commands) SaveBot(_ context.Context, b bots.Bot) (bots.Bot, error) {
	if err := bots.ValidateAvatar(b.Avatar); err != nil {
		return bots.Bot{}, err
	}
	b.Name = strings.TrimSpace(b.Name)
	if err := bots.ValidateName(b.Name); err != nil {
		return bots.Bot{}, err
	}
	if len(b.Instructions) > 16000 {
		return bots.Bot{}, errors.New("Bot instructions are too long.")
	}
	if err := a.validateBotModel(&b, a.defaultModel(b), false); err != nil {
		return bots.Bot{}, err
	}
	if b.ID == "" {
		b.ID = state.ID()
	}
	err := a.Store.Update("bot.saved", "", "", func(st *state.State) error {
		if current := st.Bot(b.ID); current != nil {
			if b.ApprovalMode == "" {
				b.ApprovalMode = ApprovalMode(*current)
			}
			if err := checkBotModelChange(st, *current, b); err != nil {
				return err
			}
			b.GroupID, b.Pinned = current.GroupID, current.Pinned
			*current = b
		} else {
			if b.GroupID != "" && bots.GroupIndex(st.BotGroups, b.GroupID) < 0 {
				return errors.New("Group not found.")
			}
			if err := a.insertBot(st, &b); err != nil {
				return err
			}
		}
		st.Settings.DefaultEngine = b.Engine
		return nil
	})
	if err == nil {
		a.Wake()
	}
	return b, err
}

func (a *Commands) insertBot(st *state.State, b *bots.Bot) error {
	count := 0
	for _, bot := range st.Bots {
		if !st.HasRetiredConversation(bot.ID) {
			count++
		}
	}
	if count >= 30 {
		return errors.New("You can create up to 30 personal Bots.")
	}
	b.ApprovalMode = ApprovalMode(*b)
	st.Bots = append(st.Bots, *b)
	a.Introduce(st, *b)
	return nil
}

func (a *Commands) SetBotModel(_ context.Context, id string, input bots.SetModelInput) (bots.Bot, error) {
	return a.setBotModel(id, input, nil)
}

func (a *Commands) SetSyncedBotModel(_ context.Context, id string, input bots.SetModelInput, guard state.SyncTransaction) error {
	_, err := a.setBotModel(id, input, &guard)
	return err
}

func (a *Commands) setBotModel(id string, input bots.SetModelInput, guard *state.SyncTransaction) (bots.Bot, error) {
	selection := bots.Bot{Engine: input.Engine, Model: input.Model}
	if input.ReasoningEffort != nil {
		selection.ReasoningEffort = *input.ReasoningEffort
	}
	if input.ServiceTier != nil {
		selection.ServiceTier = *input.ServiceTier
	}
	if err := a.validateBotModel(&selection, a.defaultModel(selection), true); err != nil {
		return bots.Bot{}, err
	}
	var saved bots.Bot
	err := a.Store.Update("bot.model.saved", "", "", guard.Wrap(state.SyncReceipt{BotID: id}, func(st *state.State) error {
		current := st.Bot(id)
		if current == nil {
			return errors.New("Bot not found.")
		}
		if current.Engine != input.ExpectedEngine {
			return errors.New("The Agent has changed. Reopen the model picker.")
		}
		next := *current
		next.Engine, next.Model = selection.Engine, selection.Model
		next.ModelNeedsSelection = false
		next.ReasoningEffort, next.ServiceTier = selection.ReasoningEffort, selection.ServiceTier
		if current.Engine == next.Engine && current.Model == next.Model {
			if input.ReasoningEffort == nil {
				next.ReasoningEffort = current.ReasoningEffort
			}
			if input.ServiceTier == nil {
				next.ServiceTier = current.ServiceTier
			}
		}
		// The picker only changes defaults for new messages. Existing Runs and
		// their approval policies keep the snapshot taken at intake.
		*current, saved = next, next
		return nil
	}))
	return saved, err
}

// UpdateBotIdentity applies only the submitted identity fields. A caller's
// older snapshot must never overwrite a model selection or another profile edit.
func (a *Commands) UpdateBotIdentity(id string, input bots.UpdateBotIdentityInput) (bots.Bot, error) {
	return a.updateBotIdentity(id, input, nil)
}

func (a *Commands) UpdateSyncedBotIdentity(id string, input bots.UpdateBotIdentityInput, guard state.SyncTransaction) error {
	_, err := a.updateBotIdentity(id, input, &guard)
	return err
}

func (a *Commands) updateBotIdentity(id string, input bots.UpdateBotIdentityInput, guard *state.SyncTransaction) (bots.Bot, error) {
	if input.Name == nil && input.Color == nil && input.Avatar == nil {
		return bots.Bot{}, errors.New("Provide a Bot name, color or avatar to update.")
	}
	if input.Avatar != nil {
		if err := bots.ValidateAvatar(*input.Avatar); err != nil {
			return bots.Bot{}, err
		}
	}
	name := ""
	if input.Name != nil {
		name = strings.TrimSpace(*input.Name)
		if err := bots.ValidateName(name); err != nil {
			return bots.Bot{}, err
		}
	}
	var saved bots.Bot
	err := a.Store.Update("bot.saved", "", "", guard.Wrap(state.SyncReceipt{BotID: id}, func(st *state.State) error {
		current := st.Bot(id)
		if current == nil {
			return errors.New("Bot not found.")
		}
		if input.Name != nil {
			current.Name = name
		}
		if input.Color != nil {
			current.Color = *input.Color
		}
		if input.Avatar != nil {
			current.Avatar = *input.Avatar
		}
		saved = *current
		return nil
	}))
	return saved, err
}

func (a *Commands) UpdateBotInstructions(id, instructions string) (bots.Bot, error) {
	if len(instructions) > 16000 {
		return bots.Bot{}, errors.New("Bot instructions are too long.")
	}
	var saved bots.Bot
	err := a.Store.Update("bot.saved", "", "", func(st *state.State) error {
		current := st.Bot(id)
		if current == nil {
			return errors.New("Bot not found.")
		}
		current.Instructions = instructions
		saved = *current
		return nil
	})
	return saved, err
}

func (a *Commands) defaultModel(b bots.Bot) string {
	if strings.TrimSpace(b.Model) != "" || b.ReasoningEffort == "" && b.ServiceTier == "" {
		return ""
	}
	st, _ := a.Store.ReadOnly()
	return st.AgentDefaultModels[b.Engine]
}

func (a *Commands) validateBotModel(b *bots.Bot, defaultModel string, fromCatalog bool) error {
	if b.ApprovalMode != "" && !engine.ValidApprovalMode(b.ApprovalMode) {
		return errors.New("Invalid approval mode.")
	}
	b.Model = strings.TrimSpace(b.Model)
	if !engine.Supported(b.Engine) {
		return errors.New("Unsupported engine.")
	}
	if len(b.Model) > 200 || strings.ContainsAny(b.Model, "\r\n\x00") {
		return errors.New("The model ID is invalid or too long.")
	}
	if !fromCatalog && b.ReasoningEffort == "" && b.ServiceTier == "" {
		return nil
	}
	model := b.Model
	if model == "" {
		model = defaultModel
	}
	return a.Engines.ValidateModelSelection(b.Engine, model, b.ReasoningEffort, b.ServiceTier)
}

func checkBotModelChange(st *state.State, before, after bots.Bot) error {
	if before.Engine == after.Engine && before.Model == after.Model &&
		ApprovalMode(before) == ApprovalMode(after) &&
		before.ReasoningEffort == after.ReasoningEffort && before.ServiceTier == after.ServiceTier {
		return nil
	}
	for _, run := range st.Runs {
		if run.BotID == before.ID && !state.IsTerminal(run.Status) {
			return errors.New("The Bot is busy. Finish its current work before changing models.")
		}
	}
	return nil
}
