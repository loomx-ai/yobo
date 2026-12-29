package routines

import (
	"fmt"
	"time"
)

func ScheduleOccurrenceKey(identity string, revision int, scheduledFor string) string {
	return fmt.Sprintf("%s:%d:%s", identity, revision, scheduledFor)
}

func (r Routine) after(now time.Time) time.Time {
	if consumed := instant(r.ConsumedThrough); consumed.After(now) {
		return consumed
	}
	return now
}

func (r Routine) Due(now time.Time) bool {
	at := instant(r.NextAt)
	return r.EventTrigger == nil && r.Enabled && !r.Deleted && !at.IsZero() && !at.After(now)
}

func (c *Calendar) HasRecoveredDate(r Routine, now time.Time) bool {
	return r.EventTrigger == nil && r.Enabled && !r.Deleted && r.HoldReason == CalendarHold && !r.Schedule.next(r.after(now), c).IsZero()
}

func (c *Calendar) RestoreMissingDate(r *Routine, now time.Time) {
	if r.NextAt == "" && c.HasRecoveredDate(*r, now) {
		c.SetNext(r, r.after(now))
		r.StateVersion++
		r.Updated = stamp(now)
	}
}

func (c *Calendar) SetNext(r *Routine, after time.Time) {
	r.NextAt = stamp(r.Schedule.next(after, c))
	if r.HoldReason == CalendarHold {
		r.HoldReason = ""
	}
	if r.Schedule.WorkdaysOnly && r.NextAt == "" && r.HoldReason == "" {
		r.HoldReason = CalendarHold
	}
}

// RefreshFuture leaves any due date for the normal catch-up path.
func (c *Calendar) RefreshFuture(r *Routine, now time.Time) bool {
	if !r.Enabled || r.Deleted || !r.Schedule.WorkdaysOnly || r.Schedule.HolidayRegion != "CN" ||
		(r.NextAt != "" && !instant(r.NextAt).After(now)) || (r.HoldReason != "" && r.HoldReason != CalendarHold) {
		return false
	}
	after := r.after(now)
	if r.NextAt == stamp(r.Schedule.next(after, c)) {
		return false
	}
	c.SetNext(r, after)
	r.StateVersion++
	r.Updated = stamp(now)
	return true
}

// ConsumeDue advances the consumed cursor. The caller records the disposition
// and sets the next date together with any work it creates.
func (c *Calendar) ConsumeDue(r *Routine, now time.Time) (RoutineOccurrence, bool) {
	first := instant(r.NextAt)
	latest := r.Schedule.latest(first, now, c)
	r.StateVersion++
	r.Updated = stamp(now)
	if latest.IsZero() {
		c.SetNext(r, now)
		return RoutineOccurrence{}, false
	}
	scheduledFor := stamp(latest)
	o := RoutineOccurrence{
		RoutineID: r.ID, Revision: r.Revision, ScheduleRevision: r.ScheduleRevision,
		ScheduledFor: scheduledFor, ObservedAt: r.Updated, Source: "schedule",
		OccurrenceKey: ScheduleOccurrenceKey(r.Identity(), r.ScheduleRevision, scheduledFor),
		Disposition:   "dispatched",
	}
	if latest.After(first) {
		o.CoalescedFrom, o.CoalescedThrough = stamp(first), scheduledFor
	}
	r.ConsumedThrough = scheduledFor
	return o, true
}
