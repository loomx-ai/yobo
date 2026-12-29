//go:build unix

package engine

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestRuntimeExecutablePriority(t *testing.T) {
	applications, userApplications, bin := t.TempDir(), t.TempDir(), t.TempDir()
	write := func(path string, mode os.FileMode) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"), mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	cli := write(filepath.Join(bin, "codex"), 0700)
	legacy := write(filepath.Join(applications, "Codex.app/Contents/Resources/codex"), 0700)
	bundled := write(filepath.Join(userApplications, "ChatGPT.app/Contents/Resources/codex-cli/CodexCLI.app/Contents/MacOS/codex"), 0700)
	check := func(explicit string, dirs []string, want string) {
		t.Helper()
		if got := runtimeExecutable("codex", explicit, bin, dirs); got != want {
			t.Fatalf("selected %q, want %q", got, want)
		}
	}
	dirs := []string{applications, userApplications}
	check("/custom/codex", dirs, "/custom/codex")
	check("", dirs, bundled)
	if err := os.Chmod(bundled, 0600); err != nil {
		t.Fatal(err)
	}
	check("", dirs, legacy)
	if err := os.Remove(legacy); err != nil {
		t.Fatal(err)
	}
	check("", dirs, cli)
	check("", nil, cli)
	if err := os.Remove(cli); err != nil {
		t.Fatal(err)
	}
	check("", dirs, "")

	qoderCLI := write(filepath.Join(bin, "qodercli"), 0700)
	if got := runtimeExecutable("qoder", "", bin, dirs); got != qoderCLI {
		t.Fatal("legacy Qoder CLI was not found", got)
	}
	qoder := write(filepath.Join(bin, "qoder"), 0700)
	if got := runtimeExecutable("qoder", "", bin, dirs); got != qoder {
		t.Fatal("native Qoder entry point did not take priority", got)
	}
}

func TestDeepSeekLinkedLauncherNode(test *testing.T) {
	bin, installation := test.TempDir(), test.TempDir()
	launcher := filepath.Join(bin, "dsh")
	target := filepath.Join(installation, "dsh")
	for _, path := range []string{target, filepath.Join(installation, "node")} {
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0700); err != nil {
			test.Fatal(err)
		}
	}
	if err := os.Symlink(target, launcher); err != nil {
		test.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(installation)
	if err != nil || deepseekPath(launcher, "ambient") != real+":ambient" {
		test.Fatal("missing Node beside symlink target", err)
	}
	if err := os.WriteFile(filepath.Join(bin, "node"), []byte("#!/bin/sh\n"), 0700); err != nil {
		test.Fatal(err)
	}
	if deepseekPath(launcher, "ambient") != bin+":ambient" {
		test.Fatal("launcher directory should take priority")
	}
}

