//go:build integration

package engine

import (
	"context"
	"os"

	"strings"
	"testing"
	"time"
)

func TestRealQoderReasoning(t *testing.T) {
	if os.Getenv("YOBO_TEST_ENGINE") != "qoder" {
		t.Skip("set YOBO_TEST_ENGINE=qoder to check native model capabilities and reasoning configuration")
	}
	a := realHost(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	models, err := a.Models(ctx, "qoder")
	if err != nil {
		t.Fatal(err)
	}
	var selected string
	for _, model := range models {
		if requested := os.Getenv("YOBO_TEST_QODER_MODEL"); requested != "" && model.ID != requested {
			continue
		}
		hasLow, hasNone := false, false
		for _, effort := range model.ReasoningEfforts {
			hasLow = hasLow || effort.Effort == "low"
			hasNone = hasNone || effort.Effort == "none"
		}
		if hasLow && hasNone {
			selected = model.ID
			break
		}
	}
	if selected == "" {
		t.Fatal("native catalog has no model advertising both low and none")
	}
	for _, effort := range []string{"low", "none"} {
		text, err := a.Execute(ctx, Input{Engine: "qoder", Model: selected, ReasoningEffort: effort, Instructions: "Reply with exactly YOBO_REASONING_OK.", Prompt: "Reply now."})
		if err != nil || !strings.Contains(text, "YOBO_REASONING_OK") {
			t.Fatal(selected, effort, text, err)
		}
	}
	t.Log("Native model-specific capabilities, low effort and thinking off confirmed", selected)
}
