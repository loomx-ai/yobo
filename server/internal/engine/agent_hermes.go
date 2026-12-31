package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func pythonBin() string {
	if runtime.GOOS == "windows" {
		return "Scripts"
	}
	return "bin"
}

// Hermes distributes a source tree and requires an editable install. Keep
// both the source and its virtual environment inside the same activation.
func (m *RuntimeManager) installHermes(ctx context.Context, dir string) error {
	tools, err := os.MkdirTemp(dir, "tools-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tools)
	if err := downloadNativeAgent(ctx, tools, "uv"); err != nil {
		return err
	}
	if err := downloadNativeAgent(ctx, dir, "hermes"); err != nil {
		return err
	}
	src := filepath.Join(dir, "src")
	stamp := `{"baseVersion":"` + installVersions["hermes"] + `","commit":"d8778557d325ba4ad5c7da02ec9717c7e7b72e66","updateMechanism":"external"}`
	if err := os.WriteFile(filepath.Join(src, "install-stamp.json"), []byte(stamp), 0600); err != nil {
		return err
	}
	run := func(args ...string) error {
		cmd := runtimeCommand(ctx, managedExecutable(tools, "uv"), args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "UV_PYTHON_INSTALL_DIR="+filepath.Join(m.dir, "python"), "UV_NO_CONFIG=1")
		return cmd.Run()
	}
	if err := run("venv", "--managed-python", "--python", "3.14", "--relocatable", "venv"); err != nil {
		return err
	}
	venv := filepath.Join(dir, "venv")
	python := filepath.Join(venv, pythonBin(), executableName("python"))
	if err := run("pip", "install", "--python", python, "--config-settings", "editable_mode=compat", "-e", "./src[acp,mcp]"); err != nil {
		return err
	}

	// uv relocates entry points, but setuptools writes the absolute staging
	// path into its editable .pth. Python also accepts a site-relative path.
	site := filepath.Join(venv, "lib", "python3.14", "site-packages")
	if runtime.GOOS == "windows" {
		site = filepath.Join(venv, "Lib", "site-packages")
	}
	files, err := os.ReadDir(site)
	if err != nil {
		return err
	}
	for _, f := range files {
		if !strings.HasPrefix(f.Name(), "__editable__.hermes_agent-") || !strings.HasSuffix(f.Name(), ".pth") {
			continue
		}
		path := filepath.Join(site, f.Name())
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		target, err := os.Stat(strings.TrimSpace(string(content)))
		source, statErr := os.Stat(src)
		if err != nil || statErr != nil || !os.SameFile(target, source) {
			break
		}
		rel, err := filepath.Rel(site, src)
		if err != nil {
			return err
		}
		return os.WriteFile(path, []byte(rel+"\n"), 0600)
	}
	return errors.New("Could not relocate the Hermes environment.")
}
