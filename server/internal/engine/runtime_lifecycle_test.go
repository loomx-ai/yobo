//go:build unix

package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

type probeFixture struct {
	path, opencode, log, started, release, pid string
	blocked                                    bool
}

// write emits a probe script printing the given version. OpenCode gets its own
// executable because only a V2 version number passes its gate; both scripts
// share the started and release markers.
func (f probeFixture) write(t *testing.T, version string) {
	t.Helper()
	path := f.path
	if strings.HasPrefix(version, "opencode ") {
		path = f.opencode
	}
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$1\" >> %q\ncase \"$1\" in\n--version)\n", f.log)
	if f.blocked {
		script += fmt.Sprintf("echo $$ > %q\n", f.pid)
	}
	script += fmt.Sprintf(": > %q\n", f.started)
	if f.blocked {
		script += fmt.Sprintf("while [ ! -f %q ]; do /bin/sleep 0.01; done\n", f.release)
	}
	script += fmt.Sprintf("echo %q;;\nlogin) exit 0;;\nstatus) echo '{\"logged_in\":true}';;\n", version)
	script += `acp)
  if [ "$2" = --help ]; then
    printf '%s\n' '  --process-per-session'
  else
    while IFS= read -r request; do
      case "$request" in
        *'"initialize"'*) echo '{"id":1,"result":{"protocolVersion":1,"agentInfo":{"name":"Antigravity ACP Server"},"agentCapabilities":{"sessionCapabilities":{"close":{}},"mcpCapabilities":{"http":true}}}}';;
        *'"session/new"'*)
          if [ "$YOBO_TEST_AGY_AUTH_REQUIRED" = 1 ]; then
            echo '{"id":2,"error":{"code":-32000,"message":"Authentication required"}}'
          else
            echo '{"id":2,"result":{"sessionId":"probe"}}'
          fi;;
        *'"session/close"'*) echo '{"id":3,"result":{}}';;
      esac
    done
  fi;;
*) exit 1;;
esac
`
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
}

func newProbeFixture(t *testing.T, version string, blocked bool) probeFixture {
	t.Helper()
	dir := t.TempDir()
	f := probeFixture{path: filepath.Join(dir, "agent"), opencode: filepath.Join(dir, "opencode"), log: filepath.Join(dir, "calls"), started: filepath.Join(dir, "started"), release: filepath.Join(dir, "release"), pid: filepath.Join(dir, "pid")}
	f.blocked = blocked
	f.write(t, version)
	f.write(t, "opencode v2.0.0")
	return f
}

func (f probeFixture) paths() Paths {
	paths := Paths{CodexPath: f.path, DeepSeekPath: f.path, QoderPath: f.path, AntigravityPath: f.path, OpencodePath: f.opencode, ACPPaths: map[string]string{}}
	for name := range externalAgents {
		paths.ACPPaths[name] = f.path
	}
	return paths
}

