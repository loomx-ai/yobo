package eventtasks

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sync"
	"time"

	"yobo/server/internal/engine"
	"yobo/server/internal/eventactions"
	dingevents "yobo/server/internal/eventapps/dingtalk"
	"yobo/server/internal/eventsource"
	"yobo/server/internal/productcopy"
	"yobo/server/internal/routines"
	"yobo/server/internal/state"
)

// Lifecycle lets the scheduler record work and its outcome in the caller's
// transaction. It never starts a Run or acquires an execution slot.
type Lifecycle struct {
	Attach          func(*state.State, *state.Run, string, string)
	Finish          func(*state.State, *state.Run, string, string, string, error)
	CancelUnstarted func(*state.State, string, string)
	Suspended       func() bool
	Wake            func()
}

type Sources struct {
	Adapters map[string]eventsource.Adapter
	Workers  map[string]eventsource.Worker
	DingTalk *dingevents.App
	Actions  eventactions.Backend
	Review   func(context.Context, engine.Input) (string, error)
}

type Scheduler struct {
	Sources
	ctx              context.Context
	store            *state.Store
	life             Lifecycle
	eventMu          sync.Mutex
	wg               sync.WaitGroup
	eventListeners   map[listenerKey]*eventListener
	dingProbeRunning bool
	dingProbeAfter   time.Time
	eventJobsRunning bool
	receiptCursors   map[string]string
}

func New(ctx context.Context, store *state.Store, sources Sources, life Lifecycle) *Scheduler {
	return &Scheduler{ctx: ctx, store: store, Sources: sources, life: life, eventListeners: make(map[listenerKey]*eventListener)}
}

// Wait drains listeners, background reviews and account probes after the
// caller cancels the scheduler context and stops its tick loop.
func (a *Scheduler) Wait() {
	if a != nil {
		a.wg.Wait()
	}
}

func (a *Scheduler) WithListenersPaused(f func() error) error {
	if a == nil {
		return f()
	}
	a.eventMu.Lock()
	defer a.eventMu.Unlock()
	return f()
}
func (a *Scheduler) ListenerCount() int {
	a.eventMu.Lock()
	defer a.eventMu.Unlock()
	return len(a.eventListeners)
}
func automaticCopy(english, language string) string { return productcopy.Text(language, english) }
func routine(st *state.State, id string) *routines.Routine {
	for i := range st.Routines {
		if st.Routines[i].ID == id {
			return &st.Routines[i]
		}
	}
	return nil
}
func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}
func instant(s string) time.Time { t, _ := time.Parse(time.RFC3339Nano, s); return t }
func commandDigest(kind string, v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(append([]byte(kind), b...))
	return hex.EncodeToString(sum[:])
}

func (a *Scheduler) DingTalkApp() *dingevents.App {
	if a == nil {
		return nil
	}
	return a.DingTalk
}
