package execution

import (
	"errors"
	"log"

	"yobo/server/internal/state"
)

func terminal(status string) bool { return state.IsTerminal(status) }

func (a *Service) status(id, status, phase, result string, err error) error {
	return a.store.Update("run.updated", "", id, func(st *state.State) error {
		r := st.Run(id)
		if r == nil {
			return errors.New("Run not found.")
		}
		if terminal(r.Status) {
			return nil
		}
		if r.Status == "cancelling" && status != "interrupted" {
			// A preflight error or late result still acknowledges executor exit.
			// Discard its outcome, and settle the already requested cancellation.
			if !terminal(status) {
				return nil
			}
			status, phase, result, err = "cancelled", "stopped", "", nil
		}
		setRunState(st, r, status, phase, result, err)
		syncExchangeReplies(st)
		return nil
	})
}

func setRunState(st *state.State, r *state.Run, status, phase, result string, err error) {
	r.SetState(status, phase, result, err)
	syncWork(st, r)
}
func (a *Service) native(id, native string) {
	if e := a.store.Update("session.bound", "", id, func(st *state.State) error {
		r := st.Run(id)
		if r == nil || terminal(r.Status) {
			return nil
		}
		r.NativeIDs = append(r.NativeIDs, native)
		r.StartState = "acknowledged"
		return nil
	}); e != nil {
		log.Print(e)
	}
}

func (a *Service) Cancel(id string) error {
	return a.cancelRun(id, nil, nil)
}

func (a *Service) CancelSyncedRun(id string, tx state.SyncTransaction) error {
	return a.cancelRun(id, nil, &tx)
}

func (a *Service) StopConversation(id string, input state.StopConversationInput, tx *state.SyncTransaction) error {
	return a.cancelTargets("", tx, func(st *state.State) ([]*state.Run, state.SyncReceipt, error) {
		targets, err := st.StopTargets(id, input.Version)
		return targets, state.SyncReceipt{ConversationID: id}, err
	})
}

func (a *Service) cancelRun(id string, selectRun func(*state.State) (string, error), tx *state.SyncTransaction) error {
	return a.cancelTargets(id, tx, func(st *state.State) ([]*state.Run, state.SyncReceipt, error) {
		runID := id
		if selectRun != nil {
			selected, err := selectRun(st)
			if err != nil || selected == "" {
				return nil, state.SyncReceipt{}, err
			}
			runID = selected
		}
		root := st.Run(runID)
		if root == nil {
			return nil, state.SyncReceipt{}, errors.New("Run not found.")
		}
		rootID := root.ID
		if root.ParentID != "" && root.WorkItemID == "" {
			rootID = root.ParentID
		}
		var targets []*state.Run
		for i := range st.Runs {
			if v := &st.Runs[i]; v.ID == rootID || v.ParentID == rootID {
				targets = append(targets, v)
			}
		}
		return targets, state.SyncReceipt{RunID: id, ConversationID: root.ConversationID, BotID: root.BotID}, nil
	})
}

func (a *Service) cancelTargets(id string, tx *state.SyncTransaction, selectTargets func(*state.State) ([]*state.Run, state.SyncReceipt, error)) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	ids := []string{}
	e := a.store.Update("work.changed", "", id, func(st *state.State) error {
		if tx != nil {
			proceed, err := tx.Before(st)
			if err != nil || !proceed {
				return err
			}
		}
		targets, receipt, err := selectTargets(st)
		if err != nil || len(targets) == 0 {
			return err
		}
		for _, v := range targets {
			if w := st.WorkItem(v.WorkItemID); w != nil && w.Status == "waiting_input" {
				stopWorkState(st, w.ID, false)
				continue
			}
			if terminal(v.Status) || v.Status == "cancelling" {
				continue
			}
			ids = append(ids, v.ID)
			state := "cancelled"
			if a.active[v.ID] != nil {
				state = "cancelling"
			}
			setRunState(st, v, state, v.Phase, "", nil)
		}
		for i := range st.Approvals {
			p := &st.Approvals[i]
			for _, rid := range ids {
				if p.RunID == rid && (p.Status == "pending" || p.Status == "deferred") {
					p.Status = "expired"
				}
			}
		}
		syncExchangeReplies(st)
		if tx != nil {
			return tx.After(st, receipt)
		}
		return nil
	})
	if e == nil {
		for _, rid := range ids {
			if cancel := a.active[rid]; cancel != nil {
				cancel()
			}
		}
		a.signal()
	}
	return e
}
