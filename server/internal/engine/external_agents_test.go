package engine

import (
	"os"
	"strings"
	"testing"
)

func TestNativeChatLaunchers(t *testing.T) {
	for _, tc := range []struct {
		id, binary, args, ask string
		config, close         bool
	}{
		{"auggie", "auggie", "--acp", "", false, false},
		{"cline", "cline", "--acp", "", true, false},
		{"devin", "devin", "acp --process-model in-process", "ask", true, false},
		{"droid", "droid", "exec --output-format acp", "", false, false},
		{"goose", "goose", "acp", "", true, false},
		{"hermes", "hermes", "acp", "", true, true},
		{"kilo", "kilo", "acp", "", true, false},
		{"kiro", "kiro-cli", "acp", "", false, false},
		{"muse", "muse", "acp", "", true, false},
		{"omp", "omp", "acp", "", true, true},
		{"opencode2", "opencode2", "acp", "", true, false},
		{"pi", "pi-acp", "", "", true, true},
		{"qoder-cn", "qoderclicn", "--acp", "", false, true},
		{"zcode", "zcode-acp", "server", "guarded", true, false},
	} {
		t.Run(tc.id, func(t *testing.T) {
			testExternalACP(t, tc.id, tc.binary, strings.Fields(tc.args), acpContract{
				Model: "vendor/model", Config: tc.config, Legacy: !tc.config, Close: tc.close,
			})
			if got := externalAgents[tc.id].AskMode; got != tc.ask {
				t.Errorf("interactive mode = %q, want %q", got, tc.ask)
			}
		})
	}
}

func TestExternalACPStdioTools(t *testing.T) {
	t.Setenv("YOBO_TEST_ACP_PROFILE", `{"Stdio":true}`)
	host, _, log := fakeACPHost(t, "kiro")
	got, err := host.Execute(codexTestContext(t), Input{
		Engine: "kiro", Instructions: "hello", Prompt: "test", Tools: []ToolSpec{{Name: "example"}},
	})
	if err != nil || got != "hello" {
		t.Fatal(got, err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, frame := range acpLog(t, log) {
		if frame.Method != "session/new" {
			continue
		}
		servers := array(decode(frame.Params), "mcpServers")
		if len(servers) != 1 {
			t.Fatal("expected one tool server")
		}
		server := servers[0].(object)
		args := array(server, "args")
		if str(server, "command") != exe || len(args) != 1 || args[0] != "--mcp-stdio" || server["url"] != nil {
			t.Fatal("expected the local stdio bridge")
		}
		env := map[string]string{}
		for _, value := range array(server, "env") {
			entry := value.(object)
			env[str(entry, "name")] = str(entry, "value")
		}
		if env["YOBO_MCP_PORT"] == "" || env["YOBO_MCP_TOKEN"] == "" {
			t.Fatal("missing tool session")
		}
		return
	}
	t.Fatal("missing session/new")
}
