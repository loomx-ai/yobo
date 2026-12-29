package routines

import (
	"errors"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // packaged IANA database, independent of the user's OS files
)

type RoutineSchedule struct {
	Kind          string `json:"kind"`
	TimeZone      string `json:"timeZone"`
	OnceAt        string `json:"onceAt,omitempty"`
	AnchorAt      string `json:"anchorAt,omitempty"`
	EveryMinutes  int    `json:"everyMinutes,omitempty"`
	Time          string `json:"time,omitempty"`
	Weekdays      []int  `json:"weekdays,omitempty"` // Sunday=0, matching JavaScript and Go
	WorkdaysOnly  bool   `json:"workdaysOnly,omitempty"`
	HolidayRegion string `json:"holidayRegion,omitempty"` // CN or US; resolved and pinned on save
}

func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}
func instant(s string) time.Time { t, _ := time.Parse(time.RFC3339Nano, s); return t }
func DeviceTimeZone() string {
	if z := os.Getenv("TZ"); z != "" {
		if _, e := time.LoadLocation(z); e == nil && z != "Local" {
			return z
		}
	}
	if path, e := os.Readlink("/etc/localtime"); e == nil {
		if _, z, ok := strings.Cut(path, "zoneinfo/"); ok {
			if _, e = time.LoadLocation(z); e == nil {
				return z
			}
		}
	}
	if z := time.Now().Location().String(); z != "Local" {
		return z
	}
	return "UTC"
}
func (s RoutineSchedule) validate() error {
	if s.WorkdaysOnly {
		if s.Kind != "calendar" || (s.HolidayRegion != "CN" && s.HolidayRegion != "US") {
			return errors.New("Workday schedules require a calendar rule and a CN or US holiday region.")
		}
	} else if s.HolidayRegion != "" {
		return errors.New("A holiday region requires a workday schedule.")
	}
	if s.TimeZone == "" || s.TimeZone == "Local" {
		return errors.New("An explicit IANA time zone is required.")
	}
	if _, e := time.LoadLocation(s.TimeZone); e != nil {
		return errors.New("The time zone is invalid.")
	}
	switch s.Kind {
	case "once":
		if instant(s.OnceAt).IsZero() {
			return errors.New("A valid one-time date is required.")
		}
	case "interval":
		if s.EveryMinutes < 5 || s.EveryMinutes > 525600 {
			return errors.New("The interval must be between 5 and 525600 minutes.")
		}
		if instant(s.AnchorAt).IsZero() {
			return errors.New("A valid interval anchor is required.")
		}
	case "calendar":
		if len(s.Time) != 5 || s.Time[2] != ':' {
			return errors.New("Use HH:MM for the calendar time.")
		}
		h, e1 := strconv.Atoi(s.Time[:2])
		m, e2 := strconv.Atoi(s.Time[3:])
		if e1 != nil || e2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
			return errors.New("The calendar time is invalid.")
		}
		if len(s.Weekdays) == 0 || len(s.Weekdays) > 7 {
			return errors.New("Select at least one weekday.")
		}
		seen := map[int]bool{}
		for _, d := range s.Weekdays {
			if d < 0 || d > 6 || seen[d] {
				return errors.New("Weekdays must be unique values from 0 to 6.")
			}
			seen[d] = true
		}
		if s.WorkdaysOnly && s.HolidayRegion == "US" && !seen[1] && !seen[2] && !seen[3] && !seen[4] && !seen[5] {
			return errors.New("US workday schedules must include a day from Monday to Friday.")
		}
	default:
		return errors.New("Supported schedules are once, interval, and calendar.")
	}
	return nil
}

