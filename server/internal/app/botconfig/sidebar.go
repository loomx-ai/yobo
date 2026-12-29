package botconfig

import (
	"errors"
	"slices"

	"yobo/server/internal/bots"
	"yobo/server/internal/connectors"
	"yobo/server/internal/state"
)

var (
	ErrBotNotFound        = errors.New("Bot not found.")
	ErrDeleteAssistant    = errors.New("The personal assistant cannot be deleted.")
	ErrDeleteBotWhileBusy = errors.New("The Bot is busy. Finish its current work before deleting it.")
)

func (a *Commands) UpdateBotSidebar(id string, input bots.BotSidebarInput) error {
	return a.updateBotSidebar(id, input, nil)
}

func (a *Commands) MoveSyncedBotToGroup(id, group string, unpin bool, guard state.SyncTransaction) error {
	input := bots.BotSidebarInput{GroupID: &group}
	if unpin {
		pinned := false
		input.Pinned = &pinned
	}
	return a.updateBotSidebar(id, input, &guard)
}

func (a *Commands) updateBotSidebar(id string, input bots.BotSidebarInput, guard *state.SyncTransaction) error {
	return a.Store.Update("bot.sidebar.saved", "", "", guard.Wrap(state.SyncReceipt{BotID: id}, func(st *state.State) error {
		return bots.UpdateSidebar(st.Bot(id), st.BotGroups, input)
	}))
}

func (a *Commands) CreateBotGroup(input bots.CreateBotGroupInput) (bots.BotGroup, error) {
	return a.createBotGroup(input, nil)
}

func (a *Commands) CreateSyncedBotGroup(input bots.CreateBotGroupInput, guard state.SyncTransaction) error {
	_, err := a.createBotGroup(input, &guard)
	return err
}

func (a *Commands) createBotGroup(input bots.CreateBotGroupInput, guard *state.SyncTransaction) (bots.BotGroup, error) {
	name, err := bots.GroupName(input.Name)
	if err != nil {
		return bots.BotGroup{}, err
	}
	g := bots.BotGroup{ID: state.ID(), Name: name}
	err = a.Store.Update("bot.group.created", "", "", guard.Wrap(state.SyncReceipt{BotID: input.BotID, GroupID: g.ID}, func(st *state.State) error {
		var err error
		st.BotGroups, err = bots.CreateGroup(st.BotGroups, st.UngroupedIndex, st.Bot(input.BotID), input, g)
		return err
	}))
	return g, err
}

func (a *Commands) UpdateBotGroup(id string, input bots.UpdateBotGroupInput) error {
	return a.updateBotGroup(id, input, nil)
}

func (a *Commands) RenameSyncedBotGroup(id, name string, guard state.SyncTransaction) error {
	return a.updateBotGroup(id, bots.UpdateBotGroupInput{Name: &name}, &guard)
}

func (a *Commands) updateBotGroup(id string, input bots.UpdateBotGroupInput, guard *state.SyncTransaction) error {
	return a.Store.Update("bot.group.saved", "", "", guard.Wrap(state.SyncReceipt{GroupID: id}, func(st *state.State) error {
		var err error
		st.BotGroups, st.UngroupedIndex, err = bots.UpdateGroup(st.BotGroups, st.UngroupedIndex, id, input)
		return err
	}))
}

func (a *Commands) DeleteBotGroup(id string) error {
	return a.Store.Update("bot.group.deleted", "", "", func(st *state.State) error {
		retired := map[int]string{}
		for i, b := range st.Bots {
			if st.MigrationLocked(b.ID) && b.GroupID == id {
				retired[i] = b.GroupID
			}
		}
		var err error
		st.BotGroups, err = bots.DeleteGroup(st.BotGroups, st.UngroupedIndex, st.Bots, id)
		for i, group := range retired {
			st.Bots[i].GroupID = group
		}
		return err
	})
}

func (a *Commands) DeleteBot(id string) error {
	return a.deleteBot(id, nil)
}

func (a *Commands) DeleteSyncedBot(id string, guard state.SyncTransaction) error {
	return a.deleteBot(id, &guard)
}

func (a *Commands) deleteBot(id string, guard *state.SyncTransaction) error {
	return a.Store.Update("bot.deleted", "", "", guard.Wrap(state.SyncReceipt{BotID: id, BotDeleted: true}, func(st *state.State) error {
		i := slices.IndexFunc(st.Bots, func(b bots.Bot) bool { return b.ID == id })
		if i < 0 {
			return ErrBotNotFound
		}
		if id == st.Assistant.BotID || st.Assistant.BotID == "" && i == 0 {
			return ErrDeleteAssistant
		}
		if st.MigrationLocked(id) {
			return state.ErrMigrationLocked
		}
		// A delegated Worker can outlive the originating Router. Its Bot
		// executes the work, but the sender still owns the conversation.
		ownsConversation := func(conversationID string) bool {
			c := st.Conversation(conversationID)
			return c != nil && c.BotID == id
		}
		for _, r := range st.Runs {
			if !state.IsTerminal(r.Status) && (r.BotID == id || r.TargetBotID == id || slices.Contains(r.TargetBotIDs, id) || ownsConversation(r.ConversationID)) {
				return ErrDeleteBotWhileBusy
			}
		}
		for _, w := range st.WorkItems {
			if !state.IsTerminal(w.Status) && (w.BotID == id || ownsConversation(w.ConversationID)) {
				return ErrDeleteBotWhileBusy
			}
		}
		for i := range st.Routines {
			r := &st.Routines[i]
			if r.BotID == id && !r.Deleted {
				r.Deleted, r.Enabled, r.NextAt = true, false, ""
				r.StateVersion++
			}
		}
		st.ConnectionGrants = slices.DeleteFunc(st.ConnectionGrants, func(g connectors.ConnectionGrant) bool { return g.BotID == id })
		// Keep historical records and user files; removing the identity prevents
		// future execution and preserves references in other Bots' conversations.
		st.Bots = slices.Delete(st.Bots, i, i+1)
		st.Sync.RemoveSharedBot(id)
		return nil
	}))
}
