package eventtasks

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	dingevents "yobo/server/internal/eventapps/dingtalk"
	"yobo/server/internal/eventsource"
	"yobo/server/internal/routines"
	"yobo/server/internal/state"
)

type listenerKey struct{ Kind, Profile, Scope string }

type eventListener struct {
	types    []string
	members  map[string]int
	status   string
	cancel   context.CancelFunc
	draining bool
	attempts int
	nextTry  time.Time
	stopped  bool
}

func eventConfig(r routines.Routine) listenerKey {
	t := r.EventTrigger
	return listenerKey{Kind: t.Kind, Profile: t.Profile, Scope: t.Scope}
}

func canListen(st *state.State, r routines.Routine) bool {
	return st.EnvironmentHold == "" && r.EventTrigger != nil && r.EventTrigger.Supported() && r.Enabled && !r.Deleted &&
		(r.EventTrigger.Kind != routines.EventDingTalkKind || r.EventTrigger.Profile != "" && st.Install(dingevents.AppID).Enabled && !routines.DingTalkSetupRequired(r.ListenerStatus)) &&
		r.EventTrigger.DeviceID == st.Sync.EnvironmentID && !st.MigrationLocked(r.BotID) && st.Bot(r.BotID) != nil
}

func (a *Scheduler) TickEventTasks() {
	if a.ctx.Err() != nil {
		return
	}
	a.eventMu.Lock()
	defer a.eventMu.Unlock()
	st := a.store.BusinessView()
	suspended := a.life.Suspended() || a.store.SyncRecoveryPending()
	if !suspended {
		a.checkDingTalkEventSetup(&st, time.Now())
	}
	a.reconcileEventWorkers(&st, suspended)
	wanted := make(map[listenerKey]*eventListener)
	for _, r := range st.Routines {
		if !suspended && canListen(&st, r) && r.EventTrigger.Kind != routines.EventWorkerKind && !a.NeedsSetup(&st, r.EventTrigger) {
			cfg := eventConfig(r)
			if wanted[cfg] == nil {
				wanted[cfg] = &eventListener{members: make(map[string]int), status: "connecting"}
			}
			next := wanted[cfg]
			next.members[r.ID] = r.EventGeneration
			if f := r.EventTrigger.Filter; f != nil {
				next.types = append(next.types, f.Types...)
			}
		}
	}
	// Subscribe once per account, to the union of active tasks' event types.
	for _, next := range wanted {
		slices.Sort(next.types)
		next.types = slices.Compact(next.types)
	}
	for cfg, listener := range a.eventListeners {
		next := wanted[cfg]
		if next != nil && !listener.draining && slices.Equal(listener.types, next.types) && listener.retainsMember(next) {
			listener.members = next.members
			continue
		}
		if listener.cancel != nil {
			listener.draining = true
			listener.cancel()
		} else {
			delete(a.eventListeners, cfg)
		}
	}
	now := time.Now()
	for cfg, next := range wanted {
		listener := a.eventListeners[cfg]
		if listener == nil {
			listener = next
			a.eventListeners[cfg] = listener
		}
		if listener.draining || listener.stopped || listener.cancel != nil || now.Before(listener.nextTry) {
			continue
		}
		ctx, cancel := context.WithCancel(a.ctx)
		listener.cancel = cancel
		adapter := a.Adapters[cfg.Kind]
		a.wg.Go(func() { a.runEventListener(ctx, cfg, listener, adapter) })
	}
	statuses := make(map[string]string)
	for _, r := range st.Routines {
		if r.EventTrigger == nil || r.Deleted || !r.EventTrigger.Supported() || r.EventTrigger.Kind == routines.EventWorkerKind {
			continue
		}
		status := "offline"
		if r.EventTrigger.Kind == routines.EventDingTalkKind && r.Enabled &&
			(routines.DingTalkSetupRequired(r.ListenerStatus) || a.NeedsSetup(&st, r.EventTrigger)) {
			continue
		} else if !r.Enabled && r.EventTrigger.Kind == routines.EventDingTalkKind {
			status = ""
		} else if a.NeedsSetup(&st, r.EventTrigger) {
			status = routines.EventNeedsSetupStatus
		} else if !r.Enabled {
			status = ""
		} else if listener := a.eventListeners[eventConfig(r)]; canListen(&st, r) && listener != nil {
			status = listener.status
			if listener.draining {
				status = "connecting"
			}
		}
		if status != r.ListenerStatus {
			statuses[r.ID] = status
		}
	}
	if len(statuses) > 0 {
		_ = a.store.Update("routine.listener", "", "", func(current *state.State) error {
			for id, status := range statuses {
				r, prior := routine(current, id), routine(&st, id)
				if r != nil && r.EventTrigger != nil && r.EventGeneration == prior.EventGeneration && r.Enabled == prior.Enabled && r.ListenerStatus == prior.ListenerStatus && !r.Deleted && eventConfig(*r) == eventConfig(*prior) {
					r.ListenerStatus = status
				}
			}
			return nil
		})
	}
	if suspended || a.eventJobsRunning || st.EnvironmentHold != "" || !HasJobs(&st, now) {
		return
	}
	a.eventJobsRunning = true
	a.wg.Go(func() {
		defer func() {
			a.eventMu.Lock()
			a.eventJobsRunning = false
			a.eventMu.Unlock()
		}()
		a.processEventJobs(now)
	})
}

func (l *eventListener) retainsMember(next *eventListener) bool {
	for id, generation := range next.members {
		if current, found := l.members[id]; found && current == generation {
			return true
		}
	}
	return false
}

func (a *Scheduler) runEventListener(ctx context.Context, cfg listenerKey, listener *eventListener, adapter eventsource.Adapter) {
	subscription := eventsource.Config{Kind: cfg.Kind, Profile: cfg.Profile, Scope: cfg.Scope, Types: listener.types}
	err := adapter.Run(ctx, subscription, func(connected bool) {
		a.eventMu.Lock()
		if a.eventListeners[cfg] == listener && !listener.draining {
			listener.status = "offline"
			if connected {
				listener.status = "listening"
				listener.attempts = 0
			}
		}
		a.eventMu.Unlock()
		a.life.Wake()
	}, func(event eventsource.Event) error {
		a.eventMu.Lock()
		defer a.eventMu.Unlock()
		if ctx.Err() != nil || a.eventListeners[cfg] != listener || listener.draining || listener.status != "listening" {
			return nil
		}
		return a.acceptTaskEvent(cfg, listener.members, event)
	})
	a.eventMu.Lock()
	defer a.eventMu.Unlock()
	listener.cancel()
	listener.cancel = nil
	if listener.draining {
		delete(a.eventListeners, cfg)
	} else {
		listener.status = "offline"
		listener.attempts++
		delay := time.Duration(1<<min(listener.attempts, 5)) * time.Second
		var retry *eventsource.RetryError
		if errors.As(err, &retry) {
			listener.stopped = listener.attempts > retry.MaxAdditionalAttempts
			delay = max(delay, retry.Delay)
		}
		listener.nextTry = time.Now().Add(delay)
	}
	a.life.Wake()
}

func acceptsEventAt(r routines.Routine, event eventsource.Event) bool {
	return event.ID != "" && event.CreatedAt.After(instant(r.EventEnabledAt).Truncate(time.Millisecond)) &&
		event.CreatedAt.Before(time.Now().Add(2*time.Minute)) && (event.ObjectID != "" || strings.TrimSpace(event.Text) != "" || event.MessageID != "" && len(event.Payload) > 0)
}
