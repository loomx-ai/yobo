package eventsource

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"
)

// Query runs a host-selected read-only CLI that returns a JSON array of Events.
// Task definitions select the source without supplying any part of its command.
type Query struct {
	Command  []string
	Interval time.Duration
}

func (q Query) Run(ctx context.Context, _ Config, connection func(bool), emit func(Event) error) error {
	if len(q.Command) == 0 || strings.TrimSpace(q.Command[0]) == "" {
		return errors.New("Event query command is unavailable.")
	}
	interval := q.Interval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	var previous map[string]struct{}
	var baseline time.Time
	for {
		var snapshot []Event
		if err := readCLIJSON(ctx, q.Command, &snapshot); err != nil || snapshot == nil || len(snapshot) > 4096 {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return errors.New("Event query could not read its snapshot.")
		}
		current := make(map[string]struct{}, len(snapshot))
		newEvents := make([]Event, 0)
		for _, e := range snapshot {
			if !validEvent(e) {
				return errors.New("Event query returned an invalid item.")
			}
			if _, duplicated := current[e.ID]; duplicated {
				return errors.New("Event query returned duplicate IDs.")
			}
			current[e.ID] = struct{}{}
			if _, seen := previous[e.ID]; previous != nil && !seen && !e.CreatedAt.Before(baseline) {
				newEvents = append(newEvents, e)
			}
		}
		if previous == nil {
			baseline = time.Now().Truncate(time.Millisecond)
			connection(true)
		}
		previous = current
		sort.Slice(newEvents, func(i, j int) bool {
			if newEvents[i].CreatedAt.Equal(newEvents[j].CreatedAt) {
				return newEvents[i].ID < newEvents[j].ID
			}
			return newEvents[i].CreatedAt.Before(newEvents[j].CreatedAt)
		})
		for _, e := range newEvents {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err := emit(e); err != nil {
				return err
			}
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}
