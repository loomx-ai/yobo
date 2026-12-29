package routines

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

// Published State Council calendars, including compensating working weekends.
// Source and license: https://github.com/NateScarlet/holiday-cn
//
//go:embed holidays/*.json
var bundledHolidays embed.FS

const CalendarHold = "No eligible workday is available in the loaded holiday calendar. Waiting for a calendar update."

type Calendar struct {
	mu    sync.RWMutex
	years map[int]map[string]bool // date -> isOffDay; absent dates use the normal week
	dir   string
}

var defaultHolidays = NewCalendar("")

func NewCalendar(dir string) *Calendar {
	c := &Calendar{years: map[int]map[string]bool{}}
	entries, _ := bundledHolidays.ReadDir("holidays")
	for _, entry := range entries {
		year, _ := strconv.Atoi(entry.Name()[:4])
		data, _ := bundledHolidays.ReadFile("holidays/" + entry.Name())
		if days, err := decodeHolidayYear(data, year); err == nil {
			c.years[year] = days
		}
	}
	if dir != "" {
		c.dir = filepath.Join(dir, "holiday-calendars")
		files, _ := filepath.Glob(filepath.Join(c.dir, "*.json"))
		for _, file := range files {
			year, _ := strconv.Atoi(filepath.Base(file)[:4])
			data, _ := os.ReadFile(file)
			if days, err := decodeHolidayYear(data, year); err == nil {
				c.years[year] = days
			}
		}
	}
	return c
}

