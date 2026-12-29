package execution

import (
	"context"
	"encoding/json"
	"log"
	"slices"
	"strings"

	"yobo/server/internal/bots"
	"yobo/server/internal/engine"
	"yobo/server/internal/settings"
	"yobo/server/internal/state"
	"yobo/server/internal/telemetry"
)

func newRuntimes(dir string) *engine.RuntimeManager { return engine.NewRuntimes(dir) }
func supportedEngine(name string) bool              { return engine.Supported(name) }

func runtimePaths(settings settings.Settings) engine.Paths {
	return engine.Paths{
		CodexPath: settings.CodexPath, DeepSeekPath: settings.DeepSeekPath,
		QoderPath: settings.QoderPath, AntigravityPath: settings.AntigravityPath,
		OpencodePath: settings.OpencodePath,
		ACPPaths:     settings.ACPPaths,
	}
}

func (a *Service) engineApproval(r state.Run) func(context.Context, string, json.RawMessage) error {
	return func(ctx context.Context, name string, raw json.RawMessage) error {
		if runApprovalMode(r) == "full" {
			return ctx.Err()
		}
		tool := engine.NativePermission(name, raw)
		if r.Engine == "qoder" && r.Role == "router" {
			// Showing a Yobo question is part of the conversation, not an operation to approve.
			if tool == "mcp__yobo__ask_user" {
				return ctx.Err()
			}
		}
		// The native permission permits entry into our gate, not external writes.
		// Connector writes only prepare a frozen intent here. Keeping their real
		// human decision in the dispatcher avoids a duplicate blocking approval
		// and prevents native requests leaking raw mail into generic Approvals.
		if a.connectors != nil {
			if strings.HasPrefix(tool, "mcp__yobo__app_") {
				return a.connectors.AllowNativeProposal(ctx, r, strings.TrimPrefix(tool, "mcp__yobo__"))
			}
		}
		return a.waitApproval(ctx, r, name, raw, "")
	}
}
func schema(properties object, required ...string) object {
	return object{"type": "object", "properties": properties, "required": append([]string{}, required...), "additionalProperties": false}
}
func field(description string) object { return object{"type": "string", "description": description} }
func (a *Service) executeEngine(ctx context.Context, in engine.Input) (string, error) {
	if a.execute != nil {
		return a.execute(ctx, in)
	}
	return a.engines.Execute(ctx, in)
}
func (a *Service) Models(ctx context.Context, name string) ([]engine.ModelOption, error) {
	epoch := telemetry.Epoch()
	if epoch != 0 {
		telemetry.Count("runtime", telemetry.Engine(name), "model_list_started")
	}
	models, err := a.engines.Models(ctx, name)
	if epoch != 0 && telemetry.Epoch() == epoch {
		result := "model_list_ok"
		if ctx.Err() != nil {
			result = "model_list_cancelled"
		} else if err != nil {
			result = "model_list_failed"
		}
		telemetry.Count("runtime", telemetry.Engine(name), result)
	}
	if err != nil {
		return nil, err
	}
	st, _ := a.store.ReadOnly()
	canRelease := func(st *state.State, bot bots.Bot) bool {
		return bot.Engine == name && bot.ModelNeedsSelection && !st.MigrationLocked(bot.ID) &&
			slices.ContainsFunc(models, func(option engine.ModelOption) bool { return option.MatchesID(bot.Model) })
	}
	if slices.ContainsFunc(st.Bots, func(bot bots.Bot) bool { return canRelease(&st, bot) }) {
		if err := a.store.Update("bot.model.available", "", "", func(current *state.State) error {
			for i := range current.Bots {
				bot := &current.Bots[i]
				if canRelease(current, *bot) {
					bot.ModelNeedsSelection = false
				}
			}
			return nil
		}); err != nil {
			log.Printf("could not clear the migrated Bot model hold: %v", err)
		} else {
			a.signal()
		}
	}
	preferred := st.AgentDefaultModels[name]
	if preferred != "" && slices.ContainsFunc(models, func(model engine.ModelOption) bool { return model.MatchesID(preferred) }) {
		for i := range models {
			models[i].IsDefault = models[i].MatchesID(preferred)
			if effort := models[i].LegacyEffort(preferred); effort != "" {
				models[i].DefaultReasoningEffort = effort
			}
		}
	}
	return models, nil
}
