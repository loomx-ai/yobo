package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

type acpContract struct {
	Model                 string
	Legacy, Config, Close bool
}

func testExternalACP(t *testing.T, name, binary string, args []string, contract acpContract) {
	t.Helper()
	profile, err := json.Marshal(contract)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("YOBO_TEST_ACP_PROFILE", string(profile))
	if !Supported(name) || executables[name] != binary || !SupportsInstall(name) || !slices.Contains(engines, name) {
		t.Fatal("incorrect runtime registration", name)
	}
	host, info, logPath := fakeACPHost(t, name)
	ctx := codexTestContext(t)
	if probe := host.runtimes.Probe(ctx, name, info.Path); probe.Status != "ready" || probe.AuthMode != "cli" {
		t.Fatal(probe)
	}
	if name != "claude" && name != "mimo" {
		if err := os.Truncate(logPath, 0); err != nil {
			t.Fatal(err)
		}
	}
	catalog, err := host.Models(ctx, name)
	if err != nil || len(catalog) != 1 || catalog[0].ID != contract.Model {
		t.Fatal(catalog, err)
	}
	var streamed strings.Builder
	text, err := host.Execute(ctx, Input{
		Engine: name, Instructions: "test", Prompt: "call", Model: catalog[0].ID, ApprovalMode: "ask",
		Tools: []ToolSpec{{Name: "echo"}},
		Call: func(_ context.Context, tool string, data json.RawMessage) (string, error) {
			if tool != "echo" || str(decode(data), "model") != contract.Model {
				t.Error(tool, string(data))
			}
			return "ok", nil
		},
		Progress: func(chunk string) { streamed.WriteString(chunk) },
	})
	if err != nil || text != "begin:test;ok" || streamed.String() != text {
		t.Fatal(text, streamed.String(), err)
	}
	raw, err := os.ReadFile(logPath + ".acp.args")
	if err != nil || !slices.Equal(strings.Fields(string(raw)), args) {
		t.Fatal(string(raw), err)
	}
	counts := map[string]int{}
	for _, frame := range acpLog(t, logPath) {
		if frame.Method == "session/set_mode" && str(decode(frame.Params), "modeId") != externalAgents[name].AskMode {
			t.Fatal("unexpected approval mode")
		}
		if frame.Method == "session/prompt" && externalAgents[name].AskMode != "" && counts["session/set_mode"] != 1 {
			t.Fatal("prompt sent before setting approval mode")
		}
		counts[frame.Method]++
	}
	wantClose := 0
	if contract.Close {
		wantClose = 2
	}
	setModel := "session/set_model"
	if contract.Config {
		setModel = "session/set_config_option"
	}
	if counts["test/process"] != 2 || counts["session/close"] != wantClose || counts[setModel] != 1 || counts["session/set_model"]+counts["session/set_config_option"] != 1 {
		t.Fatal(counts)
	}
}

func TestExternalACPCancellationAndLogin(t *testing.T) {
	if len(externalAgents) == 0 {
		t.Skip("No external agents installed")
	}
	name := engines[len(engines)-1]
	host, _, _ := fakeACPHost(t, name)
	ctx, cancel := context.WithCancel(codexTestContext(t))
	defer cancel()
	_, err := host.Execute(ctx, Input{Engine: name, Prompt: "hold", Progress: func(string) { cancel() }})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel returned %v", err)
	}
	t.Setenv("YOBO_TEST_ACP_AUTH", "required")
	_, err = host.Execute(codexTestContext(t), Input{Engine: name, Prompt: "test"})
	if err == nil || err.Error() != ExternalSetup(name) {
		t.Fatalf("authentication returned %v", err)
	}
}

func TestExternalACPModelOptions(t *testing.T) {
	legacy := object{"models": object{"currentModelId": "custom", "availableModels": []any{object{"modelId": "custom"}}}}
	if options := externalModels(legacy); len(options) != 1 || options[0].Label != "custom" || !options[0].IsDefault {
		t.Fatal(options)
	}
	group := object{"group": "vendor", "options": []any{object{"value": "one", "name": "One"}}}
	created := object{"configOptions": []any{object{"category": "model", "id": "selector", "currentValue": "one", "options": []any{group, group}}}}
	if options := externalModels(created); len(options) != 1 || options[0].Label != "One" || !options[0].IsDefault {
		t.Fatal(options)
	}
}
