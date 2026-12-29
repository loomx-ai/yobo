//go:build integration

package engine

import (
	"context"

	"encoding/json"

	"os"
	"path/filepath"

	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRealQoderInstall(t *testing.T) {
	if os.Getenv("YOBO_TEST_INSTALL_QODER") != "1" {
		t.Skip("set YOBO_TEST_INSTALL_QODER=1 to download and verify the pinned native runtime")
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "engines"), 0700); err != nil {
		t.Fatal(err)
	}
	m := NewRuntimes(filepath.Join(dir, "runtimes"))
	if err := m.install(m.ctx, "qoder"); err != nil {
		t.Fatal(err)
	}
	info := m.find(context.Background(), "qoder", managedExecutable(filepath.Join(m.dir, "qoder"), "qoder"))
	if info.Status != "ready" || info.Version != installVersions["qoder"] {
		t.Fatal("native installation or login reuse failed", info.Status, info.Version, info.Error)
	}
	m.entries["qoder"] = info
	a, err := New(context.Background(), dir, m)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	models, err := a.Models(ctx, "qoder")
	if err != nil || len(models) == 0 {
		t.Fatal("installed runtime catalog failed", models, err)
	}
	var called atomic.Bool
	got, err := a.Execute(ctx, Input{Engine: "qoder", Model: os.Getenv("YOBO_TEST_QODER_MODEL"), Instructions: "Call yobo_ping exactly once, then reply with the returned text.", Prompt: "Call yobo_ping with value integration-check.", Tools: []ToolSpec{{"yobo_ping", "Integration test", schema(object{"value": field("value")}, "value")}}, Native: func(string) {}, Call: func(_ context.Context, _ string, _ json.RawMessage) (string, error) {
		called.Store(true)
		return "YOBO_NATIVE_INSTALL_OK", nil
	}})
	if err != nil || !called.Load() || !strings.Contains(got, "YOBO_NATIVE_INSTALL_OK") {
		t.Fatal("installed runtime tool call failed", got, err)
	}
	t.Log("Pinned native download, checksum, credential reuse, model catalog and tool call verified")
}
