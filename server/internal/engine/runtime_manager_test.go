package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func isolatedRuntimes(t *testing.T) *RuntimeManager {
	t.Helper()
	t.Setenv("DSH_HOME", t.TempDir())
	m := NewRuntimes(t.TempDir())
	m.SetKey("fixture-key")
	t.Cleanup(m.Close)
	return m
}

func detectOnly(t *testing.T, engine string, paths Paths) (*RuntimeManager, *Detection) {
	t.Helper()
	manager := isolatedRuntimes(t)
	for _, other := range engines {
		if other != engine {
			manager.installing[other] = func() {}
		}
	}
	return manager, manager.Detect(paths)
}

func TestDetectionLeavesMissingAgentsUninstalled(t *testing.T) {
	original := executables["deepseek"]
	executables["deepseek"] = "yobo-missing-deepseek-fixture"
	t.Cleanup(func() { executables["deepseek"] = original })
	manager, request := detectOnly(t, "deepseek", Paths{})
	if err := request.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	if info, _ := manager.Get("deepseek"); info.Status != "missing" {
		t.Fatalf("detection started an installation: %+v", info)
	}
}

func TestNodePreparationWaitIsCancellable(t *testing.T) {
	m := isolatedRuntimes(t)
	nodeInstallGate <- struct{}{}
	defer func() { <-nodeInstallGate }()
	done := make(chan error, 1)
	go func() { done <- m.prepareNode(m.ctx) }()
	m.Close()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal("Node preparation wait ignored cancellation", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Node preparation was stuck waiting for another install")
	}
}

func TestCancelledRuntimeActivationPreservesExistingInstallation(t *testing.T) {
	m := isolatedRuntimes(t)
	existing := managedExecutable(filepath.Join(m.dir, "codex"), "codex")
	if err := os.MkdirAll(filepath.Dir(existing), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(existing, []byte("existing-installation"), 0700); err != nil {
		t.Fatal(err)
	}
	candidate := t.TempDir()
	ctx, cancel := context.WithCancel(m.ctx)
	cancel()
	if err := m.activateRuntime(ctx, candidate, "codex"); !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled installation was activated", err)
	}
	m.Close()
	if err := m.activateRuntime(context.Background(), candidate, "codex"); !errors.Is(err, context.Canceled) {
		t.Fatal("closed manager activated an installation", err)
	}
	if data, err := os.ReadFile(existing); err != nil || string(data) != "existing-installation" {
		t.Fatal("cancelled activation changed the existing installation", string(data), err)
	}
}

func TestRuntimeSetKey(t *testing.T) {
	for _, status := range []string{"ready", "authentication_required", "failed", "missing", "installing", "incompatible"} {
		t.Run(status, func(t *testing.T) {
			m := NewRuntimes(t.TempDir())
			original := RuntimeInfo{Engine: "deepseek", Path: "/test/dsh", Version: "0.2.1-rc.2", Status: status}
			m.entries["deepseek"] = original
			m.SetKey("test-key")
			if status != "ready" && status != "authentication_required" {
				if m.entries["deepseek"] != original {
					t.Fatalf("key changed an unusable runtime: %+v", m.entries["deepseek"])
				}
				return
			}
			info, err := m.Get("deepseek")
			if err != nil || !info.Authenticated || info.Version != original.Version {
				t.Fatalf("key did not enable detected runtime: %+v, %v", info, err)
			}
			m.SetKey("")
			info, err = m.Get("deepseek")
			if err == nil || info.Status != "authentication_required" || info.Authenticated {
				t.Fatalf("cleared key left runtime ready: %+v, %v", info, err)
			}
		})
	}
}
