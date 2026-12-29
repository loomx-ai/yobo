package engine

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDeepSeekNativeACPProfile(t *testing.T) {
	a, info, _ := fakeACPHost(t, "deepseek")
	t.Setenv("DSH_HOME", t.TempDir())
	for _, mode := range []string{"api_key", "account"} {
		for _, key := range []string{"", "configured-key"} {
			info.AuthMode = mode
			dir := t.TempDir()
			cmd, provider, err := a.deepseekACPCommand(info, key, dir)
			if err != nil {
				t.Fatal(err)
			}
			want := []string{info.Path, "--profile", "acp", "--patch", filepath.Join(dir, "acp.yml")}
			if !reflect.DeepEqual(cmd.Args, want) || cmd.Dir != a.dataDir {
				t.Fatal("native startup overridden", cmd.Args, cmd.Dir)
			}
			patch, err := os.ReadFile(want[4])
			if err != nil || strings.Contains(string(patch), "disabled:") {
				t.Fatal("native plugins disabled", string(patch), err)
			}
			if !strings.Contains(string(patch), "id: session-persistence-jsonl") || !strings.Contains(string(patch), filepath.Join(dir, "sessions")) {
				t.Fatal("ACP would write to the user's session directory")
			}
			wantProvider := "deepseek-official"
			if mode == "account" && key == "" {
				wantProvider = "deepseek-account"
			}
			if provider != wantProvider || !strings.Contains(string(patch), "provider: "+wantProvider) {
				t.Fatal("wrong model provider", provider, string(patch))
			}
			if strings.Contains(strings.Join(cmd.Env, "\n"), "DSH_SYSTEM_PROMPT=") || !strings.Contains(strings.Join(cmd.Env, "\n"), "DSH_HOME="+os.Getenv("DSH_HOME")) {
				t.Fatal("native home or system prompt overridden")
			}
		}
	}
}
