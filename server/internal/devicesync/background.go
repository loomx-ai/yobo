package devicesync

import (
	"maps"
	"slices"

	"yobo/server/internal/state"
)

type BackgroundPlan struct {
	EnvironmentID string              `json:"environmentId"`
	Harnesses     []BackgroundHarness `json:"harnesses"`
	Directories   []string            `json:"directories"`
}

type BackgroundHarness struct {
	Name                    string `json:"name"`
	Program                 string `json:"program,omitempty"`
	ForegroundAuthenticated bool   `json:"foregroundAuthenticated,omitempty"`
}

type BackgroundReport struct {
	EnvironmentID string            `json:"environmentId"`
	Harnesses     map[string]string `json:"harnesses"`
	Directories   []string          `json:"directories"`
}

func (h *Host) backgroundPlan() BackgroundPlan {
	authenticated := make(map[string]bool)
	for _, info := range h.exec.RuntimeInfos() {
		authenticated[info.Engine] = info.Authenticated
	}
	var plan BackgroundPlan
	_ = h.store.ReadSync(func(read state.SyncReader) error {
		st := read.State
		plan.EnvironmentID = st.Sync.EnvironmentID
		programs := map[string]string{
			"codex": st.Settings.CodexPath, "deepseek": st.Settings.DeepSeekPath,
			"qoder": st.Settings.QoderPath, "antigravity": st.Settings.AntigravityPath,
			"opencode": st.Settings.OpencodePath,
		}
		for name := range authenticated {
			if _, exists := programs[name]; !exists {
				programs[name] = st.Settings.ACPPaths[name]
			}
		}
		selected := map[string]bool{st.Settings.DefaultEngine: true}
		bots := make(map[string]bool, len(st.Bots))
		directories := map[string]struct{}{st.Settings.Workdir: {}}
		for _, bot := range st.Bots {
			bots[bot.ID] = true
			selected[bot.Engine] = true
		}
		for _, conversation := range st.Conversations {
			if bots[conversation.BotID] {
				directories[conversation.Workdir] = struct{}{}
			}
		}
		for _, routine := range st.Routines {
			if routine.Enabled && !routine.Deleted && bots[routine.BotID] {
				directories[routine.Workdir] = struct{}{}
			}
		}
		delete(directories, "")
		plan.Directories = slices.Sorted(maps.Keys(directories))
		for _, name := range slices.Sorted(maps.Keys(programs)) {
			if selected[name] || programs[name] != "" {
				plan.Harnesses = append(plan.Harnesses, BackgroundHarness{Name: name, Program: programs[name], ForegroundAuthenticated: authenticated[name]})
			}
		}
		return nil
	})
	return plan
}
