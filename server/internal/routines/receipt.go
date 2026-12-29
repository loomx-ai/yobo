package routines

import (
	"fmt"
	"strings"

	"yobo/server/internal/productcopy"
)

const scheduledReceiptTemplate = "%s · %s\n%s\nDirectory: %s\nNext run: %s\nFuture runs use the Bot settings and executor permissions. Routines do not run while the app is closed or the device is asleep. On resume, only the most recent run within 12 hours is picked up."

// ReceiptWithoutWorkdir removes the private directory from current and stored routine cards.
func ReceiptWithoutWorkdir(text string) string {
	for _, language := range []string{"en", "zh-CN", "zh-TW"} {
		parts := strings.Split(productcopy.Text(language, scheduledReceiptTemplate), "%s")
		if len(parts) != 6 || !strings.HasSuffix(text, parts[5]) {
			continue
		}
		before, rest, found := strings.Cut(text, parts[3])
		if !found {
			continue
		}
		if next := strings.LastIndex(rest, parts[4]); next >= 0 {
			return before + rest[next:]
		}
	}
	return text
}

func (r Routine) RunReceipt(language string) string {
	return fmt.Sprintf(productcopy.Text(language, "%s · Run accepted. The schedule is unchanged."), r.Name)
}

func (r Routine) Receipt(language string) string {
	if r.Deleted {
		return fmt.Sprintf(productcopy.Text(language, "Deleted routine “%s”."), r.Name)
	}
	state := productcopy.Text(language, "Paused")
	if r.Enabled {
		state = productcopy.Text(language, "Enabled")
	}
	if r.EventTrigger != nil {
		if r.ListenerStatus == EventNeedsSetupStatus {
			return fmt.Sprintf(productcopy.Text(language, "Saved automatic task “%s”. Connect an event source before it can run."), r.Name)
		}
		if r.Enabled && r.ListenerStatus == "connecting" {
			state = productcopy.Text(language, "Waiting to connect")
		}
		return fmt.Sprintf("%s · %s", r.Name, state)
	}
	if r.NextAt == "" && r.Enabled {
		state = productcopy.Text(language, "Schedule ended")
	}
	if r.HoldReason != "" {
		state = fmt.Sprintf(productcopy.Text(language, "Needs attention: %s"), r.HoldReason)
	}
	return fmt.Sprintf(productcopy.Text(language, scheduledReceiptTemplate), r.Name, state, r.Schedule.description(language), r.Workdir, r.NextAt)
}

func (s RoutineSchedule) description(language string) string {
	switch s.Kind {
	case "once":
		return s.OnceAt + " · " + s.TimeZone
	case "interval":
		return fmt.Sprintf(productcopy.Text(language, "Every %d minutes · %s"), s.EveryMinutes, s.TimeZone)
	default:
		text := fmt.Sprintf("%s · %v · %s", s.Time, s.Weekdays, s.TimeZone)
		if s.WorkdaysOnly {
			text += " · " + fmt.Sprintf(productcopy.Text(language, "Workdays only (%s)"), s.HolidayRegion)
		}
		return text
	}
}
