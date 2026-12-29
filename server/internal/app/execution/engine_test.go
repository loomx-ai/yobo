package execution

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"yobo/server/internal/engine"
	"yobo/server/internal/engine/enginetest"
)

func TestEngineProcess(t *testing.T) { enginetest.Run() }

// Business tests use the same public runtime and execution interface as App.
// Every unavailable runtime has an explicit missing path, so fixture setup
// cannot discover user credentials or automatically download another engine.
func fakeEngineApp(t *testing.T, name string) (*Service, RuntimeInfo, string) {
	t.Helper()
	f := enginetest.New(t, name)
	missing := filepath.Join(f.Dir, "not-installed")
	paths := engine.Paths{CodexPath: missing, DeepSeekPath: missing, QoderPath: missing, AntigravityPath: missing, OpencodePath: missing}
	switch name {
	case "codex":
		paths.CodexPath = f.Path
	case "deepseek":
		paths.DeepSeekPath = f.Path
	case "qoder":
		paths.QoderPath = f.Path
	case "opencode":
		paths.OpencodePath = f.Path
	}
	m := newRuntimes(f.Dir)
	t.Cleanup(m.Close)
	m.SetKey("test-key")
	if err := m.Detect(paths).Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	info, err := m.Get(name)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	h, err := engine.New(ctx, f.Dir, m)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	a := &Service{ctx: ctx, dataDir: f.Dir, runtimes: m, engines: h}
	t.Cleanup(func() { cancel(); h.Close() })
	return a, info, f.Log
}

func fakeCodexApp(t *testing.T) (*Service, RuntimeInfo, string) {
	t.Helper()
	return fakeEngineApp(t, "codex")
}

func fakeACPApp(t *testing.T, name string) (*Service, RuntimeInfo, string) {
	t.Helper()
	return fakeEngineApp(t, name)
}

func codexTestContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}
