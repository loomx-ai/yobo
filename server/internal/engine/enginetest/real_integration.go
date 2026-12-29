//go:build integration

package enginetest

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// RealPaths opts real integration checks into specific installed executables.
// Explicit absent paths disable discovery and downloads for other engines.
func RealPaths(t testing.TB, selected ...string) map[string]string {
	t.Helper()
	dir := t.TempDir()
	paths := map[string]string{}
	executables := map[string]string{"codex": "codex", "deepseek": "dsh", "qoder": "qodercli", "antigravity": "agy", "opencode": "opencode"}
	for name := range executables {
		paths[name] = filepath.Join(dir, "unselected-"+name)
	}
	for _, name := range selected {
		if executables[name] == "" {
			t.Fatalf("unsupported real test engine %q", name)
		}
		variable := "YOBO_TEST_" + strings.ToUpper(name) + "_PATH"
		path := os.Getenv(variable)
		if path == "" {
			path, _ = exec.LookPath(executables[name])
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || runtime.GOOS != "windows" && info.Mode()&0111 == 0 {
			t.Fatalf("real test requires an installed %s executable; set %s", name, variable)
		}
		path, err = filepath.Abs(path)
		if err != nil {
			t.Fatal(err)
		}
		paths[name] = path
	}
	return paths
}
