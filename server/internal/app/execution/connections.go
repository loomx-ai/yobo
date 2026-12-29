package execution

import (
	"yobo/server/internal/app/connections"
	"yobo/server/internal/app/dingtalkchannel"
	"yobo/server/internal/secrets"
	"yobo/server/internal/state"
)

func newConnectorService(a *Service, vault *secrets.Vault) *connections.Service {
	return connections.New(a.ctx, a.store, vault, a.connectionConfig())
}

func (a *Service) connectionConfig() connections.Config {
	return connections.Config{
		Skills:          &a.skills,
		DingTalkEvents:  a.EventTasks.DingTalkApp(),
		DingTalkChanged: a.EventTasks.RefreshDingTalk,
		Workflows: connections.Workflows{
			CancelUnstarted: cancelUnstarted,
			CancelPending: func(selectRun func(*state.State) (string, error)) error {
				return a.cancelRun("", selectRun, nil)
			},
			Suspended:   a.HostHandover,
			Wake:        a.signal,
			RunAllowed:  dingtalkchannel.RunAllowed,
			Settle:      settleWork,
			Continue:    continueWorkState,
			Delivery:    newWorkDelivery,
			SyncReplies: syncExchangeReplies,
			File:        a.File,
			Publish:     a.publish,
		},
	}
}
