package engine

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"yobo/server/internal/engine/enginetest"
)

func writeWindowsFixture(t *testing.T, path, contents string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestWindowsRuntimeExecutableDiscovery(t *testing.T) {
	cwd, first, second := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "CLI with spaces")
	t.Chdir(cwd)
	t.Setenv("PATHEXT", ".CMD;.BAT;.EXE")
	writeWindowsFixture(t, filepath.Join(cwd, "codex.exe"), "")
	for _, name := range []string{"codex", "codex.cmd", "codex.bat", "codex.ps1"} {
		writeWindowsFixture(t, filepath.Join(first, name), "")
	}
	search := `;.;` + first + `;"` + second + `"`
	if path := lookupInPath("codex", search); path != "" {
		t.Fatalf("untrusted or non-native program selected: %q", path)
	}
	codex := writeWindowsFixture(t, filepath.Join(second, "codex.exe"), "")
	for _, name := range []string{"codex", "codex.exe"} {
		if path := lookupInPath(name, search); path != codex {
			t.Fatalf("lookup %s: %q", name, path)
		}
	}
	custom := writeWindowsFixture(t, filepath.Join(first, "user choice.EXE"), "")
	if path := runtimeExecutable("codex", custom, search, nil); path != custom {
		t.Fatalf("explicit override lost: %q", path)
	}
	if path := runtimeExecutable("codex", strings.TrimSuffix(codex, ".exe"), search, nil); path != codex {
		t.Fatalf("extensionless path: %q", path)
	}
	writeWindowsFixture(t, filepath.Join(first, "qodercli.exe"), "")
	qoder := writeWindowsFixture(t, filepath.Join(second, "qoder.exe"), "")
	if path := runtimeExecutable("qoder", "", search, nil); path != qoder {
		t.Fatalf("Qoder priority: %q", path)
	}
	writeWindowsFixture(t, filepath.Join(second, "node.exe"), "")
	if path := deepseekPath(filepath.Join(second, "dsh.exe"), first); path != second+";"+first {
		t.Fatalf("adjacent Node missing: %q", path)
	}
	if !SupportsInstall("qoder") || !SupportsInstall("codex") || !SupportsInstall("deepseek") {
		t.Fatal("incorrect Windows installation capabilities")
	}
}

