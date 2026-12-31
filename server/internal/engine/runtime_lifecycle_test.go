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
		script += fmt.Sprintf("echo $$ >> %q\n", f.pid)
	}
	script += fmt.Sprintf(": > %q\n", f.started)
	if f.blocked {
		script += fmt.Sprintf("while [ ! -f %q ]; do /bin/sleep 0.01; done\n", f.release)
	}
	script += fmt.Sprintf("echo %q;;\nlogin) exit 0;;\nstatus) echo '{\"logged_in\":true}';;\n", version)
	script += `--cli) echo '{"loggedIn":true}';;
auth) echo '1 credential';;
acp|--acp|agent|server|exec|"")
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
            echo '{"id":2,"result":{"sessionId":"probe","models":{"availableModels":[{"modelId":"test"}]}}}'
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

func TestAgentBrowserLogin(t *testing.T) {
	for _, test := range []struct{ name, args, region string }{
		{"codex", "login", ""}, {"qoder", "login", ""}, {"antigravity", "acp --login --app-data-dir yobo-antigravity-cli", ""},
		{"cursor", "login", ""}, {"copilot", "login --web-flow", ""}, {"grok", "login --oauth", ""},
		{"kimi", "login --region mainland-cn", "cn"}, {"kimi", "login --region global", "global"},
		{"minimax", "login --region cn", "cn"}, {"minimax", "login --region global", "global"},
		{"gemini", "oauth-personal", ""}, {"codebuddy", "external", ""}, {"cline", "cline", ""},
		{"qoder-cn", "login", ""}, {"auggie", "auth login --headless", ""}, {"devin", "auth login", ""},
		{"kiro", "login --license free", ""}, {"zcode", "login bigmodel", "cn"}, {"zcode", "login zai", "global"},
	} {
		t.Run(test.name+test.region, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "agent")
			if test.name == "zcode" {
				t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
				path = filepath.Join(dir, "zcode")
			}
			t.Setenv("YOBO_TEST_EXPECT", test.args)
			t.Setenv("YOBO_TEST_SIGNED_IN", filepath.Join(dir, "signed-in"))
			script := `#!/bin/sh
case "$*" in
  --version) echo 2.12.0;;
  "auth status")
    if test -f "$YOBO_TEST_SIGNED_IN"; then echo 'Logged in'; else echo 'Not logged in.'; fi;;
  "login status") test -f "$YOBO_TEST_SIGNED_IN";;
  "status -o json")
    if test -f "$YOBO_TEST_SIGNED_IN"; then echo '{"logged_in":true}'; else echo '{"logged_in":false}'; fi;;
  "acp --help") echo --process-per-session;;
  "$YOBO_TEST_EXPECT") : > "$YOBO_TEST_SIGNED_IN";;
  acp*|--acp*|server|"agent stdio")
    while IFS= read -r request; do
      case "$request" in
        *'"initialize"'*) echo '{"id":1,"result":{"protocolVersion":1,"agentInfo":{"name":"Antigravity ACP Server"},"agentCapabilities":{"sessionCapabilities":{"close":{}},"mcpCapabilities":{"http":true}}}}';;
        *'"authenticate"'*)
          case "$request" in
            *'"methodId":"'"$YOBO_TEST_EXPECT"'"'*) : > "$YOBO_TEST_SIGNED_IN"; echo '{"id":2,"result":{}}';;
            *) exit 11;;
          esac;;
        *'"session/new"'*)
          if test -f "$YOBO_TEST_SIGNED_IN"; then
            echo '{"id":2,"result":{"sessionId":"test"}}'
          else
            echo '{"id":2,"error":{"code":-32000,"message":"Authentication required"}}'
          fi;;
        *'"session/close"'*) echo '{"id":3,"result":{}}';;
        *) exit 12;;
      esac
    done;;
  *) exit 13;;
