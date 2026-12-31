//go:build unix

package engine

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"yobo/server/internal/process"
)

func pathEnv() string {
	home, _ := os.UserHomeDir()
	paths := []string{os.Getenv("PATH"), filepath.Join(home, ".local/bin"), filepath.Join(home, ".qoder/entry"), filepath.Join(home, ".opencode/bin"), filepath.Join(home, ".bun/bin"), "/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin"}
	dirs, _ := filepath.Glob(filepath.Join(home, ".nvm/versions/node/*/bin"))
	paths = append(paths, dirs...)
	return strings.Join(paths, string(os.PathListSeparator))
}

func executableFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir() && info.Mode()&0111 != 0
}

func lookupInPath(name, searchPath string) string {
	for _, dir := range filepath.SplitList(searchPath) {
		if path := filepath.Join(dir, name); executableFile(path) {
			return path
		}
	}
	return ""
}

func executableName(name string) string                 { return name }
func nodeDirectory(executable string) string            { return filepath.Dir(executable) }
func explicitExecutable(path, searchPath string) string { return path }
func manageCLI(cmd *exec.Cmd) *process.Command          { return process.Manage(cmd) }