func TestDeepSeekUsesInstallationNode(t *testing.T) {
	for _, installationNode := range []string{"executable", "missing", "not executable"} {
		t.Run(installationNode, func(t *testing.T) {
			a, original, _ := fakeACPHost(t, "deepseek")
			a.runtimes.SetKey("")
			t.Setenv("DSH_HOME", t.TempDir())
			if err := os.WriteFile(deepseekCredentialPath(), []byte("fixture-account"), 0600); err != nil {
				t.Fatal(err)
			}
			installed, ambient := t.TempDir(), t.TempDir()
			entrypoint, dsh := filepath.Join(t.TempDir(), "dsh.mjs"), filepath.Join(installed, "dsh")
			if err := os.WriteFile(entrypoint, []byte("#!/usr/bin/env node\n"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(entrypoint, dsh); err != nil {
				t.Fatal(err)
			}
			// An executable installation Node must win over an ambient Node that
			// silently returns no version. Without it, the ambient Node must work.
			node := fmt.Sprintf("#!/bin/sh\ncase \"$1\" in\n--input-type=module) echo account;;\n*) shift; exec %q \"$@\";;\nesac\n", original.Path)
			ambientNode := node
			if installationNode != "missing" {
				mode := os.FileMode(0600)
				if installationNode == "executable" {
					mode = 0700
					ambientNode = "#!/bin/sh\nexit 0\n"
				}
				if err := os.WriteFile(filepath.Join(installed, "node"), []byte(node), mode); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(ambient, "node"), []byte(ambientNode), 0700); err != nil {
				t.Fatal(err)
			}
			parentPath := ambient + string(os.PathListSeparator) + os.Getenv("PATH")
			t.Setenv("PATH", parentPath)
			ctx := codexTestContext(t)
			paths := Paths{CodexPath: original.Path, DeepSeekPath: dsh, QoderPath: original.Path,
				AntigravityPath: original.Path + ".unselected", OpencodePath: original.Path + ".unselected"}
			if err := a.runtimes.Detect(paths).Wait(ctx); err != nil {
				t.Fatal(err)
			}
			info, err := a.runtimes.Get("deepseek")
			if err != nil || info.Version != "test" || info.AuthMode != "account" {
				t.Fatalf("DeepSeek did not detect its version and credentials: %+v, %v", info, err)
			}
			if got, err := a.Execute(ctx, Input{Engine: "deepseek", Instructions: "selected-node", Prompt: "quick"}); err != nil || got != "selected-node" {
				t.Fatal("DeepSeek ACP did not use the selected Node", got, err)
			}
			if os.Getenv("PATH") != parentPath {
				t.Fatal("DeepSeek startup changed the parent PATH")
			}
		})
	}
}

func TestRuntimeFind(t *testing.T) {
	t.Setenv("DSH_HOME", t.TempDir())
	for _, tt := range []struct {
		name, engine, probe, version, status string
		authenticated                        bool
	}{
		{"local codex", "codex", "echo 'codex-cli 0.163.0'", "codex-cli 0.163.0", "ready", true},
		{"pinned codex", "codex", "echo 'codex-cli 0.166.0'", "codex-cli 0.166.0", "ready", true},
		{"older codex", "codex", "echo 'codex-cli 0.157.0'", "codex-cli 0.157.0", "ready", true},
		{"codex needs login", "codex", "echo 'codex-cli 0.163.0'", "codex-cli 0.163.0", "authentication_required", false},
		{"local qoder", "qoder", "echo '1.1.50'", "1.1.50", "ready", true},
		{"qoder needs login", "qoder", "echo '1.1.50'", "1.1.50", "authentication_required", false},
		{"antigravity needs ACP", "antigravity", "echo '1.4.2'", "1.4.2", "incompatible", false},
		{"local deepseek", "deepseek", "echo '0.2.1-rc.2'", "0.2.1-rc.2", "ready", true},
		{"pinned deepseek", "deepseek", "echo '0.2.1-rc.5'", "0.2.1-rc.5", "ready", true},
		{"new deepseek", "deepseek", "echo '0.3.0'", "0.3.0", "ready", true},
		{"deepseek needs key", "deepseek", "echo '0.2.1-rc.2'", "0.2.1-rc.2", "authentication_required", false},
		{"stdout preferred", "codex", "echo 'warning' >&2; echo 'codex-cli 0.163.0'", "codex-cli 0.163.0", "ready", true},
		{"stderr version", "deepseek", "printf '  0.3.0\r\nextra details\n' >&2", "0.3.0", "ready", true},
		{"empty version", "codex", "printf '  \n'", "", "failed", false},
		{"failed probe", "deepseek", "echo '0.3.0'; exit 1", "", "failed", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, executables[tt.engine])
			loginExit := "1"
			if tt.authenticated {
				loginExit = "0"
			}
			script := "#!/bin/sh\ncase \"$1\" in\n--version) " + tt.probe + ";;\nlogin) exit " + loginExit + ";;\nstatus) echo '{\"logged_in\":" + map[bool]string{true: "true", false: "false"}[tt.authenticated] + "}';;\n*) exit 1;;\nesac\n"
			if err := os.WriteFile(path, []byte(script), 0755); err != nil {
				t.Fatal(err)
			}
			m := NewRuntimes(dir)
			m.key = ""
			if tt.engine == "deepseek" && tt.authenticated {
				m.key = "test-key"
			}
			info := m.find(context.Background(), tt.engine, path)
			if info.Status != tt.status || info.Version != tt.version || info.Authenticated != tt.authenticated || info.Path != path {
				t.Fatalf("unexpected runtime: %+v", info)
			}
			if (info.Error != "") != (tt.status == "failed" || tt.status == "incompatible") {
				t.Fatalf("unexpected error: %q", info.Error)
			}
		})
	}
	t.Run("invalid path", func(t *testing.T) {
		m := NewRuntimes(t.TempDir())
		info := m.find(context.Background(), "codex", filepath.Join(m.dir, "missing"))
		if info.Status != "failed" || info.Error == "" {
			t.Fatalf("unexpected runtime: %+v", info)
		}
	})
	t.Run("relative path", func(t *testing.T) {
		m := isolatedRuntimes(t)
		fixture := newProbeFixture(t, "relative", false)
		cwd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		path, err := filepath.Rel(cwd, fixture.path)
		if err != nil {
			t.Fatal(err)
		}
		info := m.find(context.Background(), "deepseek", path)
		if info.Status != "ready" || info.Version != "relative" || info.Path != path {
			t.Fatalf("relative executable changed meaning: %+v", info)
		}
	})
}

func TestRuntimeFindFromRemovedWorkingDirectory(t *testing.T) {
	const child = "YOBO_TEST_REMOVED_RUNTIME_CWD"
	if os.Getenv(child) != "1" {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestRuntimeFindFromRemovedWorkingDirectory$")
		cmd.Env = append(os.Environ(), child+"=1")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("runtime detection inherited a removed working directory: %v\n%s", err, output)
		}
		return
	}

	// Isolate the deleted cwd in a subprocess so this regression cannot change
	// the working directory of any other test in this package.
	m := isolatedRuntimes(t)
	removed := t.TempDir()
	fixtures := []struct {
		name, script, version, status string
	}{
		{"stderr", "echo 0.3.0 >&2", "0.3.0", "ready"},
		{"empty", "exit 0", "", "failed"},
	}
	for i := range fixtures {
		fixtures[i].name = filepath.Join(t.TempDir(), fixtures[i].name)
		if err := os.WriteFile(fixtures[i].name, []byte("#!/bin/sh\n"+fixtures[i].script+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chdir(removed); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(removed); err != nil {
		t.Fatal(err)
	}
	for _, fixture := range fixtures {
		info := m.find(context.Background(), "deepseek", fixture.name)
		if info.Version != fixture.version || info.Status != fixture.status {
			t.Fatalf("unexpected runtime from a removed cwd: %+v", info)
		}
	}
}
