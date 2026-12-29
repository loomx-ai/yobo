package routines

import (
	"errors"
	"reflect"
	"strings"
	"time"

	"yobo/server/internal/workspace"
)

type VersionConflict struct{ Current Routine }

func (*VersionConflict) Error() string { return "The routine changed. Refresh before saving." }

func (p *SaveRoutineInput) NormalizeContent() error {
	p.Name = strings.TrimSpace(p.Name)
	p.Instructions = strings.TrimSpace(p.Instructions)
	if p.Name == "" || len(p.Name) > 200 || p.Instructions == "" || len(p.Instructions) > 16000 || len(p.ContextNote) > 16000 || len(p.InputRefs) > 10 {
		return errors.New("Provide a name, instructions, and at most 10 explicit input files.")
	}
	return nil
}

func (p SaveRoutineInput) Normalized() (SaveRoutineInput, error) {
	if err := p.NormalizeContent(); err != nil {
		return p, err
	}
	var err error
	if p.EventTrigger == nil {
		if p.Schedule, err = p.Schedule.Normalized(); err != nil {
			return p, err
		}
	} else {
		p.Schedule = RoutineSchedule{}
	}
	if p.Workdir, err = workspace.Directory(p.Workdir); err != nil {
		return p, err
	}
	if p.DeliveryPolicy == "" {
		p.DeliveryPolicy = "always"
	}
	if p.DeliveryPolicy != "always" && p.DeliveryPolicy != "on_change" {
		return p, errors.New("Unknown delivery policy.")
	}
	p.InputRefs = append([]string{}, p.InputRefs...)
	return p, nil
}

func SaveEventDefinition(r *Routine, p SaveRoutineInput, fresh bool, at time.Time) string {
	changed := !reflect.DeepEqual(r.EventTrigger, p.EventTrigger) || r.Instructions != p.Instructions || r.Workdir != p.Workdir
	transition := fresh || changed || r.Enabled != p.Enabled
	if transition {
		r.EventGeneration++
		r.ListenerStatus, r.EventEnabledAt = "", ""
		r.EventActionBlocked = false
		if p.Enabled {
			r.ListenerStatus, r.EventEnabledAt = "connecting", stamp(at)
		}
	}
	if !fresh && r.Name != p.Name {
		r.NameRevision = max(r.NameRevision, 1) + 1
	}
	r.EventTrigger, r.Name, r.Instructions = p.EventTrigger, p.Name, p.Instructions
	r.Enabled, r.Workdir, r.DeliveryPolicy = p.Enabled, p.Workdir, "always"
	r.StateVersion++
	r.Updated = stamp(at)
	if !fresh && changed {
		r.Revision++
		return "Definition replaced before execution started."
	}
	if transition && !p.Enabled {
		return "Routine paused before execution started."
	}
	return ""
}

func (c *Calendar) SaveDefinition(r *Routine, p SaveRoutineInput, fresh bool, at time.Time) (cancelUnstartedReason string, err error) {
	wasEnabled := r.Enabled
	if p.Enabled && r.HoldReason != "" && r.HoldReason != CalendarHold && !wasEnabled {
		return "", errors.New("Resolve the routine hold before resuming.")
	}
	scheduleChanged := !reflect.DeepEqual(r.Schedule, p.Schedule)
	definitionChanged := r.Instructions != p.Instructions || r.Workdir != p.Workdir ||
		!reflect.DeepEqual(r.InputRefs, p.InputRefs) || r.ContextNote != p.ContextNote ||
		r.IncludeLastResult != p.IncludeLastResult || r.DeliveryPolicy != p.DeliveryPolicy || scheduleChanged
	if !fresh && definitionChanged {
		r.Revision++
		cancelUnstartedReason = "Definition replaced before execution started."
	}
	if !fresh && scheduleChanged {
		r.ScheduleRevision++
	}
	if !fresh && r.Name != p.Name {
		r.NameRevision = max(r.NameRevision, 1) + 1
	}
	r.Name, r.Instructions, r.Schedule, r.Workdir = p.Name, p.Instructions, p.Schedule, p.Workdir
	r.InputRefs, r.ContextNote, r.IncludeLastResult, r.DeliveryPolicy = p.InputRefs, p.ContextNote, p.IncludeLastResult, p.DeliveryPolicy
	r.Enabled = p.Enabled
	r.StateVersion++
	r.Updated = stamp(at)
	if !r.Enabled {
		r.NextAt = ""
		if wasEnabled && cancelUnstartedReason == "" {
			cancelUnstartedReason = "Routine paused before execution started."
		}
	} else if fresh || scheduleChanged || !wasEnabled {
		after := at
		if !scheduleChanged {
			after = r.after(at)
		}
		c.SetNext(r, after)
	}
	return cancelUnstartedReason, nil
}

func FindReceipt(receipts []RoutineCommandReceipt, key, digest string) (*RoutineCommandResult, error) {
	if key == "" || len(key) > 200 {
		return nil, errors.New("A request ID of at most 200 characters is required.")
	}
	for _, r := range receipts {
		if r.RequestID == key {
			if r.Digest != digest {
				return nil, errors.New("The request ID was already used with different parameters.")
			}
			return &RoutineCommandResult{Routine: *r.Routine, WorkItemID: r.WorkItemID, Receipt: r.Text}, nil
		}
	}
	return nil, nil
}

func (out RoutineCommandResult) CommandReceipt(key, digest string) RoutineCommandReceipt {
	r := out.Routine
	return RoutineCommandReceipt{RequestID: key, Digest: digest, ResultID: r.ID, Revision: r.Revision, Routine: &r, WorkItemID: out.WorkItemID, Text: out.Receipt}
}
