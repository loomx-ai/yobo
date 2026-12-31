package execution

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"yobo/server/internal/engine"
	"yobo/server/internal/engine/enginetest"
)

// Native process setup has its own budget. Close and durable selection keep
// their separate three-second response deadlines after the fixture is ready.
const runtimeFixtureTimeout = 10 * time.Second

func fixtureACPPaths(path string) map[string]string {
	manager := newRuntimes(filepath.Dir(path))
	defer manager.Close()
	paths := map[string]string{}
	for _, info := range manager.Infos() {
		if engine.ExternalSetup(info.Engine) != "" {
			paths[info.Engine] = path
		}
	}
	return paths
}

func runtimeProbeFixture(t *testing.T) (path, started, release string) {
	t.Helper()
	dir := t.TempDir()
	path, started, release = filepath.Join(dir, "agent"), filepath.Join(dir, "started"), filepath.Join(dir, "release")
	script := fmt.Sprintf(`#!/bin/sh
case "$1" in
--version) : > %q; while [ ! -f %q ]; do /bin/sleep 0.01; done; echo fixture;;
login) exit 0;;
status) echo '{"logged_in":true}';;
--cli) echo '{"loggedIn":true}';;
auth) echo '1 credential';;
acp|--acp|agent|server|exec|"")
  [ "$2" = --help ] && exit 1
  while IFS= read -r request; do
    case "$request" in
      *'"initialize"'*) echo '{"id":1,"result":{"protocolVersion":1,"agentCapabilities":{}}}';;
      *'"session/new"'*) echo '{"id":2,"result":{"sessionId":"test","models":{"availableModels":[{"modelId":"test"}]}}}';;
    esac
  done;;
*) exit 1;;
esac
`, started, release)
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return path, started, release
}

