package routines

import (
	"testing"
	"time"
)

func TestCalendarDSTAndSavedZone(t *testing.T) {
	s := RoutineSchedule{Kind: "calendar", TimeZone: "America/New_York", Time: "02:30", Weekdays: []int{0, 1, 2, 3, 4, 5, 6}}
	if e := s.validate(); e != nil {
		t.Fatal(e)
	}
	if got := stamp(s.next(instant("2026-03-08T00:00:00Z"))); got != "2026-03-09T06:30:00Z" {
		t.Fatal("DST gap must skip the date", got)
	}
	s.Time = "01:30"
	if got := stamp(s.next(instant("2026-11-01T00:00:00Z"))); got != "2026-11-01T05:30:00Z" {
		t.Fatal("fold must choose first", got)
	}
	if got := stamp(s.next(instant("2026-11-01T05:30:00Z"))); got != "2026-11-02T06:30:00Z" {
		t.Fatal("fold repeated", got)
	}
	if got := stamp(s.latest(instant("2026-10-30T00:00:00Z"), instant("2026-11-01T07:00:00Z"))); got != "2026-11-01T05:30:00Z" {
		t.Fatal(got)
	}
	t.Setenv("TZ", "Asia/Tokyo")
	if got := stamp(s.next(instant("2026-11-01T00:00:00Z"))); got != "2026-11-01T05:30:00Z" {
		t.Fatal("device zone changed saved schedule", got)
	}
}
func TestIntervalCoalesceAndBoundary(t *testing.T) {
	s := RoutineSchedule{Kind: "interval", TimeZone: "Asia/Shanghai", AnchorAt: "2026-11-01T00:00:00Z", EveryMinutes: 60}
	from := instant(s.AnchorAt)
	through := from.Add(8*time.Hour + time.Minute)
	if got := s.latest(from, through); !got.Equal(from.Add(8 * time.Hour)) {
		t.Fatal(got)
	}
	if got := s.next(through); !got.Equal(from.Add(9 * time.Hour)) {
		t.Fatal(got)
	}
	if got := s.next(from); !got.Equal(from.Add(time.Hour)) {
		t.Fatal("strict boundary", got)
	}
	if !s.latest(from, from.Add(-time.Minute)).IsZero() {
		t.Fatal("clock rollback consumed future")
	}
}
func TestScheduleRejectsUnrepresentableRules(t *testing.T) {
	for _, s := range []RoutineSchedule{{Kind: "cron", TimeZone: "UTC"}, {Kind: "interval", TimeZone: "UTC", EveryMinutes: 1, AnchorAt: stamp(time.Now())}, {Kind: "calendar", TimeZone: "Local", Time: "09:00", Weekdays: []int{1}}, {Kind: "calendar", TimeZone: "UTC", Time: "25:00", Weekdays: []int{1}}} {
		if s.validate() == nil {
			t.Fatal("invalid schedule accepted", s)
		}
	}
}

func TestLocalEditorTimesUseServerDSTPolicy(t *testing.T) {
	s := RoutineSchedule{Kind: "once", TimeZone: "America/New_York", OnceAt: "2026-11-01T01:30:00"}
	resolved, e := s.Normalized()
	if e != nil || resolved.OnceAt != "2026-11-01T05:30:00Z" {
		t.Fatal(resolved, e)
	}
	s.OnceAt = "2026-03-08T02:30"
	if _, e = s.Normalized(); e == nil {
		t.Fatal("nonexistent local date accepted")
	}
	s.TimeZone = "Asia/Shanghai"
	s.OnceAt = "2026-11-04T09:00"
	resolved, e = s.Normalized()
	if e != nil || resolved.OnceAt != "2026-11-04T01:00:00Z" {
		t.Fatal(resolved, e)
	}
}
