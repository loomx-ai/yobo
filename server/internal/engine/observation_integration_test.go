//go:build integration

package engine

import (
	"context"
	"encoding/json"
	"os"
	"testing"
)

func TestRealObservation(t *testing.T) {
	name := os.Getenv("YOBO_TEST_ENGINE")
	if name == "" {
		t.Skip("Select the installed Agent with YOBO_TEST_ENGINE.")
	}
	dir := t.TempDir()
	runtimes := NewRuntimes(dir)
	t.Cleanup(runtimes.Close)
	credential := os.Getenv("DEEPSEEK_API_KEY")
	if credential != "" && name == "deepseek" {
		runtimes.SetKey(credential)
	}
	info := runtimes.find(t.Context(), name, os.Getenv("YOBO_TEST_ENGINE_PATH"))
	if info.Status != "ready" {
		t.Fatalf("%s observation requires the installed and authenticated Agent: %s", name, info.Status)
	}
	runtimes.entries[name] = info
	host, err := New(t.Context(), dir, runtimes)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(host.Close)
	const marker = "yobo-observation-receipt"
	answer, err := host.Observe(t.Context(), Input{
		Engine: name, Model: os.Getenv("YOBO_TEST_OBSERVATION_MODEL"),
		Instructions: "Reply with the text yobo-observation-receipt exactly.", Prompt: "This is a synthetic observation verification.",
		Tools: []ToolSpec{{Name: "test_observation_tool"}},
		Call: func(context.Context, string, json.RawMessage) (string, error) {
			panic("observation invoked caller tool")
		},
	})
	if err != nil || answer != marker {
		t.Fatalf("%s %s: reply=%q error=%v", name, info.Version, answer, err)
	}
}
