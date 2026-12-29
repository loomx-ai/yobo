//go:build integration

package engine

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// Real OpenCode V2 through its native API. Opt in with
// YOBO_TEST_ENGINE=opencode and TEST_RUN='^TestRealOpencode$'.
// It spends two small requests. Without YOBO_TEST_OPENCODE_MODEL it uses the
// default model of a temporary directory.
func TestRealOpencode(t *testing.T) {
	if os.Getenv("YOBO_TEST_ENGINE") != "opencode" {
		t.Skip("set YOBO_TEST_ENGINE=opencode for a real V2 API check")
	}
	a := realHost(t)
	info, err := a.runtimes.Get("opencode")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(info.Version, "2.") || !info.Authenticated {
		t.Fatal("OpenCode V2 was not detected as ready", info)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	options, err := a.Models(ctx, "opencode")
	if err != nil || len(options) == 0 {
		t.Fatal("OpenCode models", err)
	}
	model := os.Getenv("YOBO_TEST_OPENCODE_MODEL")
	if model == "" {
		for _, option := range options {
			if option.IsDefault {
				model = option.ID
			}
		}
	}
	if model == "" {
		t.Skip("no default OpenCode model to use")
	}
	// A private directory keeps this repository's project configuration out.
	dir := t.TempDir()
	result, err := a.Execute(ctx, Input{Engine: "opencode", Model: model, Directory: dir,
		Prompt: "Reply with exactly the text OK and nothing else.", SessionTitle: "Yobo probe test"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result, "OK") {
		t.Fatal("unexpected reply", result)
	}
	// Registering Yobo's tool bridge must be accepted by the real server; the
	// execution fails before the prompt otherwise. Whether the model chooses to
	// call the tool is reported, not required.
	calls := 0
	result, err = a.Execute(ctx, Input{Engine: "opencode", Model: model, Directory: dir, SessionTitle: "Yobo probe test",
		Prompt: "Call the tool yobo_echo_text with the text hello, then reply with exactly the tool's output.",
		Tools:  []ToolSpec{{Name: "echo_text", Description: "Returns the given text.", Schema: map[string]any{"type": "object", "properties": map[string]any{"text": map[string]any{"type": "string"}}, "required": []any{"text"}}}},
		Call: func(ctx context.Context, name string, raw json.RawMessage) (string, error) {
			calls++
			return str(decode(raw), "text"), nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("tool calls: %d, reply: %q", calls, result)
	if calls > 0 && !strings.Contains(result, "hello") {
		t.Fatal("the tool was called but its output did not reach the reply", result)
	}
}
