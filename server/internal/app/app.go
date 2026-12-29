package app

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"yobo/server/internal/app/assistant"
	"yobo/server/internal/app/connections"
	"yobo/server/internal/app/dingtalkchannel"
	"yobo/server/internal/app/execution"
	"yobo/server/internal/devicesync"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/engine"
	"yobo/server/internal/httpapi"
	"yobo/server/internal/secrets"
	"yobo/server/internal/state"
)

type App struct {
	Devices       *devicesync.Host
	ctx           context.Context
	Execution     *execution.Service
	connections   *connections.Service
	channel       *dingtalkchannel.Service
	runtimes      *engine.RuntimeManager
	engines       *engine.Host
	assistantSync *assistant.Coordinator
	store         *state.Store
	cancel        context.CancelFunc
	wg            sync.WaitGroup
	closeOnce     sync.Once
}

func New(dir, workdir string, desktopKey <-chan string) (*App, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if workdir == "" {
		workdir = filepath.Join(dir, "workspace")
	}
	if err = os.MkdirAll(workdir, 0755); err != nil {
		return nil, err
	}
	store, err := OpenStore(dir, workdir)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	a := &App{ctx: ctx, store: store, cancel: cancel, runtimes: engine.NewRuntimes(filepath.Join(dir, "runtimes"))}
	defer func() {
		if err != nil {
			a.Close()
		}
	}()
	// Cancelling the scheduler must leave the transport alive long enough
	// for each active turn to send its interrupt and receive the reply.
	if a.engines, err = engine.New(context.WithoutCancel(ctx), dir, a.runtimes); err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Join(dir, "files"), 0700); err != nil {
		return nil, err
	}
	a.Execution = execution.New(ctx, dir, store, a.runtimes, a.engines, eventSources(dir, a.runtimes, a.engines))
	a.Execution.Assistant = assistant.New(store, a.engines.Observe)
	vault := &secrets.Vault{Store: secrets.Keyring{Service: fmt.Sprintf("ai.loomx.yobo.connectors.%x", sha256.Sum256([]byte(dir)))}}
	a.Devices = devicesync.New(ctx, store, vault.Store, a.Execution)
	a.Devices.DataDir = dir
	if err = a.Devices.InitGroup(); err != nil {
		return nil, err
	}
	a.pruneDeviceUploads(time.Now())
	a.Execution.SetHandoffReader(a.Devices.ReadWorkReference)
	a.Execution.PeerBots = a.Devices.PeerBots
	a.Devices.Bots = a.Execution.BotCommands()
	a.connections, a.channel = a.Execution.Connect(vault, dingtalk.NewClient())
	a.Devices.Connections = a.connections
	a.Devices.DingTalk = a.channel
	if err = a.connections.RestoreAssistantOwner(); err != nil {
		return nil, err
	}
	a.assistantSync = assistant.NewCoordinator(store, a.connections.AssistantGateway)
	if err = a.connections.ExpireLegacyAccounts(); err != nil {
		return nil, err
	}
	a.Execution.Start(desktopKey)
	a.channel.Start()
	a.wg.Go(func() { a.schedule(ctx) })
	a.wg.Go(func() { a.maintainDeviceSync(ctx) })
	a.wg.Go(func() { a.reconcileRestoredReceipts(ctx) })
	a.wg.Go(func() {
		a.Execution.Assistant.Run(ctx, func() bool { return !store.SyncRecoveryPending() && a.Execution.AssistantReady() })
	})
	a.wg.Go(func() { a.observeAssistantSources(ctx) })
	a.wg.Go(func() { a.assistantSync.Run(ctx) })
	return a, nil
}

func (a *App) Handler(token, host, devOrigin, staticDir string) http.Handler {
	api := httpapi.New(a.ctx, a.store, a.Execution, a.Execution.EventTasks, a.Execution.BotCommands(), a.connections, a.channel)
	api.Assistant = a.Execution.Assistant
	api.AssistantSync = a.assistantSync
	api.Devices = a.Devices
	return api.Handler(token, host, devOrigin, staticDir)
}

func (a *App) ReportReadiness() { a.runtimes.ReportReadiness() }

func (a *App) StartDeviceGroup() {
	a.wg.Go(func() { a.Devices.RunGroup(a.ctx) })
	migrations := a.Devices.MigrationCoordinator()
	a.wg.Go(func() { migrations.Run(a.ctx) })
}

func (a *App) Close() {
	a.closeOnce.Do(func() {
		if a.connections != nil {
			a.connections.Account().Close()
		}
		a.cancel()
		var stopEngines func()
		if a.engines != nil {
			// Leave time to reap an unresponsive process and commit the final
			// run states before the desktop's shutdown deadline.
			stopEngines = sync.OnceFunc(a.engines.Close)
			timer := time.AfterFunc(2*time.Second, stopEngines)
			defer timer.Stop()
		}
		if a.channel != nil {
			a.channel.Close()
		}
		a.runtimes.Close()
		a.wg.Wait()
		if a.Execution != nil {
			a.Execution.Wait()
		}
		if stopEngines != nil {
			stopEngines()
		}
		a.store.Close()
	})
}
