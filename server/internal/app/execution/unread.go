package execution

import (
	"yobo/server/internal/chat"
	"yobo/server/internal/state"
)

func (a *Service) MarkMessagesRead(id string, input chat.MarkMessagesReadInput) error {
	return a.store.MarkRead(id, input.MessageIDs, nil)
}

func (a *Service) MarkSyncedMessagesRead(id string, input chat.MarkMessagesReadInput, tx state.SyncTransaction) error {
	return a.store.MarkRead(id, input.MessageIDs, &tx)
}
