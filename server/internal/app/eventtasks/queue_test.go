package eventtasks

import (
	"context"
	"fmt"
	"testing"
	"time"

	"yobo/server/internal/bots"
	"yobo/server/internal/eventactions"
	"yobo/server/internal/routines"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
)

type reviewProbe struct {
	eventactions.Backend
	calls    int
	onLookup func()
}

func (p *reviewProbe) ReviewHead(_ context.Context, mr eventactions.MRRef) (eventactions.ReviewRevision, error) {
	p.calls++
	if p.onLookup != nil {
		p.onLookup()
	}
	return eventactions.ReviewRevision{MR: mr, HeadSHA: "abc", BaseSHA: "def"}, nil
}

func reviewQueue(t *testing.T, prefix int) (*Scheduler, *reviewProbe) {
	t.Helper()
	dir := t.TempDir()
	store, err := state.Open(dir, func() state.State { return state.State{} }, func(st *state.State) error {
		trigger := routines.EventTrigger{DeviceID: st.Sync.EnvironmentID, Kind: "query", Scope: "local", Workflow: "mr_review"}
		for _, id := range []string{"first", "second"} {
			st.Bots = append(st.Bots, bots.Bot{ID: id})
			st.Routines = append(st.Routines, routines.Routine{ID: id, Revision: 1, BotID: id, Enabled: true, EventTrigger: &trigger})
		}
		for i := 0; i <= prefix; i++ {
			id := "first"
			if i == prefix {
				id = "second"
			}
			st.Occurrences = append(st.Occurrences, routines.RoutineOccurrence{
				ID: fmt.Sprint(i), RoutineID: id, Revision: 1, Disposition: "pending",
				Event: &routines.EventReceipt{Trigger: trigger, Subject: fmt.Sprintf("https://github.com/team/project/pull/%d", i+1)},
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	s := New(t.Context(), store, Sources{}, Lifecycle{
		Suspended: func() bool { return false }, Wake: func() {},
		Attach: func(st *state.State, r *state.Run, src, id string) {
			r.WorkItemID = id
			st.WorkItems = append(st.WorkItems, work.WorkItem{ID: id})
		},
	})
	probe := &reviewProbe{}
	s.Actions = probe
	return s, probe
}

func TestBlockedTasksDoNotConsumeReviewBatch(t *testing.T) {
	for _, prefix := range []int{9, 10, 11} {
		t.Run(fmt.Sprint(prefix), func(t *testing.T) {
			s, probe := reviewQueue(t, prefix)
			if err := s.store.Update("migration", "", "", func(st *state.State) error {
				st.Sync.MigrationOwners = map[string]state.MigrationOwner{"first": {Phase: "frozen"}}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			s.processEventJobs(now)
			st := s.store.BusinessView()
			if probe.calls != 1 || len(st.Runs) != 1 || st.Runs[0].BotID != "second" || HasJobs(&st, now) {
				t.Fatalf("blocked prefix took a slot or woke the scheduler: lookups=%d runs=%d", probe.calls, len(st.Runs))
			}
			if err := s.store.Update("migration", "", "", func(st *state.State) error {
				delete(st.Sync.MigrationOwners, "first")
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			s.processEventJobs(now)
			if probe.calls != 1+min(prefix, 10) {
				t.Fatalf("lookups after first recovery batch: %d", probe.calls)
			}
			s.processEventJobs(now)
			st = s.store.BusinessView()
			if probe.calls != prefix+1 || len(st.Runs) != prefix+1 || HasJobs(&st, now) {
				t.Fatalf("recovered tasks should run once: lookups=%d runs=%d", probe.calls, len(st.Runs))
			}
		})
	}
}

func TestReviewRechecksEligibilityDuringLookupAndBeforeNextLookup(t *testing.T) {
	s, probe := reviewQueue(t, 1)
	probe.onLookup = func() {
		if err := s.store.Update("routine.changed", "", "", func(st *state.State) error {
			st.Routines[0].Revision++
			st.Routines[1].Enabled = false
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	s.processEventJobs(time.Now())
	st := s.store.BusinessView()
	if probe.calls != 1 || len(st.Runs) != 0 || HasJobs(&st, time.Now()) {
		t.Fatalf("stale task was resolved or dispatched: lookups=%d runs=%d", probe.calls, len(st.Runs))
	}
}

func TestReviewDoesNotResolveUnavailableOrStaleSources(t *testing.T) {
	s, probe := reviewQueue(t, 3)
	now := time.Now()
	if err := s.store.Update("routine.changed", "", "", func(st *state.State) error {
		st.Occurrences[0].Event.Trigger.DeviceID = "other-device"
		st.Occurrences[1].Event.Trigger.Scope = "different-source"
		st.Occurrences[2].Event.ResolveAfter = stamp(now.Add(time.Minute))
		st.Routines[1].ListenerStatus = routines.EventNeedsSetupStatus
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s.processEventJobs(now)
	st := s.store.BusinessView()
	if HasJobs(&st, now) || probe.calls != 0 {
		t.Fatalf("blocked tasks triggered lookups: %d", probe.calls)
	}
	if err := s.store.Update("routine.listener", "", "", func(st *state.State) error {
		st.Routines[1].ListenerStatus = "listening"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s.processEventJobs(now)
	s.processEventJobs(now.Add(time.Minute))
	st = s.store.BusinessView()
	if probe.calls != 2 || len(st.Runs) != 2 || st.Runs[0].BotID != "second" || st.Runs[1].BotID != "first" {
		t.Fatalf("expected source recovery and scheduled retry only: lookups=%d runs=%d", probe.calls, len(st.Runs))
	}
}