func decodeHolidayYear(data []byte, year int) (map[string]bool, error) {
	var doc struct {
		Year   int      `json:"year"`
		Papers []string `json:"papers"`
		Days   []struct {
			Date     string `json:"date"`
			IsOffDay *bool  `json:"isOffDay"`
		} `json:"days"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	// Upstream also publishes empty placeholders for unannounced years.
	if doc.Year != year || len(doc.Papers) == 0 || len(doc.Days) == 0 {
		return nil, fmt.Errorf("Holiday calendar for %d has not been published.", year)
	}
	days := map[string]bool{}
	for _, d := range doc.Days {
		date, err := time.Parse("2006-01-02", d.Date)
		if err != nil || date.Year() != year || d.IsOffDay == nil {
			return nil, fmt.Errorf("Invalid holiday date: %s", d.Date)
		}
		if _, exists := days[d.Date]; exists {
			return nil, fmt.Errorf("Duplicate holiday date: %s", d.Date)
		}
		days[d.Date] = *d.IsOffDay
	}
	return days, nil
}

func calendarFor(calendars []*Calendar) *Calendar {
	if len(calendars) > 0 && calendars[0] != nil {
		return calendars[0]
	}
	return defaultHolidays
}

func holidayRegionForZone(zone string) string {
	switch zone {
	case "Asia/Shanghai", "Asia/Chongqing", "Asia/Chungking", "Asia/Harbin", "Asia/Urumqi", "PRC":
		return "CN"
	case "America/New_York", "America/Detroit", "America/Kentucky/Louisville", "America/Kentucky/Monticello",
		"America/Indiana/Indianapolis", "America/Indiana/Vincennes", "America/Indiana/Winamac", "America/Indiana/Marengo", "America/Indiana/Petersburg", "America/Indiana/Vevay",
		"America/Chicago", "America/Indiana/Tell_City", "America/Indiana/Knox", "America/Menominee", "America/North_Dakota/Center", "America/North_Dakota/New_Salem", "America/North_Dakota/Beulah",
		"America/Denver", "America/Boise", "America/Phoenix", "America/Los_Angeles", "America/Anchorage", "America/Juneau", "America/Sitka", "America/Metlakatla", "America/Yakutat", "America/Nome", "America/Adak", "Pacific/Honolulu",
		"US/Eastern", "US/Central", "US/Mountain", "US/Pacific", "US/Alaska", "US/Aleutian", "US/Hawaii", "US/Arizona", "US/East-Indiana", "US/Indiana-Starke", "America/Indianapolis", "America/Louisville":
		return "US"
	}
	return ""
}

func (c *Calendar) covers(region string, year int) bool {
	if region == "US" {
		return year >= 2021
	} // current eleven-holiday federal calendar
	c.mu.RLock()
	defer c.mu.RUnlock()
	return region == "CN" && c.years[year] != nil
}

func (c *Calendar) isWorkday(region string, date time.Time) bool {
	if !c.covers(region, date.Year()) {
		return false
	}
	if region == "CN" {
		c.mu.RLock()
		off, exists := c.years[date.Year()][date.Format("2006-01-02")]
		c.mu.RUnlock()
		if exists {
			return !off
		}
	}
	if date.Weekday() == time.Saturday || date.Weekday() == time.Sunday {
		return false
	}
	return region != "US" || !usFederalHoliday(date)
}

// OPM's Monday-Friday federal calendar, including observed fixed-date holidays.
// State, employer and exchange calendars are intentionally not implied.
func usFederalHoliday(date time.Time) bool {
	y, m, d := date.Date()
	day := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	for _, fixed := range []struct {
		year  int
		month time.Month
		day   int
	}{
		{y, time.January, 1}, {y + 1, time.January, 1}, {y, time.June, 19}, {y, time.July, 4}, {y, time.November, 11}, {y, time.December, 25},
	} {
		holiday := time.Date(fixed.year, fixed.month, fixed.day, 0, 0, 0, 0, time.UTC)
		if holiday.Weekday() == time.Saturday {
			holiday = holiday.AddDate(0, 0, -1)
		}
		if holiday.Weekday() == time.Sunday {
			holiday = holiday.AddDate(0, 0, 1)
		}
		if day.Equal(holiday) {
			return true
		}
	}
	nth := (d-1)/7 + 1
	if day.Weekday() == time.Monday {
		return (m == time.January && nth == 3) || (m == time.February && nth == 3) ||
			(m == time.May && day.AddDate(0, 0, 7).Month() != m) ||
			(m == time.September && nth == 1) || (m == time.October && nth == 2)
	}
	return m == time.November && day.Weekday() == time.Thursday && nth == 4
}

func (c *Calendar) fetchYear(ctx context.Context, client *http.Client, baseURL string, year int) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/%d.json", baseURL, year), nil)
	if err != nil {
		return err
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("Holiday calendar download failed: HTTP %d", res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return err
	}
	days, err := decodeHolidayYear(data, year)
	if err != nil {
		return err
	}
	if c.dir != "" {
		if err = os.MkdirAll(c.dir, 0700); err != nil {
			return err
		}
		file := filepath.Join(c.dir, fmt.Sprintf("%d.json", year))
		if err = os.WriteFile(file+".tmp", data, 0600); err != nil {
			return err
		}
		if err = os.Rename(file+".tmp", file); err != nil {
			return err
		}
	}
	c.mu.Lock()
	c.years[year] = days
	c.mu.Unlock()
	return nil
}

// Refresh checks the current and next year while a Chinese workday routine is enabled.
func (c *Calendar) Refresh(ctx context.Context, routines func() []Routine, published func(time.Time)) {
	timer := time.NewTicker(time.Minute)
	defer timer.Stop()
	var checked time.Time
	for {
		years := map[int]bool{}
		for _, r := range routines() {
			if r.Enabled && !r.Deleted && r.Schedule.WorkdaysOnly && r.Schedule.HolidayRegion == "CN" {
				loc, _ := time.LoadLocation(r.Schedule.TimeZone)
				if loc == nil {
					continue
				}
				year := time.Now().In(loc).Year()
				years[year], years[year+1] = true, true
			}
		}
		if len(years) > 0 && time.Since(checked) >= 24*time.Hour {
			checked = time.Now()
			for year := range years {
				call, cancel := context.WithTimeout(ctx, 10*time.Second)
				err := c.fetchYear(call, http.DefaultClient, "https://raw.githubusercontent.com/NateScarlet/holiday-cn/master", year)
				cancel()
				if err == nil {
					published(time.Now())
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}
