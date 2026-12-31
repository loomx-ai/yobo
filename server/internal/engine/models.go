package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"time"
)

type ModelOption struct {
	ID                     string             `json:"id"`
	AliasID                string             `json:"aliasId,omitempty"`
	Label                  string             `json:"label"`
	IsDefault              bool               `json:"isDefault,omitempty"`
	ReasoningEfforts       []ReasoningOption  `json:"reasoningEfforts,omitempty"`
	DefaultReasoningEffort string             `json:"defaultReasoningEffort,omitempty"`
	FastServiceTier        string             `json:"fastServiceTier,omitempty"`
	ServiceTiers           []ModelServiceTier `json:"serviceTiers,omitempty"`
}

type ModelServiceTier struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

type ReasoningOption struct {
	Effort        string `json:"reasoningEffort"`
	Description   string `json:"description"`
	NativeModelID string `json:"nativeModelId,omitempty"`
}

func (option ModelOption) MatchesID(id string) bool {
	return id != "" && (option.ID == id || option.AliasID == id || option.LegacyEffort(id) != "")
}

func (option ModelOption) LegacyEffort(id string) string {
	for _, reasoning := range option.ReasoningEfforts {
		if reasoning.NativeModelID != "" && reasoning.NativeModelID == id {
			return reasoning.Effort
		}
	}
	return ""
}

var ErrModelUnavailable = errors.New("This model is unavailable. Reopen the model picker and select another model.")
var errUnsupportedEffort = errors.New("This model does not support the selected reasoning effort. Select another option.")
var errUnsupportedTier = errors.New("This model does not support the selected speed mode. Select another option.")

func (a *Host) ValidateModelSelection(engine, model, effort, tier string) error {
	if model == "" && effort == "" && tier == "" {
		return nil
	}
	if effort != "" && ((engine != "codex" && engine != "qoder" && engine != "antigravity") ||
		len(effort) > 64 || strings.ContainsAny(effort, "\r\n\x00")) {
		return errors.New("This Agent does not support the selected reasoning effort.")
	}
	if tier != "" && (engine != "codex" || len(tier) > 64 || strings.ContainsAny(tier, "\r\n\x00")) {
		return errUnsupportedTier
	}
	options := a.runtimes.cachedModels(engine)
	if options == nil {
		return nil
	}
	for _, option := range options {
		if !option.MatchesID(model) && !(model == "" && option.IsDefault) {
			continue
		}
		if effort != "" && !slices.ContainsFunc(option.ReasoningEfforts, func(supported ReasoningOption) bool {
			return supported.Effort == effort
		}) {
			return errUnsupportedEffort
		}
		if tier != "" && !slices.ContainsFunc(option.ServiceTiers, func(supported ModelServiceTier) bool {
			return supported.ID == tier
		}) {
			return errUnsupportedTier
		}
		return nil
	}
	if model != "" {
		return ErrModelUnavailable
	}
	if effort != "" {
		return errUnsupportedEffort
	}
	return errUnsupportedTier
}

func (m *RuntimeManager) cachedModels(engine string) []ModelOption {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.modelCatalogs[engine]
}

// Native setting updates treat omitted fields as "keep the previous value".
// Resolve resets against the same catalog that supplied the picker.
func (m *RuntimeManager) resolveSelection(engine string, selection ModelSelection) ModelSelection {
	for _, option := range m.cachedModels(engine) {
		if selection.Model == "" {
			if !option.IsDefault {
				continue
			}
			selection.Model = option.ID
		} else if selection.Model != option.ID && selection.Model != option.AliasID {
			continue
		}
		if selection.ReasoningEffort == "" {
			selection.ReasoningEffort = option.DefaultReasoningEffort
		}
		break
	}
	return selection
}

func (a *Host) Models(ctx context.Context, engine string) ([]ModelOption, error) {
	if !Supported(engine) {
		return nil, errors.New("Unsupported engine.")
	}
	m := a.runtimes
	m.mu.Lock()
	scan, scanning := m.latestDetection, m.detection != nil
	before := m.entries[engine]
	m.mu.Unlock()

	models, err := a.loadModels(ctx, engine)
	if err != nil || scanning {
		return models, err
	}
	snapshot := slices.Clone(models)
	for i := range snapshot {
		snapshot[i].ReasoningEfforts = slices.Clone(models[i].ReasoningEfforts)
		snapshot[i].ServiceTiers = slices.Clone(models[i].ServiceTiers)
	}
	m.mu.Lock()
	if m.latestDetection == scan && m.entries[engine] == before {
		if m.modelCatalogs == nil {
			m.modelCatalogs = make(map[string][]ModelOption)
		}
		m.modelCatalogs[engine] = snapshot
	}
	m.mu.Unlock()
	return models, nil
}

