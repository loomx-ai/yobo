package engine

import (
	"os"
	"path/filepath"
	"testing"
)

func TestClaudeExternalACP(t *testing.T) {
	testExternalACP(t, "claude", "claude-agent-acp", nil, acpContract{Model: "provider/model", Config: true, Close: true})
}

func TestRealClaudeInstall(t *testing.T) {
	if os.Getenv("YOBO_TEST_INSTALL_CLAUDE") != "1" {
		t.Skip("set YOBO_TEST_INSTALL_CLAUDE=1 to verify the pinned connector with an empty profile")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "1")
	for _, key := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"} {
		t.Setenv(key, "")
	}
	manager := isolatedRuntimes(t)
	if err := manager.install(t.Context(), "claude"); err != nil {
		t.Fatal(err)
	}
	info := manager.Probe(t.Context(), "claude", "")
	if info.Path != managedExecutable(filepath.Join(manager.dir, "claude"), "claude") ||
		info.Status != "authentication_required" || info.Version != installVersions["claude"] || info.Authenticated || info.Account != "" {
		t.Fatal("unexpected installed connector", info.Status, info.Version)
	}
}