func TestRuntimeSettingsSaveAndRefreshKeepLatestConfiguration(t *testing.T) {
	t.Setenv("DSH_HOME", t.TempDir())
	pathA, _, releaseA := runtimeProbeFixture(t)
	pathB, _, releaseB := runtimeProbeFixture(t)
	s, err := OpenStore(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	m := newRuntimes(t.TempDir())
	m.SetKey("fixture-key")
	t.Cleanup(m.Close)
	a := &Service{store: s, runtimes: m}
	st, _ := s.Snapshot()
	settings := st.Settings
	settings.CodexPath, settings.DeepSeekPath, settings.QoderPath = pathA, pathA, pathA
	settings.AntigravityPath = pathA
	settings.OpencodePath = pathA + ".unselected"
	settings.ACPPaths = fixtureACPPaths(pathA)
	if err := s.Update("fixture", "", "", func(st *State) error { st.Settings = settings; return nil }); err != nil {
		t.Fatal(err)
	}
	var calls sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 12; i++ {
		calls.Add(1)
		go func(i int) {
			defer calls.Done()
			<-start
			if i%3 == 0 {
				a.DetectRuntimes()
				return
			}
			p := settings
			if i%2 == 0 {
				p.CodexPath, p.DeepSeekPath, p.QoderPath = pathB, pathB, pathB
				p.AntigravityPath = pathB
				p.ACPPaths = fixtureACPPaths(pathB)
			}
			if err := a.SaveSettings(p); err != nil {
				t.Error(err)
			}
		}(i)
	}
	close(start)
	calls.Wait()
	st, _ = s.Snapshot()
	for _, path := range []string{releaseA, releaseB} {
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Await this exact final scan, rather than polling an entry that an older
	// same-path scan could already have published. The assertion concerns
	// ordering, not native process startup latency.
	ctx, cancel := context.WithTimeout(context.Background(), runtimeFixtureTimeout)
	defer cancel()
	if err := m.LatestDetection().Wait(ctx); err != nil {
		t.Fatalf("latest configuration scan did not complete: %v; runtimes: %+v", err, m.Infos())
	}
	m.Close()
	for _, info := range m.Infos() {
		path, status := st.Settings.CodexPath, "ready"
		switch info.Engine {
		case "antigravity":
			path, status = st.Settings.AntigravityPath, "incompatible"
		case "opencode":
			path, status = st.Settings.OpencodePath, "failed"
		}
		if info.Path != path || info.Status != status {
			t.Fatal("settings and detection were published in different orders", info)
		}
	}
}

func TestAppCloseJoinsStartupDetection(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "fixture-key")
	t.Setenv("DSH_HOME", t.TempDir())
	path, started, _ := runtimeProbeFixture(t)
	dir := t.TempDir()
	s, err := OpenStore(dir, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Update("fixture", "", "", func(st *State) error {
		st.Settings.CodexPath, st.Settings.DeepSeekPath, st.Settings.QoderPath = path, path, path
		st.Settings.DefaultEngine = ""
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	a, closeApp, err := OpenTestApp(dir, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeApp)
	deadline := time.Now().Add(runtimeFixtureTimeout)
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("startup detection did not reach the fixture")
		}
		time.Sleep(time.Millisecond)
	}
	closed := make(chan struct{})
	go func() { closeApp(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("App.Close did not stop startup detection")
	}
	for _, info := range a.runtimes.Infos() {
		if info.Status != "detecting" || info.Path != "" {
			t.Fatal("shutdown detection published runtime state", info)
		}
	}
	if _, err := a.store.Events(0); err == nil {
		t.Fatal("App.Close left the Store open")
	}
	if err := a.runtimes.Detect(engine.Paths{CodexPath: path}).Wait(context.Background()); err == nil {
		t.Fatal("closed App accepted another detection")
	}
	reopened, err := OpenStore(dir, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	st, _ := reopened.Snapshot()
	if st.Settings.DefaultEngine != "" {
		t.Fatal("cancelled startup detection saved a default engine")
	}
}

func TestStartupCatchUpWaitsForRuntime(t *testing.T) {
	t.Run("runtime detection", func(t *testing.T) { testStartupCatchUp(t, false, "fixture-key") })
	t.Run("saved credential", func(t *testing.T) { testStartupCatchUp(t, true, "fixture-key") })
	t.Run("missing credential", func(t *testing.T) { testStartupCatchUp(t, true, "") })
}

func testStartupCatchUp(t *testing.T, restore bool, key string) {
	t.Helper()
	var desktopKey chan string
	if restore {
		desktopKey = make(chan string, 1)
		t.Setenv("DEEPSEEK_API_KEY", "")
	} else {
		t.Setenv("DEEPSEEK_API_KEY", key)
	}
	t.Setenv("DSH_HOME", t.TempDir())
	path, started, release := runtimeProbeFixture(t)
	native := enginetest.New(t, "deepseek")
	probe, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	script := strings.Replace(string(probe), "*) exit 1;;", fmt.Sprintf("*) [ \"$DEEPSEEK_API_KEY\" = fixture-key ] || exit 1; exec %q \"$@\";;", native.Path), 1)
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	s, err := OpenStore(dir, dir)
	if err != nil {
		t.Fatal(err)
	}
	at := stamp(time.Now().Add(-time.Minute))
	if err := s.Update("fixture", "", "", func(st *State) error {
		missing := filepath.Join(dir, "not-installed")
		st.Settings.CodexPath, st.Settings.DeepSeekPath, st.Settings.QoderPath = missing, path, missing
		st.Settings.AntigravityPath = missing
		st.Settings.OpencodePath = missing
		st.Settings.ACPPaths = fixtureACPPaths(missing)
		st.Settings.DefaultEngine, st.Bots[0].Engine = "deepseek", "deepseek"
		st.Routines = append(st.Routines, Routine{
			ID: ID(), BotID: st.Bots[0].ID, ConversationID: st.Conversations[0].ID,
			Name: "Offline routine", Instructions: "Check", Workdir: dir,
			Enabled: true, NextAt: at, Schedule: RoutineSchedule{Kind: "once", TimeZone: "UTC", OnceAt: at},
		})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	a, closeApp, err := OpenTestApp(dir, dir, desktopKey)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeApp)
	ctx, cancel := context.WithTimeout(context.Background(), runtimeFixtureTimeout)
	defer cancel()
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("startup detection did not reach DeepSeek")
		}
		time.Sleep(time.Millisecond)
	}
	finishProbe := func() {
		t.Helper()
		if err := os.WriteFile(release, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := a.runtimes.LatestDetection().Wait(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if restore {
		finishProbe()
		if info, _ := a.runtimes.Get("deepseek"); info.Status != "authentication_required" {
			t.Fatalf("initial probe did not finish before credential restoration: %s", info.Status)
		}
	}
	a.TickRoutines(time.Now())
	st, _ := a.store.Snapshot()
	if len(st.Occurrences) != 0 || st.Routines[0].HoldReason != "" || st.Routines[0].NextAt != at {
		t.Fatalf("startup consumed the offline occurrence before DeepSeek was ready: hold=%q occurrences=%+v", st.Routines[0].HoldReason, st.Occurrences)
	}
	if restore {
		desktopKey <- key
		for a.restoringKey.Load() && ctx.Err() == nil {
			time.Sleep(time.Millisecond)
		}
		if ctx.Err() != nil {
			t.Fatal("desktop credential was not restored")
		}
	} else {
		finishProbe()
	}
	a.TickRoutines(time.Now())
	a.TickRoutines(time.Now())
	st, _ = a.store.Snapshot()
	if key == "" {
		if len(st.Occurrences) != 1 || st.Occurrences[0].Disposition != "skipped" || st.Routines[0].HoldReason != "deepseek runtime or authentication is unavailable." || len(st.WorkItems) != 0 {
			t.Fatalf("missing authentication did not hold the routine: %+v", st.Occurrences)
		}
		return
	}
	if len(st.Occurrences) != 1 || st.Occurrences[0].Disposition != "dispatched" || st.Occurrences[0].ScheduledFor != at || len(st.WorkItems) != 1 {
		t.Fatalf("startup did not dispatch the original occurrence exactly once: %+v", st.Occurrences)
	}
	w := waitWorkContext(t, ctx, a, st.WorkItems[0].ID, "completed")
	if !strings.Contains(w.Result, "Offline routine") {
		t.Fatal("the native fixture did not receive the catch-up prompt")
	}
}

func TestQueuedRoutineWaitsForRuntimeDetection(t *testing.T) {
	a := workApp(t)
	r := saveTestRoutine(t, a)
	out := controlTestRoutine(t, a, r, "run")
	path, _, release := runtimeProbeFixture(t)
	missing := filepath.Join(t.TempDir(), "not-installed")
	a.runtimes = newRuntimes(t.TempDir())
	t.Cleanup(a.runtimes.Close)
	detection := a.runtimes.Detect(engine.Paths{
		CodexPath: path, DeepSeekPath: missing, QoderPath: missing, AntigravityPath: missing, OpencodePath: missing,
		ACPPaths: fixtureACPPaths(missing),
	})
	a.execute = func(context.Context, engineInput) (string, error) { return "done", nil }
	a.DispatchNext()
	if activeRunCount(a) != 0 {
		t.Fatal("recovered routine left the queue before detection completed")
	}
	if err := os.WriteFile(release, nil, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), runtimeFixtureTimeout)
	defer cancel()
	if err := detection.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	a.DispatchNext()
	waitWork(t, a, out.WorkItemID, "completed")
}

func TestInitialEngineSelectionFollowsCredentialRefresh(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "")
	t.Setenv("DSH_HOME", t.TempDir())
	codex, started, releaseCodex := runtimeProbeFixture(t)
	deepseek, _, releaseDeepSeek := runtimeProbeFixture(t)
	script, err := os.ReadFile(codex)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(codex, []byte(strings.Replace(string(script), "echo fixture;;", "exit 1;;", 1)), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(releaseDeepSeek, nil, 0600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	s, err := OpenStore(dir, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Update("fixture", "", "", func(st *State) error {
		st.Settings.CodexPath = codex
		st.Settings.DeepSeekPath = deepseek
		st.Settings.QoderPath = filepath.Join(dir, "not-installed")
		st.Settings.AntigravityPath = st.Settings.QoderPath
		st.Settings.OpencodePath = st.Settings.QoderPath
		st.Settings.DefaultEngine = ""
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	a, closeApp, err := OpenTestApp(dir, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeApp)
	deadline := time.Now().Add(runtimeFixtureTimeout)
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("initial detection did not start")
		}
		time.Sleep(time.Millisecond)
	}
	initial := a.runtimes.LatestDetection()
	a.updateRuntimeKey("fixture-key", false)
	replacement := a.runtimes.LatestDetection()
	if replacement == initial {
		t.Fatal("credential update did not replace the initial scan")
	}
	if err = os.WriteFile(releaseCodex, nil, 0600); err != nil {
		t.Fatal(err)
	}
	// Native process startup belongs to fixture setup. Do not spend the
	// default-selection response budget while the replacement scan is running.
	scanCtx, cancelScan := context.WithTimeout(context.Background(), runtimeFixtureTimeout)
	defer cancelScan()
	if err = replacement.Wait(scanCtx); err != nil {
		t.Fatal("replacement detection did not complete", err)
	}
	cancelScan()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for {
		st, _ := a.store.Snapshot()
		if st.Settings.DefaultEngine == "deepseek" && st.Bots[0].Engine == "deepseek" {
			break
		}
		if ctx.Err() != nil {
			t.Fatalf("replacement scan left the initial engine unset: default=%q bot=%q", st.Settings.DefaultEngine, st.Bots[0].Engine)
		}
		time.Sleep(time.Millisecond)
	}
}
