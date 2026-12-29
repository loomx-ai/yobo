package execution

import (
	"context"
	"sync"
	"sync/atomic"

	"yobo/server/internal/app/assistant"
	"yobo/server/internal/app/connections"
	"yobo/server/internal/app/dingtalkchannel"
	"yobo/server/internal/app/eventtasks"
	"yobo/server/internal/chat"
	"yobo/server/internal/connectors"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/engine"
	"yobo/server/internal/routines"
	"yobo/server/internal/secrets"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
)

type Service struct {
	hostHandover     atomic.Bool
	handoffReader    func(context.Context, string, state.SyncReferenceInput) (string, error)
	PeerBots         func(state.SyncDevice) ([]state.PeerBot, bool)
	Assistant        *assistant.Service
	dingtalk         *dingtalkchannel.Service
	connectors       *connections.Service
	skills           connectors.SkillCatalog
	store            *state.Store
	dataDir          string
	holidays         *routines.Calendar
	runtimes         *engine.RuntimeManager
	runtimeMu        sync.Mutex
	restoringKey     atomic.Bool
	engines          *engine.Host
	ctx              context.Context
	mu               sync.Mutex
	active           map[string]context.CancelFunc
	liveInputs       map[string]*runInbox
	foregroundStreak int
	execute          func(context.Context, engine.Input) (string, error)
	wake             chan struct{}
	wg               sync.WaitGroup
	replies          chat.Replies
	EventTasks       *eventtasks.Scheduler
}

const eventWorkSource = work.SourceEventTask

func (a *Service) eventLifecycle() eventtasks.Lifecycle {
	return eventtasks.Lifecycle{Attach: attachWork, Finish: setRunState, CancelUnstarted: cancelUnstarted, Suspended: a.HostHandover, Wake: a.signal}
}

func New(ctx context.Context, dir string, store *state.Store, runtimes *engine.RuntimeManager, engines *engine.Host, sources eventtasks.Sources) *Service {
	a := &Service{store: store, dataDir: dir, ctx: ctx, active: map[string]context.CancelFunc{}, wake: make(chan struct{}, 1), runtimes: runtimes, engines: engines, holidays: routines.NewCalendar(dir)}
	a.EventTasks = eventtasks.New(ctx, store, sources, a.eventLifecycle())
	return a
}

// SetHandoffReader is called before queued work can start.
func (a *Service) SetHandoffReader(read func(context.Context, string, state.SyncReferenceInput) (string, error)) {
	a.handoffReader = read
}

func (a *Service) Connect(vault *secrets.Vault, client *dingtalk.Client) (*connections.Service, *dingtalkchannel.Service) {
	a.connectors = newConnectorService(a, vault)
	a.dingtalk = a.newChannel(vault, client)
	return a.connectors, a.dingtalk
}

func (a *Service) Start(desktopKey <-chan string) {
	st, _ := a.store.Snapshot()
	detection := a.runtimes.Detect(runtimePaths(st.Settings))
	a.restoringKey.Store(desktopKey != nil)
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		if desktopKey != nil {
			select {
			case key := <-desktopKey:
				a.updateRuntimeKey(key, true)
			case <-a.ctx.Done():
				return
			}
		}
		a.selectInitialEngine(detection)
		a.signal()
		a.recheckMigratedModels()
	}()
	a.wg.Add(1)
	go a.refreshRoutineHolidays()
}

func (a *Service) Wakeups() <-chan struct{} { return a.wake }
func (a *Service) Wait() {
	a.EventTasks.Wait()
	a.wg.Wait()
}
func (a *Service) AssistantReady() bool { return !a.restoringKey.Load() }

func (a *Service) WithMigrationExecution(check func(func(string) bool) error) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return check(func(id string) bool { return a.active[id] != nil })
}
