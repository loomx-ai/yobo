package engine

import (
	"errors"
	"os"
	"slices"
	"testing"
)

func TestAntigravitySeparatesBotConversations(t *testing.T) {
	cmd := antigravityACPCommand("agy", "", t.TempDir())
	i := slices.Index(cmd.Args, "--app-data-dir")
	if i < 0 || i+1 >= len(cmd.Args) || cmd.Args[i+1] != "yobo-antigravity-cli" {
		t.Fatalf("expected a private ACP data directory, got %v", cmd.Args)
	}
}

func TestAntigravityConfigurationValidationDoesNotStartNativeWork(t *testing.T) {
	h, _, log := fakeACPHost(t, "antigravity")
	ctx := codexTestContext(t)
	if err := h.ValidateModelSelection("antigravity", "model-one", "low", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(log); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("saving without a loaded catalog started an Antigravity process: %v", err)
	}
	if _, err := h.Models(ctx, "antigravity"); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.ValidateModelSelection("antigravity", "model-two", "high", ""); err != nil {
		t.Fatal(err)
	}
	if err := h.ValidateModelSelection("antigravity", "model-two", "low", ""); err == nil {
		t.Fatal("accepted a strength that the loaded catalog does not advertise")
	}
	if err := h.ValidateModelSelection("antigravity", "missing", "", ""); !errors.Is(err, ErrModelUnavailable) {
		t.Fatalf("unknown model in the loaded catalog: %v", err)
	}
	after, err := os.ReadFile(log)
	if err != nil || string(after) != string(before) {
		t.Fatalf("saving with a loaded catalog called native ACP: %v", err)
	}
	if _, err := h.Execute(ctx, Input{Engine: "antigravity", Model: "missing", Prompt: "antigravity-selection"}); !errors.Is(err, ErrModelUnavailable) {
		t.Fatalf("execution with a model that the live agent does not offer: %v", err)
	}
}

func TestAntigravityModelAndReasoningSelection(t *testing.T) {
	h, _, _ := fakeACPHost(t, "antigravity")
	ctx := codexTestContext(t)
	models, err := h.Models(ctx, "antigravity")
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 3 || models[0].Label != "Model One" || !models[0].IsDefault ||
		models[0].DefaultReasoningEffort != "high" || models[0].LegacyEffort("model-one-low") != "low" ||
		len(models[1].ReasoningEfforts) != 1 || len(models[2].ReasoningEfforts) != 0 {
		t.Fatalf("unexpected Antigravity model catalog: %+v", models)
	}
	if err := h.ValidateModelSelection("antigravity", "model-two", "low", ""); err == nil {
		t.Fatal("accepted unsupported thinking strength")
	}
	for _, selection := range []struct{ model, effort, want string }{
		{"model-one", "low", "model-one/low"},
		{"model-two", "", "model-two/high"},
		{"model-one-low", "", "model-one/low"},
		{"model-one-low", "high", "model-one/high"},
		{"", "low", "model-one/low"},
	} {
		reply, err := h.Execute(ctx, Input{Engine: "antigravity", Model: selection.model, ReasoningEffort: selection.effort, Prompt: "antigravity-selection"})
		if err != nil || reply != selection.want {
			t.Fatalf("model=%q effort=%q: reply=%q, err=%v", selection.model, selection.effort, reply, err)
		}
	}
}

func TestAntigravityFollowupSelectsModelOnSameSession(t *testing.T) {
	h, _, _ := fakeACPHost(t, "antigravity")
	updates := make(chan Followup, 1)
	updates <- Followup{Prompt: "antigravity-selection", Selection: &ModelSelection{Model: "model-two", ReasoningEffort: "high"}}
	sessions := 0
	reply, err := h.Execute(codexTestContext(t), Input{Engine: "antigravity", Prompt: "first", Model: "model-one", ReasoningEffort: "low",
		Followups: updates, Native: func(string) { sessions++ }})
	if err != nil || reply != "model-two/high" || sessions != 1 {
		t.Fatalf("got %q across %d sessions: %v", reply, sessions, err)
	}
}
