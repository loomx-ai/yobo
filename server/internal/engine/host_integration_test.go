//go:build integration

package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"yobo/server/internal/engine/enginetest"
	"yobo/server/internal/telemetry"
)

func TestRealEngineUsage(test *testing.T) {
	engine := os.Getenv("YOBO_TEST_ENGINE")
	if engine == "" || os.Getenv("YOBO_TEST_USAGE") != "1" {
		test.Skip("set YOBO_TEST_ENGINE and YOBO_TEST_USAGE=1 to send a synthetic prompt")
	}
	host := realHost(test)
	info, err := host.runtimes.Get(engine)
	if err != nil {
		test.Fatal(info.Status)
	}
	ctx, cancel := context.WithTimeout(test.Context(), 90*time.Second)
	defer cancel()
	var lock sync.Mutex
	steps := map[string]telemetry.Usage{}
	input := Input{Engine: engine, Prompt: "Reply with OK only. Do not use any tools, files, commands or web.",
		Directory: test.TempDir(), Followups: make(chan Followup), ApprovalMode: "ask",
		Model: os.Getenv("YOBO_TEST_USAGE_MODEL"), Usage: func(key string, usage telemetry.Usage) {
			lock.Lock()
			defer lock.Unlock()
			steps[key] = usage
		}}
	answer, err := host.Execute(ctx, input)
	if err != nil || answer == "" {
		if err != nil {
			for _, stage := range []string{"before becoming ready", "authentication", "Session Remote", "session/", "did not accept", "execution failed", "execution ended", "model", "stream", "context canceled", "deadline exceeded"} {
				if strings.Contains(err.Error(), stage) {
					test.Log("failure category", stage)
				}
			}
		}
		test.Fatalf("execution did not complete (%T), deadline %v", err, ctx.Err())
	}
	lock.Lock()
	defer lock.Unlock()
	if len(steps) == 0 {
		test.Fatal("no usage reported")
	}
	for _, usage := range steps {
		if usage.Total == nil || *usage.Total <= 0 {
			test.Fatal("no positive total")
		}
		counts := make([]any, 6)
		for index, count := range []*int64{usage.Input, usage.Read, usage.Write, usage.Output, usage.Reasoning, usage.Total} {
			if count != nil {
				if *count < 0 {
					test.Fatal("invalid count")
				}
				counts[index] = *count
			}
		}
		test.Log("uncached, read, write, output, reasoning, total", counts)
	}
}

func realHost(t *testing.T) *Host {
	t.Helper()
	dir := t.TempDir()
	m := NewRuntimes(filepath.Join(dir, "runtimes"))
	t.Cleanup(m.Close)
	paths := enginetest.RealPaths(t, os.Getenv("YOBO_TEST_ENGINE"))
	if err := m.Detect(Paths{
		CodexPath: paths["codex"], DeepSeekPath: paths["deepseek"], QoderPath: paths["qoder"],
		AntigravityPath: paths["antigravity"], OpencodePath: paths["opencode"],
	}).Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	h, err := New(context.Background(), dir, m)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	return h
}
