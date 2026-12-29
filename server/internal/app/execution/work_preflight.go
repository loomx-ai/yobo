package execution

import (
	"errors"
	"fmt"

	"yobo/server/internal/state"
	"yobo/server/internal/workspace"
)

func (a *Service) preflightWork(r state.Run) error {
	if r.Source != "routine" && r.Source != "handoff" && r.Source != eventWorkSource {
		return nil
	}
	if _, e := workspace.Directory(r.Workdir); e != nil {
		return e
	}
	if a.runtimes != nil {
		for _, info := range a.runtimes.Infos() {
			if info.Engine == r.Engine && (info.Status != "ready" || !info.Authenticated) {
				return fmt.Errorf("%s runtime or authentication is unavailable.", r.Engine)
			}
		}
	}
	if len(r.Files) == 0 {
		return nil
	}
	st, _ := a.store.Snapshot()
	for _, id := range r.Files {
		found := false
		for _, f := range st.Files {
			if f.ID == id {
				found = true
				if err := workspace.VerifyChecksum(f.LocalPath, f.Checksum); err != nil {
					return err
				}
			}
		}
		if !found {
			return errors.New("An explicit input reference is unavailable.")
		}
	}
	return nil
}
func (a *Service) holdWork(r state.Run, e error) {
	if r.Source == eventWorkSource {
		return
	}
	_ = a.store.Update("routine.changed", r.ConversationID, r.ID, func(st *state.State) error {
		w := st.WorkItem(r.WorkItemID)
		if w != nil {
			if v := routine(st, w.RoutineID); v != nil {
				v.HoldReason, v.RecheckDependencies = e.Error(), true
				v.StateVersion++
				routineNotice(st, *v, e.Error())
			}
		}
		return nil
	})
}
