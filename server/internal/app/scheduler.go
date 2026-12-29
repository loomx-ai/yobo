package app

import (
	"context"
	"log/slog"
	"time"
)

func (a *App) observeAssistantSources(ctx context.Context) {
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			if a.store.SyncRecoveryPending() {
				continue
			}
			if err := a.connections.PollGitHubSources(ctx, now.UTC()); err != nil && ctx.Err() == nil {
				slog.Warn("Assistant source observation transaction failed")
			}
		}
	}
}

func (a *App) schedule(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.Execution.Wakeups():
		case <-tick.C:
		}
		a.Execution.EventTasks.TickEventTasks()
		if a.store.SyncRecoveryPending() || a.Execution.HostHandover() {
			continue
		}
		a.Execution.TickRoutines(time.Now())
		a.Execution.SuperviseWork(time.Now())
		a.wg.Go(a.connections.Tick)
		a.Execution.DispatchNext()
	}
}

func (a *App) reconcileRestoredReceipts(ctx context.Context) {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		a.connections.ReconcileRestoredReceipts(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (a *App) pruneDeviceUploads(now time.Time) {
	if err := a.Devices.PruneUploads(now); err != nil {
		slog.Warn("Device upload cleanup failed")
	}
}

func (a *App) maintainDeviceSync(ctx context.Context) {
	tick := time.NewTicker(5 * time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			if err := a.store.MaintainSyncLog(now); err != nil && ctx.Err() == nil {
				slog.Warn("Device sync log cleanup failed")
			}
			a.pruneDeviceUploads(now)
		}
	}
}
