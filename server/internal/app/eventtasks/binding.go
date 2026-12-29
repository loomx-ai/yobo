package eventtasks

import (
	dingevents "yobo/server/internal/eventapps/dingtalk"
	"yobo/server/internal/routines"
	"yobo/server/internal/state"
)

func (a *Scheduler) NeedsSetup(st *state.State, t *routines.EventTrigger) bool {
	if a == nil {
		return true
	}
	if t.Kind == routines.EventWorkerKind {
		return a.Workers[t.Profile].Routes[t.Workflow] == ""
	}
	if t.Kind == routines.EventDingTalkKind {
		return !dingevents.ValidProfile(t.Profile) || !st.Install(dingevents.AppID).Enabled
	}
	return t.Kind == routines.EventUnconfiguredKind || t.Supported() && a.Adapters[t.Kind] == nil
}