func TestWindowsRuntimeNPMInvocation(t *testing.T) {
	prefix := filepath.Join(t.TempDir(), "Node & CLI")
	t.Setenv("PATH", t.TempDir())
	node := writeWindowsFixture(t, filepath.Join(prefix, "node.exe"), "")
	shim := writeWindowsFixture(t, filepath.Join(prefix, "codex.cmd"), "exit /b 42")
	pkg := filepath.Join(prefix, "node_modules", "@openai", "codex")
	manifest := filepath.Join(pkg, "package.json")
	script := writeWindowsFixture(t, filepath.Join(pkg, "bin", "codex.js"), "")
	writeWindowsFixture(t, manifest, `{"name":"@openai/codex","bin":{"codex":"bin/codex.js"}}`)
	if got := runtimeExecutable("codex", "", prefix, nil); got != script {
		t.Fatalf("npm discovery: %q", got)
	}
	if got := runtimeExecutable("codex", shim, prefix, nil); got != script {
		t.Fatalf("explicit npm entry: %q", got)
	}
	if got := runtimeExecutable("codex", "codex.cmd", prefix, nil); got != script {
		t.Fatalf("named npm entry: %q", got)
	}
	args := []string{"exec", `--model`, `name & echo %PATH%`, `a"b c`, `C:\with space\`}
	for _, cmd := range []*exec.Cmd{runtimeCommand(t.Context(), script, args...).Cmd, manageCLI(exec.Command(script, args...)).Cmd} {
		if cmd.Err != nil || cmd.Path != node || !slices.Equal(cmd.Args, append([]string{node, script}, args...)) {
			t.Fatalf("expected literal Node arguments: %q, %v", cmd.Args, cmd.Err)
		}
	}
	writeWindowsFixture(t, filepath.Join(pkg, "..", "outside.js"), "")
	for _, invalid := range []string{`{"name":"@openai/codex","bin":"../outside.js"}`, `{"name":"other","bin":"bin/codex.js"}`} {
		writeWindowsFixture(t, manifest, invalid)
		if path := lookupInPath("codex", prefix); path != "" {
			t.Fatalf("accepted invalid npm entry: %q", path)
		}
	}
	if cmd := manageCLI(exec.Command(shim, args...)); cmd.Err == nil {
		t.Fatal("raw batch script accepted")
	}
	local := filepath.Join(t.TempDir(), "managed")
	writeWindowsFixture(t, filepath.Join(local, "node_modules/.bin/dsh.cmd"), "")
	writeWindowsFixture(t, filepath.Join(local, "node_modules/@deepseek-ai/dsh/package.json"), `{"name":"@deepseek-ai/dsh","bin":"./bin/dsh.mjs"}`)
	dsh := writeWindowsFixture(t, filepath.Join(local, "node_modules/@deepseek-ai/dsh/bin/dsh.mjs"), "")
	if path := managedExecutable(local, "deepseek"); path != dsh {
		t.Fatalf("managed DeepSeek entry: %q", path)
	}
	writeWindowsFixture(t, filepath.Join(local, "node_modules/.bin/opencode.cmd"), "")
	writeWindowsFixture(t, filepath.Join(local, "node_modules/@opencode/cli/package.json"), `{"name":"@opencode/cli","bin":{"opencode":"./bin/opencode.exe"}}`)
	opencode := writeWindowsFixture(t, filepath.Join(local, "node_modules/@opencode/cli/bin/opencode.exe"), "")
	if path := managedExecutable(local, "opencode"); path != opencode {
		t.Fatalf("managed OpenCode entry: %q", path)
	}
	cursor := writeWindowsFixture(t, filepath.Join(local, "bin/index.js"), "")
	bundled := writeWindowsFixture(t, filepath.Join(local, "bin/node.exe"), "")
	cmd := runtimeCommand(t.Context(), managedExecutable(local, "cursor"), "login")
	if cmd.Path != bundled || !slices.Equal(cmd.Args, []string{bundled, cursor, "login"}) {
		t.Fatalf("managed Cursor command: %q", cmd.Args)
	}
}

func TestWindowsRuntimeProbe(t *testing.T) {
	manager := isolatedRuntimes(t)
	for _, engine := range []string{"codex", "deepseek", "qoder", "antigravity", "opencode"} {
		t.Run(engine, func(t *testing.T) {
			fixture := enginetest.New(t, engine)
			info := manager.Probe(t.Context(), engine, fixture.Path)
			if info.Path != fixture.Path || info.Status != "ready" || !info.Authenticated {
				t.Fatalf("failed CLI probe: %+v", info)
			}
		})
	}
}

func TestWindowsExternalNodeLauncher(t *testing.T) {
	prefix := t.TempDir()
	node := writeWindowsFixture(t, filepath.Join(prefix, "node.exe"), "")
	shim := writeWindowsFixture(t, filepath.Join(prefix, "cline.cmd"), "exit /b 42")
	pkg := filepath.Join(prefix, "node_modules", "cline")
	writeWindowsFixture(t, filepath.Join(pkg, "package.json"), `{"name":"cline","bin":{"cline":"./bin/cline"}}`)
	path := writeWindowsFixture(t, filepath.Join(pkg, "bin", "cline"), "#!/usr/bin/env node\r\n")
	if got := runtimeExecutable("cline", "", prefix, nil); got != path {
		t.Fatal("did not resolve npm launcher", got)
	}
	if got := runtimeExecutable("cline", shim, prefix, nil); got != path {
		t.Fatal("did not resolve explicit shim", got)
	}
	for _, arg := range []string{"--version", "--acp"} {
		cmd := manageCLI(exec.Command(path, arg))
		if cmd.Err != nil || !slices.Equal(cmd.Args, []string{node, path, arg}) {
			t.Fatal(cmd.Args, cmd.Err)
		}
	}
	writeWindowsFixture(t, path, "#!/bin/sh\n")
	if got := runtimeExecutable("cline", "", prefix, nil); got != "" {
		t.Fatal("accepted non-Node script", got)
	}
}
