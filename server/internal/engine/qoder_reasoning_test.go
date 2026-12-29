package engine

import (
	"reflect"

	"testing"
)

func TestQoderReasoningCatalog(t *testing.T) {
	a, _, _ := fakeACPHost(t, "qoder")
	models, err := a.Models(codexTestContext(t), "qoder")
	if err != nil || len(models) != 3 {
		t.Fatal(models, err)
	}
	if !models[0].IsDefault || len(models[0].ReasoningEfforts) != 0 {
		t.Fatal("default Auto must not inherit another model's reasoning options", models[0])
	}
	for i, want := range map[int][]string{1: {"high", "low", "none"}, 2: {"high", "max"}} {
		got := []string{}
		for _, effort := range models[i].ReasoningEfforts {
			got = append(got, effort.Effort)
		}
		if !reflect.DeepEqual(got, want) || models[i].DefaultReasoningEffort != "high" {
			t.Fatal("lost per-model native reasoning capabilities", models[i])
		}
	}
	for _, choice := range []struct {
		model, effort string
		valid         bool
	}{
		{"model-one", "low", true}, {"model-one", "none", true}, {"model-two", "max", true},
		{"model-two", "none", false}, {"model-one", "max", false}, {"auto", "high", false}, {"", "high", false},
	} {
		err := a.ValidateModelSelection("qoder", choice.model, choice.effort, "")
		if (err == nil) != choice.valid {
			t.Fatal(choice, err)
		}
	}
}

func TestQoderReasoningPerExecution(t *testing.T) {
	a, _, logPath := fakeACPHost(t, "qoder")
	for _, choice := range []struct {
		model, effort string
		valid         bool
	}{
		{"model-one", "low", true}, {"model-one", "none", true}, {"model-two", "max", true},
		{"model-one", "", true}, {"model-two", "none", false},
	} {
		got, err := a.Execute(codexTestContext(t), Input{Engine: "qoder", Model: choice.model, ReasoningEffort: choice.effort, Instructions: "done", Prompt: "quick"})
		if choice.valid && (err != nil || got != "done") {
			t.Fatal(choice, got, err)
		}
		if !choice.valid && err == nil {
			t.Fatal("unsupported effort reached the prompt", choice)
		}
	}
	// Configuration is sent after selecting the model, before starting its prompt,
	// with no process-wide flag or mutation of another session's default.
	models, efforts := map[string]string{}, map[string]string{}
	prompts := 0
	for _, m := range acpLog(t, logPath) {
		p := decode(m.Params)
		sid := str(p, "sessionId")
		switch m.Method {
		case "session/set_model":
			models[sid] = str(p, "modelId")
		case "session/set_config_option":
			if models[sid] == "" || str(p, "configId") != "reasoning_effort" {
				t.Fatal("reasoning configured before its model or with a different scope", string(m.Params))
			}
			efforts[sid] = str(p, "value")
		case "session/prompt":
			prompts++
		}
	}
	values := []string{}
	for _, value := range efforts {
		values = append(values, value)
	}
	if prompts != 4 || len(efforts) != 3 {
		t.Fatal("default or unsupported efforts changed execution", prompts, values)
	}
}
