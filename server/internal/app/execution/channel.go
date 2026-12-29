package execution

import (
	"yobo/server/internal/app/dingtalkchannel"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/secrets"
	"yobo/server/internal/state"
)

func (a *Service) newChannel(vault *secrets.Vault, client *dingtalk.Client) *dingtalkchannel.Service {
	hooks := dingtalkchannel.Execution{
		CommitInput:  a.commitChannelInput,
		AppendInput:  appendRunInput,
		ApprovalMode: botApprovalMode,
		CanAppendInput: func(r *state.Run, botID, conversationID, dir string) bool {
			return len(r.Inputs) < maxRunInputs && a.canAppendChatInput(r, botID, conversationID, dir)
		},
		ContinueWork:     continueWorkState,
		SettleWork:       settleWorkState,
		SetState:         setRunState,
		Status:           a.status,
		PresentQuestions: presentQuestions,
		Wake:             a.signal,
		ReplyText:        a.replies.Text,
	}
	if a.runtimes != nil {
		hooks.RuntimePath = a.runtimes.Path
	}
	return dingtalkchannel.New(a.ctx, a.store, a.dataDir, vault, client, hooks)
}

// Sealing a native turn takes the same lock. Keep the receipt commit and delivery
// to the live inbox ordered with that seal.
func (a *Service) commitChannelInput(event, conversationID, runID string, apply func(*state.State) (string, error)) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	var liveRun string
	err := a.store.Update(event, conversationID, runID, func(st *state.State) error {
		var err error
		liveRun, err = apply(st)
		return err
	})
	if err != nil {
		return err
	}
	if liveRun != "" {
		a.pumpRunInputs(liveRun)
	}
	a.signal()
	return nil
}
