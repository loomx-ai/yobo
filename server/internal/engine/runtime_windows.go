package engine

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"yobo/server/internal/process"
)

func pathEnv() string {
	paths := []string{os.Getenv("PATH")}
	if home, err := os.UserHomeDir(); err == nil {
		for _, dir := range []string{".local/bin", ".qoder/entry", ".opencode/bin", "scoop/shims", ".cargo/bin"} {
			paths = append(paths, filepath.Join(home, dir))
		}
	}
	for _, location := range [][2]string{{"APPDATA", "npm"}, {"LOCALAPPDATA", "Microsoft/WindowsApps"}, {"ProgramFiles", "nodejs"}} {
		if base := os.Getenv(location[0]); filepath.IsAbs(base) {
			paths = append(paths, filepath.Join(base, location[1]))
		}
	}
	return strings.Join(paths, string(os.PathListSeparator))
}

func executableName(name string) string {
	if strings.EqualFold(filepath.Ext(name), ".exe") {
		return name
	}
	return name + ".exe"
}

func executableFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func lookupInPath(name, searchPath string) string {
	if name == "" || filepath.Base(name) != name {
		return ""
	}
	var script string
	for _, dir := range filepath.SplitList(searchPath) {
		if !filepath.IsAbs(dir) {
			continue
		}
		if path := filepath.Join(dir, executableName(name)); executableFile(path) {
			return path
		}
		if script == "" {
			script = npmEntry(dir, name)
		}
	}
	return script
}

func explicitExecutable(path, searchPath string) string {
	if filepath.Base(path) == path {
		if strings.EqualFold(filepath.Ext(path), ".cmd") {
			name := strings.ToLower(strings.TrimSuffix(path, filepath.Ext(path)))
			for _, dir := range filepath.SplitList(searchPath) {
				if filepath.IsAbs(dir) && executableFile(filepath.Join(dir, path)) {
					if script := npmEntry(dir, name); script != "" {
						return script
					}
					return filepath.Join(dir, path)
				}
			}
			return path
		}
		if found := lookupInPath(path, searchPath); found != "" {
			return found
		}
		return path
	}
	if absolute, err := filepath.Abs(path); err == nil {
		path = absolute
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case "":
		if nodeScript(path) {
			return path
		}
		return executableName(path)
	case ".cmd":
		name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		if script := npmEntry(filepath.Dir(path), strings.ToLower(name)); script != "" {
			return script
		}
	}
	return path
}

func nodeScript(path string) bool {
	if filepath.Base(path) == "codebuddy" && filepath.Base(filepath.Dir(path)) == "bin" && filepath.Base(filepath.Dir(filepath.Dir(path))) == "codebuddy-code" {
		return true
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".js", ".cjs", ".mjs":
		return true
	case "":
		// Some npm packages publish an extensionless Node launcher. Never
		// execute a cmd shim or treat an arbitrary binary as JavaScript.
		if !filepath.IsAbs(path) {
			return false
		}
		f, err := os.Open(path)
		if err != nil {
			return false
		}
		defer f.Close()
		const shebang = "#!/usr/bin/env node"
		header := make([]byte, len(shebang)+1)
		_, err = io.ReadFull(f, header)
		return err == nil && string(header[:len(shebang)]) == shebang && (header[len(shebang)] == '\r' || header[len(shebang)] == '\n')
	}
	return false
}

func nodeDirectory(executable string) string {
	dir := filepath.Dir(executable)
	if nodeScript(executable) {
		for parent := dir; parent != filepath.Dir(parent); parent = filepath.Dir(parent) {
			if strings.EqualFold(filepath.Base(parent), "node_modules") {
				prefix := filepath.Dir(parent)
				if executableFile(filepath.Join(prefix, "node.exe")) {
					return prefix
				}
				break
			}
		}
	}
	return dir
}

func npmEntry(dir, name string) string {
	pkg := map[string]string{"npm": "npm", "codex": "@openai/codex", "dsh": "@deepseek-ai/dsh", "opencode": "@opencode/cli"}[name]
	if pkg == "" {
		for _, profile := range externalAgents {
			if profile.Binary == name || slices.Contains(profile.Aliases, name) {
				pkg = profile.NPMPackage
				break
			}
		}
	}
	if pkg == "" || !executableFile(filepath.Join(dir, name+".cmd")) {
		return ""
	}
	modules := filepath.Join(dir, "node_modules")
	if strings.EqualFold(filepath.Base(dir), ".bin") {
		modules = filepath.Dir(dir)
	}
	root, err := os.OpenRoot(filepath.Join(modules, pkg))
	if err != nil {
		return ""
	}
	defer root.Close()
	file, err := root.Open("package.json")
	if err != nil {
		return ""
	}
	defer file.Close()
	var manifest struct {
		Name string
		Bin  json.RawMessage
	}
	if json.NewDecoder(io.LimitReader(file, 1<<20)).Decode(&manifest) != nil || manifest.Name != pkg {
		return ""
	}
	var entry string
	if json.Unmarshal(manifest.Bin, &entry) != nil {
		var entries map[string]string
		if json.Unmarshal(manifest.Bin, &entries) != nil {
			return ""
		}
		entry = entries[name]
	}
	if !filepath.IsLocal(entry) {
		return ""
	}
	info, err := root.Stat(entry)
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	path := filepath.Join(root.Name(), entry)
	if !nodeScript(path) && !((name == "opencode" || name == "opencode2") && filepath.ToSlash(filepath.Clean(entry)) == "bin/opencode.exe") {
		return ""
	}
	return path
}

func manageCLI(cmd *exec.Cmd) *process.Command {
	if nodeScript(cmd.Path) && filepath.IsAbs(cmd.Path) {
		node := lookupInPath("node", deepseekPath(cmd.Path, pathEnv()))
		if node == "" {
			cmd.Err = errors.New("Node.js is required for this runtime")
		} else {
			// exec.Command already searched PATHEXT for the extensionless
			// script. Only Node is executable; the verified script is an argument.
			if filepath.Ext(cmd.Path) == "" && errors.Is(cmd.Err, exec.ErrNotFound) {
				cmd.Err = nil
			}
			cmd.Args = append([]string{node, cmd.Path}, cmd.Args[1:]...)
			cmd.Path = node
		}
	} else if !strings.EqualFold(filepath.Ext(cmd.Path), ".exe") {
		cmd.Err = errors.New("expected a Windows executable or a supported npm CLI")
	}
	return process.Manage(cmd)
}
