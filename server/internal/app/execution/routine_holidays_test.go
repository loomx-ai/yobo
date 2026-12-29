package execution

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"yobo/server/internal/routines"
)

func testHolidayOverride(t *testing.T, year int, date string, off bool) *routines.Calendar {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "holiday-calendars"), 0700); err != nil {
		t.Fatal(err)
	}
	data := fmt.Sprintf(`{"year":%d,"papers":["fixture"],"days":[{"date":%q,"isOffDay":%t}]}`, year, date, off)
	if err := os.WriteFile(filepath.Join(dir, "holiday-calendars", fmt.Sprintf("%d.json", year)), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return routines.NewCalendar(dir)
}

func TestRoutineHolidayFilteringAndCalendarRecovery(t *testing.T) {
	a := workApp(t)
	a.holidays = routines.NewCalendar("")
	r := saveTestRoutine(t, a)
	s := RoutineSchedule{Kind: "calendar", TimeZone: "Asia/Shanghai", Time: "09:00", Weekdays: []int{5}, WorkdaysOnly: true, HolidayRegion: "CN"}
	seed := func(at string) {
		t.Helper()
		if err := a.store.Update("fixture", "", "", func(st *State) error {
			rr := routine(st, r.ID)
			rr.Schedule, rr.NextAt, rr.HoldReason = s, at, ""
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	seed("2026-10-02T01:00:00Z") // stale nextAt must be rechecked, not dispatched
	a.TickRoutines(instant("2026-10-02T01:01:00Z"))
	st, _ := a.store.Snapshot()
	if len(st.WorkItems) != 0 || routine(&st, r.ID).NextAt != "2026-10-09T01:00:00Z" {
		t.Fatal("holiday dispatched", st.Occurrences)
	}
	// A valid final date still runs even if next year's calendar is unavailable.
	seed("2027-12-31T01:00:00Z")
	a.TickRoutines(instant("2027-12-31T01:00:00Z"))
	st, _ = a.store.Snapshot()
	rr := routine(&st, r.ID)
	if len(st.WorkItems) != 1 || rr.HoldReason != routines.CalendarHold || rr.NextAt != "" {
		t.Fatal("year-end occurrence lost", rr, st.Occurrences)
	}
	a.holidays = testHolidayOverride(t, 2028, "2028-01-01", true)
	a.TickRoutines(instant("2028-01-02T00:00:00Z"))
	st, _ = a.store.Snapshot()
	rr = routine(&st, r.ID)
	if rr.HoldReason != "" || rr.NextAt != "2028-01-07T01:00:00Z" {
		t.Fatal("calendar recovery failed", rr)
	}
}

func TestRoutineCalendarUpdateRecomputesFutureDates(t *testing.T) {
	a := workApp(t)
	a.holidays = routines.NewCalendar("")
	r := saveTestRoutine(t, a)
	s := RoutineSchedule{Kind: "calendar", TimeZone: "Asia/Shanghai", Time: "09:00", Weekdays: []int{0, 1, 2, 3, 4, 5, 6}, WorkdaysOnly: true}
	p := SaveRoutineInput{RequestID: ID(), ID: r.ID, ExpectedVersion: r.StateVersion, BotID: r.BotID, Name: r.Name, Instructions: r.Instructions, Workdir: r.Workdir, Schedule: s, Enabled: true}
	out, err := a.SaveRoutine(p)
	if err != nil {
		t.Fatal(err)
	}
	if out.Routine.Schedule.HolidayRegion != "CN" || !strings.Contains(out.Receipt, "Workdays only (CN)") {
		t.Fatal("calendar not pinned in save and receipt", out)
	}
	tick := instant("2026-11-06T02:00:00Z") // Friday after execution time
	if err := a.store.Update("fixture", "", "", func(st *State) error {
		rr := routine(st, r.ID)
		rr.NextAt = "2026-11-09T01:00:00Z"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// A newly announced working Saturday brings the next occurrence forward.
	a.holidays = testHolidayOverride(t, 2026, "2026-11-07", false)
	a.reconcileHolidayRoutines(tick)
	st, _ := a.store.Snapshot()
	rr := routine(&st, r.ID)
	if rr.NextAt != "2026-11-07T01:00:00Z" {
		t.Fatal("new workday missed", rr)
	}
	// Announcing that Saturday as off moves it back without creating work.
	a.holidays = testHolidayOverride(t, 2026, "2026-11-07", true)
	a.reconcileHolidayRoutines(tick)
	st, _ = a.store.Snapshot()
	rr = routine(&st, r.ID)
	if rr.NextAt != "2026-11-09T01:00:00Z" || len(st.WorkItems) != 0 {
		t.Fatal("holiday update failed", rr)
	}
	if rr.ScheduleRevision != out.Routine.ScheduleRevision {
		t.Fatal("calendar refresh replaced schedule identity")
	}
}
