package work

import "time"

const (
	ActiveBudget       = 30 * time.Minute
	FirstStartWindow   = 12 * time.Hour
	ContinuationWindow = time.Hour
	InputWaitWindow    = 24 * time.Hour
)

type Candidate struct {
	RunIndex   int
	Background bool
}

// Next keeps FIFO order within a priority and gives background work a turn
// after five foreground selections.
func Next(candidates []Candidate, foregroundStreak int) (runIndex, streak int) {
	if len(candidates) == 0 {
		return -1, foregroundStreak
	}
	wantBackground := foregroundStreak >= 5
	selected := candidates[0]
	for _, c := range candidates {
		if c.Background == wantBackground {
			selected = c
			break
		}
	}
	if selected.Background {
		return selected.RunIndex, 0
	}
	return selected.RunIndex, foregroundStreak + 1
}

type Expiry struct {
	At     time.Time
	Status string
	Reason string
}

func (w WorkItem) QueueExpiry() Expiry {
	if len(w.RunIDs) > 1 {
		at, _ := time.Parse(time.RFC3339Nano, w.QueueDeadline)
		return Expiry{At: at, Status: "failed", Reason: "The continuation queue deadline has passed."}
	}
	at, _ := time.Parse(time.RFC3339Nano, w.FirstStartDeadline)
	return Expiry{At: at, Status: "missed", Reason: "The first-start deadline has passed."}
}

func (w WorkItem) Expired(now time.Time) (status, reason string) {
	switch w.Status {
	case "waiting_input":
		if at, _ := time.Parse(time.RFC3339Nano, w.InputDeadline); !at.After(now) {
			return "failed", "The input deadline has expired."
		}
	case "queued":
		expiry := w.QueueExpiry()
		if !expiry.At.IsZero() && !expiry.At.After(now) {
			return expiry.Status, expiry.Reason
		}
	}
	return "", ""
}
