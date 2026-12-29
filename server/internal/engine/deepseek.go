package engine

import (
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

//go:embed deepseek-mcp-policy.mjs
var deepseekMCPPolicy string

func deepseekRoute(info RuntimeInfo, key, selected string) (provider, model string) {
	provider, model = "deepseek-official", "deepseek-v4-flash"
	if info.AuthMode == "account" && key == "" {
		provider, model = "deepseek-account", "deepseek-flash"
	}
	if selected != "" {
		model = selected
	}
	return provider, model
}

// Keep the native profile and credentials, with a private journal and search
// index that are removed with the Yobo process's temporary directory.
func deepseekSessionPatch(dir string) string {
	return fmt.Sprintf("- id: session-persistence-jsonl\n  config:\n    root: %q\n- id: session-query-sqlite\n  config:\n    path: ':memory:'\n    openAt: never\n", filepath.Join(dir, "sessions"))
}

func (a *Host) deepseekACPCommand(info RuntimeInfo, key, dir string) (*exec.Cmd, string, error) {
	policyPath := filepath.Join(dir, "mcp-policy.mjs")
	if err := os.WriteFile(policyPath, []byte(deepseekMCPPolicy), 0600); err != nil {
		return nil, "", err
	}
	provider, model := deepseekRoute(info, key, "")
	patch := fmt.Sprintf("- insert:\n    - id: yobo-mcp-policy\n      name: %q\n- id: acp\n  inject: [acpAppStartup, loader, yoboMcpPolicy]\n  config:\n    provider: %s\n    model: %s\n", policyPath, provider, model)
	path := filepath.Join(dir, "acp.yml")
	patch += deepseekSessionPatch(dir)
	if err := os.WriteFile(path, []byte(patch), 0600); err != nil {
		return nil, "", err
	}
	cmd := exec.Command(info.Path, "--profile", "acp", "--patch", path)
	cmd.Dir = a.dataDir
	cmd.Env = append(os.Environ(), "PATH="+deepseekPath(info.Path, a.runtimes.Path()))
	if key != "" {
		cmd.Env = append(cmd.Env, "DEEPSEEK_API_KEY="+key)
	}
	return cmd, provider, nil
}