func (a *Host) loadModels(ctx context.Context, engine string) ([]ModelOption, error) {
	info, err := a.runtimes.Get(engine)
	if err != nil {
		return nil, err
	}
	if engine == "opencode" {
		return a.opencodeModels(ctx, info)
	}
	if cursorLocal(info) {
		if model := strings.TrimSpace(os.Getenv("CURSOR_MODEL")); model != "" {
			return []ModelOption{{ID: model, Label: model, IsDefault: true}}, nil
		}
		return []ModelOption{}, nil
	}
	if engine == "deepseek" {
		// These are Harness model IDs, not an account access check.
		_, preferred := deepseekRoute(info, a.runtimes.credential(), "")
		return []ModelOption{{ID: "deepseek-flash", Label: "DeepSeek-V4.1-Flash", IsDefault: preferred == "deepseek-flash"},
			{ID: "deepseek-v4-pro", Label: "DeepSeek-V4-Pro"},
			{ID: "deepseek-v4-flash", Label: "DeepSeek-V4-Flash", IsDefault: preferred == "deepseek-v4-flash"}}, nil
	}
	if engine == "qoder" || engine == "antigravity" || ExternalSetup(engine) != "" {
		return a.acpModels(ctx, engine, info)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	server, err := a.sharedCodex(ctx, info)
	if err != nil {
		return nil, err
	}
	client := server.client
	raw, err := client.Call(ctx, "config/read", object{"includeLayers": false})
	if err != nil {
		return nil, err
	}
	var configuration struct {
		Config object `json:"config"`
	}
	if err = json.Unmarshal(raw, &configuration); err != nil {
		return nil, err
	}
	configured := str(configuration.Config, "model")
	if model := str(obj(obj(configuration.Config, "profiles"), str(configuration.Config, "profile")), "model"); model != "" {
		configured = model
	}
	options := []ModelOption{}
	hidden := map[string]ModelOption{}
	seen := map[string]bool{}
	cursors := map[string]bool{}
	var cursor *string
	for {
		raw, err := client.Call(ctx, "model/list", object{"cursor": cursor, "limit": 100, "includeHidden": true})
		if err != nil {
			return nil, err
		}
		var page struct {
			Data []struct {
				ID                     string             `json:"id"`
				DisplayName            string             `json:"displayName"`
				Hidden                 bool               `json:"hidden"`
				IsDefault              bool               `json:"isDefault"`
				ReasoningEfforts       []ReasoningOption  `json:"supportedReasoningEfforts"`
				DefaultReasoningEffort string             `json:"defaultReasoningEffort"`
				ServiceTiers           []ModelServiceTier `json:"serviceTiers"`
			} `json:"data"`
			NextCursor *string `json:"nextCursor"`
		}
		if err = json.Unmarshal(raw, &page); err != nil {
			return nil, err
		}
		for _, row := range page.Data {
			if row.ID == "" || seen[row.ID] {
				continue
			}
			if row.DisplayName == "" {
				row.DisplayName = row.ID
			}
			if configured != "" {
				row.IsDefault = row.ID == configured
			}
			option := ModelOption{ID: row.ID, Label: row.DisplayName, IsDefault: row.IsDefault, ReasoningEfforts: row.ReasoningEfforts, DefaultReasoningEffort: row.DefaultReasoningEffort}
			for _, tier := range row.ServiceTiers {
				if tier.ID == "" || tier.ID == "default" {
					continue
				}
				option.ServiceTiers = append(option.ServiceTiers, tier)
				if option.FastServiceTier == "" && (tier.ID == "priority" || strings.EqualFold(tier.Name, "fast")) {
					option.FastServiceTier = tier.ID
				}
			}
			if row.Hidden && row.ID != configured {
				hidden[row.ID] = option
				continue
			}
			seen[row.ID] = true
			options = append(options, option)
		}
		cursor = page.NextCursor
		if cursor == nil || *cursor == "" {
			for index, option := range options {
				short, prefixed := strings.CutPrefix(option.ID, "codex/")
				alias, found := hidden[short]
				if prefixed && found && !seen[short] && !strings.Contains(short, "/") &&
					alias.Label == option.Label && alias.DefaultReasoningEffort == option.DefaultReasoningEffort &&
					slices.Equal(alias.ReasoningEfforts, option.ReasoningEfforts) && slices.Equal(alias.ServiceTiers, option.ServiceTiers) {
					options[index].AliasID = short
				}
			}
			// The configured model can be usable before it appears in model/list.
			// Preserve the choice without inventing capabilities absent from the catalog.
			if configured != "" && !seen[configured] {
				options = append([]ModelOption{{ID: configured, Label: configured, IsDefault: true}}, options...)
			}
			return options, nil
		}
		if cursors[*cursor] {
			return nil, errors.New("The engine returned a repeated model-list page.")
		}
		cursors[*cursor] = true
	}
}
