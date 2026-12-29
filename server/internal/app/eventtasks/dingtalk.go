package eventtasks

import (
	"context"
	"errors"
	"slices"
	"time"

	dingevents "yobo/server/internal/eventapps/dingtalk"
	"yobo/server/internal/routines"
	"yobo/server/internal/state"
)

func (a *Scheduler) BindEventAccount(ctx context.Context, id, profile string, expectedVersion int) error {
	st, _ := a.store.ReadOnly()
	if err := checkDingTalkTask(&st, routine(&st, id), expectedVersion); err != nil {
		return err
	}
	if profile != "" {
		runtime, err := a.DingTalk.Status(ctx)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(runtime.Profiles, func(p dingevents.Profile) bool { return p.ID == profile }) {
			return errors.New("Choose a signed-in DingTalk account on this device.")
		}
	}
	err := a.store.Update("routine.changed", "", "", func(st *state.State) error {
		r := routine(st, id)
		if err := checkDingTalkTask(st, r, expectedVersion); err != nil {
			return err
		}
		a.bindDingTalkEventAccount(st, r, profile, time.Now())
		return nil
	})
	if err == nil {
		a.life.Wake()
	}
	return err
}

func (a *Scheduler) bindDingTalkEventAccount(st *state.State, r *routines.Routine, profile string, at time.Time) {
	if profile != "" && !st.Install(dingevents.AppID).Enabled {
		st.SetInstalled(dingevents.AppID, true)
	}
	t := *r.EventTrigger
	t.Profile = profile
	p := routines.SaveRoutineInput{Name: r.Name, Instructions: r.Instructions, EventTrigger: &t, Enabled: profile != "", Workdir: r.Workdir}
	if reason := routines.SaveEventDefinition(r, p, false, at); reason != "" {
		a.life.CancelUnstarted(st, r.ID, reason)
	}
	if profile != "" && routines.DingTalkSetupRequired(r.ListenerStatus) {
		r.EventGeneration++
		r.EventEnabledAt, r.ListenerStatus = stamp(at), "connecting"
	}
}

func dingTalkSetupPending(st *state.State, r routines.Routine) bool {
	return st.EnvironmentHold == "" && r.EventTrigger != nil && r.EventTrigger.Kind == routines.EventDingTalkKind &&
		r.EventTrigger.Supported() && !r.Deleted && r.EventTrigger.DeviceID == st.Sync.EnvironmentID &&
		st.Bot(r.BotID) != nil && !st.MigrationLocked(r.BotID) && r.Enabled &&
		(r.EventTrigger.Profile == "" || !st.Install(dingevents.AppID).Enabled || r.ListenerStatus == "offline" || routines.DingTalkSetupRequired(r.ListenerStatus))
}

// checkDingTalkEventSetup runs under eventMu. One host probe resolves the account for all waiting tasks.
func (a *Scheduler) checkDingTalkEventSetup(st *state.State, now time.Time) {
	if a.dingProbeRunning || now.Before(a.dingProbeAfter) || !slices.ContainsFunc(st.Routines, func(r routines.Routine) bool { return dingTalkSetupPending(st, r) }) {
		return
	}
	a.dingProbeRunning, a.dingProbeAfter = true, now.Add(10*time.Second)
	a.wg.Go(func() {
		defer func() {
			a.eventMu.Lock()
			a.dingProbeRunning = false
			a.eventMu.Unlock()
			a.life.Wake()
		}()
		runtime, err := a.DingTalk.Status(a.ctx)
		if a.ctx.Err() != nil || a.life.Suspended() {
			return
		}
		_ = a.store.Update("routine.listener", "", "", func(current *state.State) error {
			if a.life.Suspended() || a.ctx.Err() != nil {
				return nil
			}
			for i := range current.Routines {
				r := &current.Routines[i]
				if !dingTalkSetupPending(current, *r) {
					continue
				}
				profile, status := dingTalkEventAccount(runtime, r.EventTrigger.Profile, err)
				if profile != "" {
					if profile != r.EventTrigger.Profile || !current.Install(dingevents.AppID).Enabled || routines.DingTalkSetupRequired(r.ListenerStatus) {
						a.bindDingTalkEventAccount(current, r, profile, time.Now())
					}
				} else if r.ListenerStatus != status {
					r.ListenerStatus = status
				}
			}
			return nil
		})
	})
}

func dingTalkEventAccount(runtime dingevents.Runtime, bound string, err error) (string, string) {
	if err != nil {
		return "", "offline"
	}
	switch runtime.Status {
	case "missing":
		return "", routines.EventDingTalkInstall
	case "incompatible":
		return "", routines.EventDingTalkVersion
	}
	if bound != "" {
		if slices.ContainsFunc(runtime.Profiles, func(p dingevents.Profile) bool { return p.ID == bound }) {
			return bound, ""
		}
		return "", routines.EventDingTalkLogin
	}
	if len(runtime.Profiles) == 0 {
		return "", routines.EventDingTalkLogin
	}
	if profile := runtime.DefaultProfile(); profile != "" {
		return profile, ""
	}
	return "", routines.EventDingTalkAccount
}

func (a *Scheduler) RefreshDingTalk() {
	if a == nil {
		return
	}
	a.eventMu.Lock()
	a.dingProbeAfter = time.Time{}
	a.eventMu.Unlock()
	a.life.Wake()
}

func checkDingTalkTask(st *state.State, r *routines.Routine, expectedVersion int) error {
	if r == nil || r.Deleted || r.EventTrigger == nil || r.EventTrigger.Kind != routines.EventDingTalkKind ||
		!r.EventTrigger.Supported() || r.EventTrigger.DeviceID != st.Sync.EnvironmentID || st.MigrationLocked(r.BotID) {
		return errors.New("Manage this automatic task on its owning device.")
	}
	if r.StateVersion != expectedVersion {
		return &routines.VersionConflict{Current: *r}
	}
	return nil
}
