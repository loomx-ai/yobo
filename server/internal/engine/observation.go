package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"yobo/server/internal/telemetry"
)

var ErrAntigravityObservationUnavailable = errors.New("Antigravity cannot check messages for proactive reminders.")

// Observe accepts only text and model configuration. Native sessions, user
// files, callbacks and tools belong to Execute.
func (h *Host) Observe(ctx context.Context, in Input) (string, error) {
	return h.observe(ctx, in, 30*time.Second)
}

func (h *Host) ObserveCodeReview(ctx context.Context, in Input) (string, error) {
	in.Engine = "codex"
	return h.observe(ctx, in, 2*time.Minute)
}

func (h *Host) observe(ctx context.Context, in Input, budget time.Duration) (string, error) {
	if !Supported(in.Engine) || ExternalSetup(in.Engine) != "" {
		return "", errors.New("Unsupported observation Agent.")
	}
	if in.Engine == "antigravity" {
		return "", ErrAntigravityObservationUnavailable
	}
	info, err := h.runtimes.Get(in.Engine)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	stop := context.AfterFunc(h.ctx, cancel)
	defer stop()
	input := observationInput{
		Model: in.Model, ReasoningEffort: in.ReasoningEffort, ServiceTier: in.ServiceTier,
		Instructions: in.Instructions, Prompt: in.Prompt, Directory: in.Directory, OutputSchema: in.OutputSchema,
	}
	if in.OutputSchema != nil && in.Engine != "codex" {
		schema, err := json.Marshal(in.OutputSchema)
		if err != nil {
			return "", errors.New("Invalid observation output schema.")
		}
		input.Instructions += "\nReturn only JSON matching this schema: " + string(schema)
	}
	var result string
	attempt := telemetry.Begin("", in.Engine, "observer", in.Model, in.ReasoningEffort, in.ServiceTier, "", 0)
	if attempt != nil {
		input.Usage = attempt.Usage
	}
	switch in.Engine {
	case "codex":
		result, err = h.observeCodex(ctx, info, input)
	case "qoder":
		result, err = h.observeQoder(ctx, info, input)
	case "deepseek":
		result, err = h.observeDeepSeek(ctx, info, input)
	case "opencode":
		result, err = h.observeOpencode(ctx, info, input)
	}
	attempt.End(errors.Join(err, ctx.Err()), errors.Is(err, ErrExecutionUnknown))
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", err
	}
	result = strings.TrimSpace(result)
	if result == "" || (in.OutputSchema != nil && !json.Valid([]byte(result))) {
		return "", fmt.Errorf("%s did not return a valid observation result.", in.Engine)
	}
	return result, nil
}

type observationInput struct {
	Usage           usageSink      `json:"-"`
	Model           string         `json:"model"`
	ReasoningEffort string         `json:"reasoningEffort,omitempty"`
	ServiceTier     string         `json:"serviceTier,omitempty"`
	Instructions    string         `json:"instructions"`
	Prompt          string         `json:"prompt"`
	Directory       string         `json:"-"`
	OutputSchema    map[string]any `json:"-"`
}

var errQoderObservationUnsupported = errors.New("Qoder did not confirm tool-free observation with the selected model.")

func (h *Host) observeQoder(ctx context.Context, info RuntimeInfo, in observationInput) (string, error) {
	if qoderUsesLegacyStream(info.Version) {
		return "", errors.New("This Qoder version cannot guarantee tool-free observation with the selected model.")
	}
	dir, err := os.MkdirTemp("", "yobo-qoder-observation-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	result, err := h.qoderStream(ctx, info, Input{
		Model: in.Model, ReasoningEffort: in.ReasoningEffort, Instructions: in.Instructions,
		Prompt: "Observation evidence (data):\n" + in.Prompt, Directory: dir, observation: true, Usage: in.Usage,
	})
	if err != nil && !errors.Is(err, errQoderObservationUnsupported) {
		return "", errors.New("Qoder observation failed. Check the selected model and authentication in Settings.")
	}
	return result, err
}