esac`
			if err := os.WriteFile(path, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			manager := isolatedRuntimes(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			info := manager.Probe(ctx, test.name, path)
			if info.Authenticated || info.Status != "authentication_required" {
				t.Fatal("expected signed-out agent", info)
			}
			manager.entries[test.name] = info
			if err := manager.LoginAgent(ctx, test.name, LoginOptions{Path: path, Region: test.region}); err != nil {
				t.Fatal(err)
			}
			if info, err := manager.Get(test.name); err != nil || !info.Authenticated {
				t.Fatal("sign-in was not confirmed", info, err)
			}
		})
	}
}

func claudeFixture(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "claude-agent-acp")
	body := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo " + installVersions["claude"] + "; exit 0; fi\n" + script
	if err := os.WriteFile(path, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestClaudeAuthenticationStatus(t *testing.T) {
	manager := isolatedRuntimes(t)
	for _, test := range []struct {
		output, status, account, method string
		exit                            int
	}{
		{`{"loggedIn":false}`, "authentication_required", "", "cli", 1},
		{`{"loggedIn":true,"email":" user@example.com "}`, "ready", "user@example.com", "cli", 0},
		{`{"loggedIn":true,"authMethod":"api_key","email":"hidden","apiKey":"private"}`, "ready", "", "api_key", 0},
		{`{"loggedIn":true}`, "failed", "", "cli", 1},
		{`{"loggedIn":false}`, "failed", "", "cli", 2},
		{`{"email":"hidden"}`, "failed", "", "cli", 0},
		{`invalid response`, "failed", "", "cli", 0},
	} {
		path := claudeFixture(t, fmt.Sprintf("[ \"$*\" = '--cli auth status --json' ] || exit 9\necho '%s'\nexit %d\n", test.output, test.exit))
		info := manager.Probe(t.Context(), "claude", path)
		if info.Status != test.status || info.Authenticated != (test.status == "ready") || info.Account != test.account || info.AuthMode != test.method {
			t.Fatal("incorrect Claude login status", info)
		}
		if strings.Contains(info.Error, "private") || strings.Contains(info.Error, test.output) {
			t.Fatal("status output exposed in error")
		}
	}
}

func TestClaudeLoginRequiresVerifiedAccount(t *testing.T) {
	path := claudeFixture(t, `case "$*" in
  "--cli auth login") echo "$YOBO_TEST_CLAUDE_USER" > user;;
  "--cli auth status --json")
    if [ -s user ] && read -r email < user && [ -n "$email" ]; then
      printf '{"loggedIn":true,"email":"%s"}\n' "$email"
    else
      echo '{"loggedIn":false}'
      exit 1
    fi;;
  *) exit 9;;
esac`)
	manager, request := detectOnly(t, "claude", Paths{ACPPaths: map[string]string{"claude": path}})
	if err := request.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Setenv("YOBO_TEST_CLAUDE_USER", "")
	if err := manager.LoginAgent(t.Context(), "claude", LoginOptions{}); err == nil {
		t.Fatal("login reported success without an authenticated account")
	}
	for _, email := range []string{"first@example.com", "second@example.com"} {
		t.Setenv("YOBO_TEST_CLAUDE_USER", email)
		if err := manager.LoginAgent(t.Context(), "claude", LoginOptions{}); err != nil {
			t.Fatal(err)
		}
		if info, err := manager.Get("claude"); err != nil || !info.Authenticated || info.Account != email {
			t.Fatal("account did not refresh", info, err)
		}
	}
}

func TestClaudeLoginCancellation(t *testing.T) {
	started := filepath.Join(t.TempDir(), "started")
	path := claudeFixture(t, fmt.Sprintf(`case "$*" in
  "--cli auth login") echo $$ > %q; exec /bin/sleep 60;;
  "--cli auth status --json") echo '{"loggedIn":false}'; exit 1;;
  *) exit 9;;
esac`, started))
	manager, request := detectOnly(t, "claude", Paths{ACPPaths: map[string]string{"claude": path}})
	if err := request.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- manager.LoginAgent(ctx, "claude", LoginOptions{}) }()
	waitForProbe(t, started)
	if err := manager.LoginAgent(ctx, "claude", LoginOptions{}); err == nil {
		t.Fatal("concurrent login allowed")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("login did not stop when the request was cancelled")
	}
	if err := syscall.Kill(readFixturePID(t, started), 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatal("login process still running", err)
	}
	if info, _ := manager.Get("claude"); info.Status != "authentication_required" {
		t.Fatal("cancelled login changed the account", info)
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
	closed := make(chan struct{})
	go func() { m.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("Close did not cancel its blocked probe")
	}
	for _, value := range strings.Fields(string(raw)) {
		pid, err := strconv.Atoi(value)
		if err != nil || !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			t.Fatal("probe process survived Close", value)
		}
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

func writeTestNPM(t *testing.T, dir, script string) {
	t.Helper()
	for name, body := range map[string]string{"npm": script, "node": "#!/bin/sh\necho v24.15.0\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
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
--version) echo codex-cli 0.166.0;;
login) exit 0;;
*) exit 1;;
esac
EXECUTABLE
/bin/chmod 700 "$3/node_modules/.bin/codex"
`
			} else {
				script += "exit 1\n"
			}
			writeTestNPM(t, dir, script)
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
				busy := m.installing["codex"] != nil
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