// calendarCandidate validates local wall time by round-trip. Enumerating nearby
// offsets resolves folds deterministically to the first instant and rejects gaps.
func (s RoutineSchedule) calendarCandidate(date time.Time, loc *time.Location, calendars ...*Calendar) time.Time {
	allowed := false
	for _, d := range s.Weekdays {
		if d == int(date.Weekday()) {
			allowed = true
		}
	}
	if !allowed {
		return time.Time{}
	}
	if s.WorkdaysOnly && !calendarFor(calendars).isWorkday(s.HolidayRegion, date) {
		return time.Time{}
	}
	h, _ := strconv.Atoi(s.Time[:2])
	m, _ := strconv.Atoi(s.Time[3:])
	y, month, day := date.Date()
	wall := time.Date(y, month, day, h, m, 0, 0, time.UTC)
	offsets := map[int]bool{}
	for delta := -36; delta <= 36; delta += 3 {
		_, off := wall.Add(time.Duration(delta) * time.Hour).In(loc).Zone()
		offsets[off] = true
	}
	var earliest time.Time
	for off := range offsets {
		candidate := wall.Add(-time.Duration(off) * time.Second)
		local := candidate.In(loc)
		if local.Year() == y && local.Month() == month && local.Day() == day && local.Hour() == h && local.Minute() == m && local.Second() == 0 && (earliest.IsZero() || candidate.Before(earliest)) {
			earliest = candidate
		}
	}
	return earliest
}
func (s RoutineSchedule) next(after time.Time, calendars ...*Calendar) time.Time {
	switch s.Kind {
	case "once":
		t := instant(s.OnceAt)
		if t.After(after) {
			return t
		}
	case "interval":
		anchor := instant(s.AnchorAt)
		if anchor.After(after) {
			return anchor
		}
		step := time.Duration(s.EveryMinutes) * time.Minute
		// Seconds avoid Duration saturation for plans retained for hundreds of years.
		n := (after.Unix() - anchor.Unix()) / int64(step/time.Second)
		candidate := time.Unix(anchor.Unix()+n*int64(step/time.Second), int64(anchor.Nanosecond())).UTC()
		if !candidate.After(after) {
			candidate = candidate.Add(step)
		}
		return candidate
	case "calendar":
		loc, e := time.LoadLocation(s.TimeZone)
		if e != nil {
			return time.Time{}
		}
		local := after.In(loc)
		date := time.Date(local.Year(), local.Month(), local.Day(), 12, 0, 0, 0, time.UTC)
		for i := 0; i < 370; i++ {
			day := date.AddDate(0, 0, i)
			// Never jump across an unknown year and silently lose occurrences.
			if s.WorkdaysOnly && !calendarFor(calendars).covers(s.HolidayRegion, day.Year()) {
				return time.Time{}
			}
			candidate := s.calendarCandidate(day, loc, calendars...)
			if candidate.After(after) {
				return candidate
			}
		}
	}
	return time.Time{}
}
func (s RoutineSchedule) latest(from, through time.Time, calendars ...*Calendar) time.Time {
	if from.After(through) {
		return time.Time{}
	}
	switch s.Kind {
	case "once":
		t := instant(s.OnceAt)
		if !t.Before(from) && !t.After(through) {
			return t
		}
	case "interval":
		anchor := instant(s.AnchorAt)
		if through.Before(anchor) {
			return time.Time{}
		}
		step := int64(s.EveryMinutes) * 60
		n := (through.Unix() - anchor.Unix()) / step
		t := time.Unix(anchor.Unix()+n*step, int64(anchor.Nanosecond())).UTC()
		if t.After(through) {
			t = t.Add(-time.Duration(step) * time.Second)
		}
		if !t.Before(from) {
			return t
		}
	case "calendar":
		loc, e := time.LoadLocation(s.TimeZone)
		if e != nil {
			return time.Time{}
		}
		local := through.In(loc)
		date := time.Date(local.Year(), local.Month(), local.Day(), 12, 0, 0, 0, time.UTC)
		for i := 0; i < 370; i++ {
			day := date.AddDate(0, 0, -i)
			if day.Before(from.In(loc).AddDate(0, 0, -1)) {
				break
			}
			t := s.calendarCandidate(day, loc, calendars...)
			if !t.IsZero() && !t.Before(from) && !t.After(through) {
				return t
			}
		}
	}
	return time.Time{}
}

// The editor may submit wall-clock values. Resolve them on the server with the
// same gap/fold policy as calendar schedules, then persist canonical UTC instants.
func (s RoutineSchedule) Normalized() (RoutineSchedule, error) {
	if s.TimeZone == "" {
		s.TimeZone = DeviceTimeZone()
	}
	if s.WorkdaysOnly && s.HolidayRegion == "" {
		s.HolidayRegion = holidayRegionForZone(s.TimeZone)
		if s.HolidayRegion == "" {
			return s, errors.New("Specify CN or US for the holiday region; this time zone is ambiguous.")
		}
	}
	if (s.WorkdaysOnly || s.HolidayRegion != "") && s.Kind != "calendar" {
		return s, errors.New("Holiday filtering is supported only for calendar schedules.")
	}
	loc, e := time.LoadLocation(s.TimeZone)
	if e != nil || s.TimeZone == "Local" {
		return s, errors.New("The time zone is invalid.")
	}
	resolve := func(value string) (string, error) {
		if at := instant(value); !at.IsZero() {
			return stamp(at), nil
		}
		wall, e := time.Parse("2006-01-02T15:04:05", value)
		if e != nil {
			wall, e = time.Parse("2006-01-02T15:04", value)
		}
		if e != nil {
			return "", errors.New("Choose a valid date and time.")
		}
		rule := RoutineSchedule{Time: wall.Format("15:04"), Weekdays: []int{int(wall.Weekday())}}
		at := rule.calendarCandidate(wall, loc)
		if at.IsZero() {
			return "", errors.New("This local time does not exist because of a clock change. Choose another time.")
		}
		return stamp(at.Add(time.Duration(wall.Second()) * time.Second)), nil
	}
	out := RoutineSchedule{Kind: s.Kind, TimeZone: s.TimeZone}
	switch s.Kind {
	case "once":
		out.OnceAt, e = resolve(s.OnceAt)
	case "interval":
		out.AnchorAt, e = resolve(s.AnchorAt)
		out.EveryMinutes = s.EveryMinutes
	case "calendar":
		out.Time = s.Time
		out.WorkdaysOnly, out.HolidayRegion = s.WorkdaysOnly, s.HolidayRegion
		out.Weekdays = append([]int{}, s.Weekdays...)
		sort.Ints(out.Weekdays)
	}
	if e != nil {
		return out, e
	}
	return out, out.validate()
}
