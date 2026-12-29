package execution

import (
	"errors"

	"yobo/server/internal/engine"
	"yobo/server/internal/settings"
	"yobo/server/internal/state"
)

// A saved configuration and its detection request have one application order.
// Keep this coordination here so HTTP handlers cannot publish an older path
// after another handler has already saved and queued a newer configuration.
func (a *Service) SaveSettings(settings settings.Settings) error {
	a.runtimeMu.Lock()
	defer a.runtimeMu.Unlock()
	previous, _ := a.store.Snapshot()
	err := a.store.Update("settings.saved", "", "", func(st *state.State) error {
		st.Settings = settings
		return nil
	})
	if err == nil && !runtimePaths(previous.Settings).Equal(runtimePaths(settings)) {
		a.runtimes.Detect(runtimePaths(settings))
	}
	return err
}

func (a *Service) DetectRuntimes() {
	a.runtimeMu.Lock()
	defer a.runtimeMu.Unlock()
	st, _ := a.store.Snapshot()
	a.runtimes.Detect(runtimePaths(st.Settings))
}

func (a *Service) updateRuntimeKey(key string, restoring bool) {
	a.runtimeMu.Lock()
	defer a.runtimeMu.Unlock()
	if restoring && (!a.restoringKey.Load() || a.ctx.Err() != nil) {
		return
	}
	// An empty startup payload leaves environment and native credentials alone.
	if !restoring || key != "" {
		_ = a.store.Update("assistant.runtime.changed", "", "", func(st *state.State) error {
			st.Assistant.Generation++
			st.Assistant.ObservationStatus = ""
			return nil
		})
		a.runtimes.SetKey(key)
		st, _ := a.store.Snapshot()
		a.runtimes.Detect(runtimePaths(st.Settings))
	}
	a.restoringKey.Store(false)
	a.signal()
}

func (a *Service) routineRuntimePending(name string) bool {
	if a.runtimes == nil || !supportedEngine(name) {
		return false
	}
	if name == "deepseek" && a.restoringKey.Load() {
		return true
	}
	info, _ := a.runtimes.Get(name)
	return info.Status == "" || info.Status == "installing"
}

func (a *Service) selectInitialEngine(detection *engine.Detection) {
	for {
		err := detection.Wait(a.ctx)
		a.runtimeMu.Lock()
		if a.ctx.Err() != nil {
			a.runtimeMu.Unlock()
			return
		}
		if latest := a.runtimes.LatestDetection(); latest != detection {
			detection = latest
			a.runtimeMu.Unlock()
			continue
		}
		if err == nil {
			st, _ := a.store.Snapshot()
			if st.Settings.DefaultEngine == "" {
				chosen := "codex"
				for _, info := range a.runtimes.Infos() {
					// OpenCode is chosen deliberately; onboarding never selects it.
					if info.Status == "ready" && info.Engine != "opencode" && engine.ExternalSetup(info.Engine) == "" {
						chosen = info.Engine
						break
					}
				}
				_ = a.store.Update("runtime.detected", "", "", func(st *state.State) error {
					if st.Settings.DefaultEngine == "" && len(st.Bots) == 1 {
						st.Settings.DefaultEngine = chosen
						st.Bots[0].Engine = chosen
					}
					return nil
				})
			}
		}
		a.runtimeMu.Unlock()
		return
	}
}

func (a *Service) RuntimeInfos() []engine.RuntimeInfo {
	if a.runtimes == nil {
		return nil
	}
	infos := a.runtimes.Infos()
	st, _ := a.store.ReadOnly()
	for i := range infos {
		infos[i].DefaultModel = st.AgentDefaultModels[infos[i].Engine]
	}
	return infos
}

func (a *Service) recheckMigratedModels() {
	st, _ := a.store.ReadOnly()
	pending := map[string]bool{}
	for _, bot := range st.Bots {
		if bot.ModelNeedsSelection && !st.MigrationLocked(bot.ID) {
			pending[bot.Engine] = true
		}
	}
	for _, info := range a.runtimes.Infos() {
		if pending[info.Engine] && info.Status == "ready" && info.Authenticated && a.ctx.Err() == nil {
			// A failed lookup leaves the saved selection intact for the next check.
			_, _ = a.Models(a.ctx, info.Engine)
		}
	}
}

func (a *Service) PrepareRuntime(name string) error {
	if !engine.Supported(name) {
		return errors.New("Unsupported engine.")
	}
	if setup := engine.ExternalSetup(name); setup != "" {
		if _, err := a.runtimes.Get(name); err != nil {
			return errors.New(setup)
		}
		return nil
	}
	if name == "opencode" {
		// There is no managed installation for OpenCode.
		if info, _ := a.runtimes.Get(name); info.Status != "ready" {
			return errors.New("OpenCode is not installed or its version is unsupported. Install OpenCode V2, add it to PATH or set its path here.")
		}
		return nil
	}
	if !engine.SupportsInstall(name) {
		if name == "qoder" {
			return errors.New("Install Qoder CLI, add qoder.exe or qodercli.exe to PATH or set its path here.")
		}
		return errors.New("Install or update Antigravity CLI, then detect agents again.")
	}
	a.runtimes.Install(name)
	return nil
}
func (a *Service) SetRuntimeKey(key string) { a.updateRuntimeKey(key, false) }
