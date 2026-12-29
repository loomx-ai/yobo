package routines

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWorkdayCalendarSchedules(t *testing.T) {
	for _, tc := range []struct {
		name, zone, region, after, want string
		days                            []int
	}{
		{"Spring Festival Friday", "Asia/Shanghai", "CN", "2026-02-13T01:00:00Z", "2026-02-27T01:00:00Z", []int{5}},
		{"National Day Friday", "Asia/Shanghai", "CN", "2026-09-30T01:00:00Z", "2026-10-09T01:00:00Z", []int{5}},
		{"long holiday skips multiple Fridays", "Asia/Shanghai", "CN", "2027-01-29T01:00:00Z", "2027-02-19T01:00:00Z", []int{5}},
		{"adjusted Saturday", "Asia/Shanghai", "CN", "2026-02-13T01:00:00Z", "2026-02-14T01:00:00Z", []int{0, 1, 2, 3, 4, 5, 6}},
		{"after adjusted Saturday", "Asia/Shanghai", "CN", "2026-02-14T01:00:00Z", "2026-02-24T01:00:00Z", []int{0, 1, 2, 3, 4, 5, 6}},
		{"US observed Independence Day", "America/New_York", "US", "2026-06-26T13:00:00Z", "2026-07-10T13:00:00Z", []int{5}},
		{"Thanksgiving", "America/New_York", "US", "2026-11-25T14:00:00Z", "2026-12-03T14:00:00Z", []int{4}},
		{"next year's New Year observed in December", "America/New_York", "US", "2027-12-24T14:00:00Z", "2028-01-07T14:00:00Z", []int{5}},
		{"explicit US calendar in Shanghai", "Asia/Shanghai", "US", "2026-06-26T01:00:00Z", "2026-07-10T01:00:00Z", []int{5}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := RoutineSchedule{Kind: "calendar", TimeZone: tc.zone, Time: "09:00", Weekdays: tc.days, WorkdaysOnly: true, HolidayRegion: tc.region}
			if got := stamp(s.next(instant(tc.after))); got != tc.want {
				t.Fatalf("next = %s, want %s", got, tc.want)
			}
			through := instant(tc.want).Add(-time.Minute)
			if got := s.latest(instant(tc.after).Add(time.Second), through); !got.IsZero() {
				t.Fatalf("holiday catch-up produced %s", got)
			}
			if got := stamp(s.latest(instant(tc.after).Add(time.Second), instant(tc.want))); got != tc.want {
				t.Fatalf("latest = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestWorkdayRegionNormalization(t *testing.T) {
	s := RoutineSchedule{Kind: "calendar", TimeZone: "Asia/Shanghai", Time: "09:00", Weekdays: []int{5}, WorkdaysOnly: true}
	for _, tc := range []struct{ zone, region string }{
		{"Asia/Shanghai", "CN"}, {"Asia/Urumqi", "CN"}, {"PRC", "CN"}, {"America/New_York", "US"}, {"America/Los_Angeles", "US"}, {"Pacific/Honolulu", "US"},
	} {
		s.TimeZone = tc.zone
		got, err := s.Normalized()
		if err != nil || got.HolidayRegion != tc.region || !got.WorkdaysOnly {
			t.Fatal(got, err)
		}
	}
	for _, zone := range []string{"UTC", "America/Toronto", "Asia/Hong_Kong", "Asia/Tokyo"} {
		s.TimeZone = zone
		if _, err := s.Normalized(); err == nil {
			t.Fatal("guessed unsupported region", zone)
		}
	}
	s.TimeZone, s.HolidayRegion = "America/New_York", "CN"
	got, err := s.Normalized()
	if err != nil || got.HolidayRegion != "CN" {
		t.Fatal("explicit calendar must override zone", got, err)
	}
	t.Setenv("TZ", "Asia/Tokyo")
	if again, err := got.Normalized(); err != nil || again.HolidayRegion != "CN" {
		t.Fatal("saved country drifted", again, err)
	}
	for _, invalid := range []RoutineSchedule{
		{Kind: "interval", TimeZone: "UTC", WorkdaysOnly: true, HolidayRegion: "US", EveryMinutes: 60, AnchorAt: stamp(time.Now())},
		{Kind: "calendar", TimeZone: "UTC", WorkdaysOnly: true, HolidayRegion: "CA", Time: "09:00", Weekdays: []int{5}},
		{Kind: "calendar", TimeZone: "UTC", HolidayRegion: "US", Time: "09:00", Weekdays: []int{5}},
	} {
		if _, err := invalid.Normalized(); err == nil {
			t.Fatal("invalid holiday rule accepted", invalid)
		}
	}
	s.WorkdaysOnly, s.HolidayRegion = false, ""
	if got := stamp(s.next(instant("2026-07-02T14:00:00Z"))); got != "2026-07-03T13:00:00Z" {
		t.Fatal("legacy Friday schedule changed", got)
	}
}

func TestUSFederalWorkdays(t *testing.T) {
	for _, day := range []string{"2026-01-01", "2026-01-19", "2026-02-16", "2026-05-25", "2026-06-19", "2026-07-03", "2026-09-07", "2026-10-12", "2026-11-11", "2026-11-26", "2026-12-25", "2027-12-31", "2023-01-02"} {
		date, _ := time.Parse("2006-01-02", day)
		if defaultHolidays.isWorkday("US", date) {
			t.Fatal("federal holiday accepted", day)
		}
	}
	for _, day := range []string{"2026-11-27", "2026-04-03", "2026-10-02"} {
		date, _ := time.Parse("2006-01-02", day)
		if !defaultHolidays.isWorkday("US", date) {
			t.Fatal("non-federal holiday excluded", day)
		}
	}
}

func TestHolidayCalendarRefreshPersistsAndRejectsPlaceholders(t *testing.T) {
	dir := t.TempDir()
	c := NewCalendar(dir)
	data, _ := bundledHolidays.ReadFile("holidays/2027.json")
	// A synthetic future year ensures the restart assertion tests the disk
	// cache rather than merely loading the embedded version again.
	data = []byte(strings.ReplaceAll(string(data), "2027", "2030"))
	var response atomic.Value
	response.Store(string(data))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/2030.json" {
			t.Error(r.URL.Path)
		}
		_, _ = w.Write([]byte(response.Load().(string)))
	}))
	defer server.Close()
	if err := c.fetchYear(context.Background(), server.Client(), server.URL, 2030); err != nil {
		t.Fatal(err)
	}
	if !c.covers("CN", 2030) || c.isWorkday("CN", instant("2030-02-05T00:00:00Z")) {
		t.Fatal("download not applied")
	}
	c = NewCalendar(dir)
	if !c.covers("CN", 2030) || c.isWorkday("CN", instant("2030-02-05T00:00:00Z")) {
		t.Fatal("cache not loaded")
	}
	for _, invalid := range []string{
		`{"year":2030,"papers":[],"days":[]}`,
		strings.Replace(string(data), `"year": 2030`, `"year": 2031`, 1),
		strings.Replace(string(data), `"2030-01-01"`, `"2030-02-30"`, 1),
		strings.Replace(string(data), `"isOffDay": true`, `"isOffDay": null`, 1),
	} {
		response.Store(invalid)
		if err := c.fetchYear(context.Background(), server.Client(), server.URL, 2030); err == nil {
			t.Fatal("invalid calendar replaced published data")
		}
		if c.isWorkday("CN", instant("2030-02-05T00:00:00Z")) {
			t.Fatal("failed update discarded cache")
		}
	}
	s := RoutineSchedule{Kind: "calendar", TimeZone: "Asia/Shanghai", Time: "09:00", Weekdays: []int{5}, WorkdaysOnly: true, HolidayRegion: "CN"}
	if !s.next(instant("2031-01-01T00:00:00Z"), c).IsZero() {
		t.Fatal("unknown year treated as weekdays")
	}
}
