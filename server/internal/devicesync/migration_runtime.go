package devicesync

import (
	"context"
	"errors"
	"slices"
	"strings"

	"yobo/server/internal/bots"
	"yobo/server/internal/engine"
	"yobo/server/internal/state"
)

type migrationRuntimeProbe struct {
	Engine string `json:"engine"`
	Model  string `json:"model,omitempty"`
}

type migrationModel struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type migrationRuntimeChoices struct {
	Engine  string           `json:"engine"`
	Model   string           `json:"model,omitempty"`
	Agents  []string         `json:"agents,omitempty"`
	Models  []migrationModel `json:"models,omitempty"`
	Default string           `json:"default,omitempty"`
}

var errMigrationRuntimeChanged = errors.New("migration_runtime_changed")

func validMigrationModel(id string) bool {
	return len(id) <= 200 && strings.TrimSpace(id) == id && !strings.ContainsAny(id, "\r\n\x00")
}

func (h *Host) migrationRuntimeChoices(ctx context.Context, st *state.State, probe migrationRuntimeProbe) (*migrationRuntimeChoices, error) {
	if len(h.exec.RuntimeInfos()) == 0 {
		return nil, nil
	}
	ready := h.groupAgents()
	if !slices.Contains(ready, probe.Engine) {
		if len(ready) == 0 {
			return nil, errors.New("migration_no_usable_agent")
		}
		preferred := st.Settings.DefaultEngine
		if !slices.Contains(ready, preferred) {
			preferred = ready[0]
		}
		return &migrationRuntimeChoices{Engine: probe.Engine, Agents: ready, Default: preferred}, nil
	}
	if probe.Model == "" {
		return nil, nil
	}
	models, err := h.exec.Models(ctx, probe.Engine)
	if err != nil {
		return nil, errors.New("migration_models_unavailable")
	}
	choices := &migrationRuntimeChoices{Engine: probe.Engine, Model: probe.Model}
	for _, option := range models {
		if option.MatchesID(probe.Model) {
			return nil, nil
		}
		if option.ID == "" || !validMigrationModel(option.ID) {
			continue
		}
		label := option.Label
		if label == "" || len(label) > 200 {
			label = option.ID
		}
		choices.Models = append(choices.Models, migrationModel{ID: option.ID, Label: label})
		if option.IsDefault && choices.Default == "" {
			choices.Default = option.ID
		}
	}
	if len(choices.Models) == 0 {
		return nil, errors.New("migration_models_unavailable")
	}
	return choices, nil
}

func (choices *migrationRuntimeChoices) selection(engine, model string) (*state.MigrationRuntime, bool) {
	switch {
	case choices == nil:
		return nil, engine == "" && model == ""
	case len(choices.Agents) != 0:
		if model == "" && slices.Contains(choices.Agents, engine) {
			return &state.MigrationRuntime{Engine: engine}, true
		}
	case engine == "" && slices.ContainsFunc(choices.Models, func(option migrationModel) bool { return option.ID == model }):
		return &state.MigrationRuntime{Engine: choices.Engine, Model: model, SetDefault: model != choices.Default}, true
	}
	return nil, false
}

func (h *Host) validateMigrationRuntime(ctx context.Context, original bots.Bot, selection *state.MigrationRuntime) error {
	if selection == nil {
		return nil
	}
	ready := h.groupAgents()
	if !slices.Contains(ready, selection.Engine) {
		return errMigrationRuntimeChanged
	}
	if selection.Engine != original.Engine && selection.Model == "" {
		return nil
	}
	if selection.Engine != original.Engine || original.Model == "" || selection.Model == "" || selection.Model == original.Model {
		return state.ErrSyncConflict
	}
	options, err := h.exec.Models(ctx, selection.Engine)
	if err != nil || !slices.ContainsFunc(options, func(option engine.ModelOption) bool { return option.MatchesID(selection.Model) }) {
		return errMigrationRuntimeChanged
	}
	return nil
}
