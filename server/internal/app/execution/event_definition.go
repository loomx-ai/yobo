package execution

import (
	"errors"
	"strings"

	"yobo/server/internal/routines"
	"yobo/server/internal/state"
)

const eventTaskRemoteRestriction = "Managing event-triggered tasks requires the Bot's host or a Yobo desktop paired with it. The user can continue this same conversation there."

func eventTaskChatAllowed(st *state.State, r *state.Run) bool {
	if r == nil {
		return false
	}
	if !r.SyncedInput {
		return true
	}
	// A Run can include live inputs from several devices. Require a current
	// desktop group grant for every remote sender recorded by the host.
	found := false
	for _, receipt := range st.Sync.Receipts {
		if receipt.RunID != r.ID || receipt.OriginDeviceID == "" {
			continue
		}
		device, active := st.Sync.Device(receipt.OriginDeviceID)
		if !active || device.PeerGroup == "" || !device.Has(r.BotID, state.SyncApprove) {
			return false
		}
		found = true
	}
	return found
}

func (a *Service) authorizeEventDefinition(st *state.State, previous *routines.Routine, p *routines.SaveRoutineInput, origin string) error {
	current := st.Run(origin)
	if current == nil || st.Sync.EnvironmentID == "" {
		return errors.New("Save automatic tasks in this Bot's chat on the owning device.")
	}
	if !eventTaskChatAllowed(st, current) {
		return errors.New(eventTaskRemoteRestriction)
	}
	t := p.EventTrigger
	old := previous.EventTrigger
	t.DeviceID = st.Sync.EnvironmentID
	if old != nil && old.DeviceID != t.DeviceID {
		return errors.New("This automatic task belongs to another device.")
	}
	t.Condition = strings.TrimSpace(t.Condition)
	if len(t.Condition) > 2000 || (t.Kind == routines.EventUnconfiguredKind && t.Condition == "") {
		return errors.New("Describe when this automatic task should run in at most 2,000 bytes.")
	}
	if t.Kind == routines.EventUnconfiguredKind {
		t.Workflow, t.Scope, t.Filter = "", "", nil
	} else if t.Kind == routines.EventDingTalkKind && t.Workflow == routines.EventAgentWorkflow && !t.Filter.Valid() {
		return errors.New("Specify DingTalk event types and exact filters. Use empty lists only for unrestricted fields.")
	} else if !t.Supported() {
		return errors.New(routines.EventSourceUnavailable)
	} else {
		t.Scope = "local"
	}
	if t.Kind == routines.EventDingTalkKind {
		if old != nil && (old.Kind == t.Kind || old.Kind == routines.LegacyDingTalkPreview) {
			t.Profile = old.Profile
		}
	}
	if t.Kind == routines.EventWorkerKind {
		for _, r := range st.Routines {
			other := r.EventTrigger
			if r.ID != previous.ID && !r.Deleted && other != nil && other.Kind == t.Kind &&
				other.DeviceID == t.DeviceID && other.Profile == t.Profile && other.Workflow == t.Workflow {
				return errors.New("This event worker route is already assigned to an automatic task.")
			}
		}
	}
	return nil
}
