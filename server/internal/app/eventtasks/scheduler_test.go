package eventtasks

import (
	"context"
	"testing"
	"time"

	"yobo/server/internal/bots"
	"yobo/server/internal/eventsource"
	"yobo/server/internal/routines"
	"yobo/server/internal/state"
)

type retrySource struct{}

func (retrySource) Run(context.Context, eventsource.Config, func(bool), func(eventsource.Event) error) error {
	return &eventsource.RetryError{Delay: time.Minute, MaxAdditionalAttempts: 1}
}

func TestListenerRetryBudgetAndGenerationFence(t *testing.T) {
	dir := t.TempDir()
	r := routines.Routine{ID: "task", BotID: "b", Enabled: true, Revision: 1, EventGeneration: 3, EventTrigger: &routines.EventTrigger{Kind: "query", Scope: "local", Workflow: "mr_review"}}
	store, err := state.Open(dir, func() state.State { return state.State{} }, func(st *state.State) error {
		r.EventTrigger.DeviceID = st.Sync.EnvironmentID
		st.Bots = []bots.Bot{{ID: "b"}}
		st.Routines = []routines.Routine{r}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	scheduler := New(t.Context(), store, Sources{}, Lifecycle{Suspended: func() bool { return false }, Wake: func() {}})
	cfg := eventConfig(r)
	event := eventsource.Event{ID: "one", Text: "Review https://github.com/team/project/pull/42", CreatedAt: time.Now()}
	for _, generation := range []int{2, 3, 3} {
		if err := scheduler.acceptTaskEvent(cfg, map[string]int{r.ID: generation}, event); err != nil {
			t.Fatal(err)
		}
		st, _ := store.ReadOnly()
		want := 0
		if generation == 3 {
			want = 1
		}
		if len(st.Occurrences) != want {
			t.Fatalf("generation %d got %d", generation, len(st.Occurrences))
		}
	}
	listener := &eventListener{}
	for i := 1; i <= 2; i++ {
		start := time.Now()
		ctx, cancel := context.WithCancel(t.Context())
		listener.cancel = cancel
		scheduler.runEventListener(ctx, cfg, listener, retrySource{})
		if listener.attempts != i || listener.stopped != (i == 2) || listener.nextTry.Before(start.Add(time.Minute)) || ctx.Err() == nil {
			t.Fatal("retry budget or delay ignored")
		}
	}
}