func (fixture probeFixture) releaseAndWait(test *testing.T, requests ...*Detection) {
	test.Helper()
	if err := os.WriteFile(fixture.release, nil, 0600); err != nil {
		test.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(test.Context(), 10*time.Second)
	defer cancel()
	for _, request := range requests {
		if err := request.Wait(ctx); err != nil {
			test.Fatal(err)
		}
	}
}

func waitForProbe(t *testing.T, path string) {
	t.Helper()
	// Wait for the fixture to start before measuring cancellation or ordering.
	// Cold shell startup is not part of those assertions.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("probe did not start")
}

func TestAntigravityRuntimeRequiresAuthentication(t *testing.T) {
	t.Setenv("YOBO_TEST_AGY_AUTH_REQUIRED", "1")
	m := isolatedRuntimes(t)
	agy := newProbeFixture(t, "1.5.25", false)
	info := m.Probe(context.Background(), "antigravity", agy.path)
	if info.Authenticated || info.Status != "authentication_required" || info.Error != "" {
		t.Fatalf("unexpected Antigravity runtime: %+v", info)
	}
}

func TestRuntimeDetectionLatestRequestWins(t *testing.T) {
	m := isolatedRuntimes(t)
	old, latest := newProbeFixture(t, "old", true), newProbeFixture(t, "latest", true)
	first := m.Detect(old.paths())
	waitForProbe(t, old.started)
	second := m.Detect(latest.paths())
	// The ordering assertion begins after the new fixture has actually started;
	// a cold executable's macOS startup delay is not a cancellation failure.
	waitForProbe(t, latest.started)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := first.Wait(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal("superseded detection was not cancelled", err)
	}
	// The previous scan must stop even while its replacement is held at a gate.
	latest.releaseAndWait(t, second)
	for _, info := range m.Infos() {
		if info.Engine == "opencode" {
			if info.Status != "ready" || info.Path != latest.opencode || info.Version != "2.0.0" {
				t.Fatal("older detection replaced the latest runtime", info)
			}
			continue
		}
		if info.Status != "ready" || info.Path != latest.path || info.Version != "latest" {
			t.Fatal("older detection replaced the latest runtime", info)
		}
	}
}

func TestRuntimeDetectionMergesIdenticalPendingRequests(t *testing.T) {
	m := isolatedRuntimes(t)
	f := newProbeFixture(t, "fixture", true)
	first := m.Detect(f.paths())
	waitForProbe(t, f.started)
	second := m.Detect(f.paths())
	if first != second {
		t.Fatal("identical pending requests did not share a detection")
	}
	f.releaseAndWait(t, first, second)
	raw, err := os.ReadFile(f.log)
	if err != nil || strings.Count(string(raw), "--version\n") != len(engines) {
		t.Fatal("runtime probes were duplicated", string(raw), err)
	}
}

func TestRuntimeCloseStopsProbesAndPreventsPublication(t *testing.T) {
	m := isolatedRuntimes(t)
	f := newProbeFixture(t, "must-not-publish", true)
	request := m.Detect(f.paths())
	waitForProbe(t, f.started)
	raw, err := os.ReadFile(f.pid)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	go func() { m.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("Close did not cancel its blocked probe")
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatal("probe process survived Close", err)
	}
	if err := request.Wait(context.Background()); !errors.Is(err, context.Canceled) {
		t.Fatal("closed manager completed its detection", err)
	}
	for _, info := range m.Infos() {
		if info.Status != "detecting" || info.Path != "" {
			t.Fatal("cancelled detection published a result", info)
		}
	}
	if err := m.Detect(f.paths()).Wait(context.Background()); !errors.Is(err, context.Canceled) {
		t.Fatal("closed manager accepted another detection", err)
	}
}

func TestRuntimeDetectionCleansChildrenAfterProbeExits(t *testing.T) {
	for _, exitCode := range []int{0, 7} {
		t.Run(fmt.Sprintf("exit=%d", exitCode), func(t *testing.T) {
			dir := t.TempDir()
			path, childFile := filepath.Join(dir, "codex"), filepath.Join(dir, "child")
			script := fmt.Sprintf("#!/bin/sh\n/bin/sleep 60 &\necho $! > %q\necho version\nexit %d\n", childFile, exitCode)
			if err := os.WriteFile(path, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			_, request := detectOnly(t, "codex", Paths{CodexPath: path})
			waitForProbe(t, childFile)
			child := readFixturePID(t, childFile)
			t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if err := request.Wait(ctx); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(time.Second)
			for !errors.Is(syscall.Kill(child, 0), syscall.ESRCH) {
				if time.Now().After(deadline) {
					t.Fatal("probe child survived after its parent exited and detection completed")
				}
				time.Sleep(time.Millisecond)
			}
		})
	}
}

func TestRuntimeInstallationPreservesNewExplicitPath(t *testing.T) {
	for _, success := range []bool{true, false} {
		t.Run(fmt.Sprint("success=", success), func(t *testing.T) {
			m := isolatedRuntimes(t)
			dir := t.TempDir()
			started, release := filepath.Join(dir, "started"), filepath.Join(dir, "release")
			if err := syscall.Mkfifo(release, 0600); err != nil {
				t.Fatal(err)
			}
			// Block in the shell instead of spawning a sleep process every 10ms
			// while this test measures whether other runtime probes can proceed.
			script := fmt.Sprintf("#!/bin/sh\n: > %q\nread -r signal < %q\n", started, release)
			if success {
				script += `/bin/mkdir -p "$3/node_modules/.bin"
/bin/cat > "$3/node_modules/.bin/codex" <<'EXECUTABLE'
#!/bin/sh
case "$1" in
--version) echo managed;;
login) exit 0;;
*) exit 1;;
esac
EXECUTABLE
/bin/chmod 700 "$3/node_modules/.bin/codex"
`
			} else {
				script += "exit 1\n"
			}
			if err := os.WriteFile(filepath.Join(dir, "npm"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			var releaseOnce sync.Once
			var releaseErr error
			releaseInstall := func(ctx context.Context) error {
				releaseOnce.Do(func() {
					var pipe *os.File
					for {
						pipe, releaseErr = os.OpenFile(release, os.O_WRONLY|syscall.O_NONBLOCK, 0)
						if !errors.Is(releaseErr, syscall.ENXIO) {
							break
						}
						if err := ctx.Err(); err != nil {
							releaseErr = err
							break
						}
						time.Sleep(time.Millisecond)
					}
					if releaseErr == nil {
						_, releaseErr = pipe.Write([]byte("continue\n"))
						_ = pipe.Close()
					}
				})
				return releaseErr
			}
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				_ = releaseInstall(ctx)
			})
			m.Install("codex")
			// Fixture process startup and completion are not responsiveness
			// assertions: macOS may delay a new shell before its first statement.
			waitForProbe(t, started)
			selected := newProbeFixture(t, "selected", false)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			// Detection must finish while installation is still blocked on the
			// FIFO. The gate ordering, rather than elapsed time, proves progress.
			if err := m.Detect(selected.paths()).Wait(ctx); err != nil {
				t.Fatal(err)
			}
			if info, err := m.Get("codex"); err != nil || info.Path != selected.path {
				t.Fatal("explicit path was blocked by managed installation", info, err)
			}
			completionCtx, cancelCompletion := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancelCompletion()
			if err := releaseInstall(completionCtx); err != nil {
				t.Fatal(err)
			}
			var completion *Detection
			for {
				m.mu.Lock()
				busy := m.installing["codex"]
				completion = m.detection
				m.mu.Unlock()
				if !busy {
					break
				}
				if completionCtx.Err() != nil {
					t.Fatal("fixture installation did not finish")
				}
				time.Sleep(time.Millisecond)
			}
			if completion != nil {
				if err := completion.Wait(completionCtx); err != nil {
					t.Fatal(err)
				}
			}
			if info, err := m.Get("codex"); err != nil || info.Path != selected.path || info.Version != "selected" {
				t.Fatal("installation overwrote the newer explicit path", info, err)
			}
		})
	}
}
