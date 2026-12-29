package eventtasks

import (
	"time"

	"yobo/server/internal/eventsource"
	"yobo/server/internal/routines"
	"yobo/server/internal/state"
)

func WorkerBinding(r routines.Routine) eventsource.WorkerBinding {
	return eventsource.WorkerBinding{TaskID: r.ID, Generation: r.EventGeneration, EnabledAt: r.EventEnabledAt}
}

func (a *Scheduler) publishEventWorkers(st *state.State, suspended bool, now time.Time) map[string]eventsource.WorkerReport {
	if a == nil || len(a.Workers) == 0 {
		return nil
	}
	plans := make(map[string]map[string]eventsource.WorkerBinding)
	for _, r := range st.Routines {
		if suspended || !canListen(st, r) || r.EventTrigger.Kind != routines.EventWorkerKind || a.NeedsSetup(st, r.EventTrigger) {
			continue
		}
		id := r.EventTrigger.Profile
		if plans[id] == nil {
			plans[id] = make(map[string]eventsource.WorkerBinding)
		}
		plans[id][r.EventTrigger.Workflow] = WorkerBinding(r)
	}
	reports := make(map[string]eventsource.WorkerReport, len(a.Workers))
	for id, worker := range a.Workers {
		if worker.Publish(plans[id], now) == nil {
			reports[id] = worker.ReadReport(now)
		}
	}
	return reports
}

func (a *Scheduler) reconcileEventWorkers(st *state.State, suspended bool) {
	now := time.Now()
	reports := a.publishEventWorkers(st, suspended, now)
	if !suspended && st.EnvironmentHold == "" {
		a.consumeEventWorkerReceipts(now)
	}
	type workerState struct {
		status  string
		blocked bool
	}
	changed := make(map[string]workerState)
	for _, r := range st.Routines {
		t := r.EventTrigger
		if t == nil || t.Kind != routines.EventWorkerKind || r.Deleted || t.DeviceID != st.Sync.EnvironmentID {
			continue
		}
		var observed workerState
		switch {
		case a.NeedsSetup(st, t):
			observed.status = routines.EventNeedsSetupStatus
		case r.Enabled:
			observed.status = "offline"
			if report := reports[t.Profile]; !suspended && report.Version == 1 {
				observed.status = "connecting"
				if route := report.Routes[t.Workflow]; route.WorkerBinding == WorkerBinding(r) {
					observed.blocked = route.ActionBlocked
					switch report.Phase {
					case "listening", "offline":
						observed.status = report.Phase
					}
				}
			}
		}
		if observed.status != r.ListenerStatus || observed.blocked != r.EventActionBlocked {
			changed[r.ID] = observed
		}
	}
	if len(changed) == 0 {
		return
	}
	_ = a.store.Update("routine.listener", "", "", func(current *state.State) error {
		for id, observed := range changed {
			r, before := routine(current, id), routine(st, id)
			if r != nil && !r.Deleted && r.EventGeneration == before.EventGeneration && r.Enabled == before.Enabled {
				r.ListenerStatus, r.EventActionBlocked = observed.status, observed.blocked
			}
		}
		return nil
	})
}

func (a *Scheduler) RefreshWorkers() {
	if a == nil || len(a.Workers) == 0 {
		return
	}
	a.eventMu.Lock()
	defer a.eventMu.Unlock()
	st, _ := a.store.ReadOnly()
	a.reconcileEventWorkers(&st, a.life.Suspended() || a.store.SyncRecoveryPending())
}

func (a *Scheduler) WorkerChoices() map[string]map[string]string {
	if a == nil || len(a.Workers) == 0 {
		return nil
	}
	choices := make(map[string]map[string]string, len(a.Workers))
	for id, worker := range a.Workers {
		choices[id] = worker.Routes
	}
	return choices
}
