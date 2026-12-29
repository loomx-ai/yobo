package engine

import (
	"context"
	"encoding/json"

	"testing"
	"time"
	"yobo/server/internal/engine/enginetest"
)

func TestEngineProcess(t *testing.T) { enginetest.Run() }

func fakeHost(t *testing.T, name string) (*Host, RuntimeInfo, string) {
	t.Helper()
	f := enginetest.New(t, name)
	m := NewRuntimes(f.Dir)
	m.key = "test-key"
	info := RuntimeInfo{Engine: name, Path: f.Path, Status: "ready", Version: "test"}
	if name == "qoder" {
		info.Version = installVersions[name]
	}
	m.entries[name] = info
	h, err := New(context.Background(), f.Dir, m)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	return h, info, f.Log
}

func fakeCodexHost(t *testing.T) (*Host, RuntimeInfo, string) {
	t.Helper()
	return fakeHost(t, "codex")
}

func fakeACPHost(t *testing.T, name string) (*Host, RuntimeInfo, string) {
	t.Helper()
	return fakeHost(t, name)
}

func codexTestContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func schema(properties object, required ...string) object {
	return object{"type": "object", "properties": properties, "required": required, "additionalProperties": false}
}

func field(description string) object {
	return object{"type": "string", "description": description}
}

func TestHostCloseStopsExecutionsAndDrainsTools(t *testing.T) {
	for _, name := range []string{"codex", "deepseek", "qoder"} {
		t.Run(name, func(t *testing.T) {
			h, _, _ := fakeHost(t, name)
			ctx := codexTestContext(t)
			started, stopped := make(chan struct{}), make(chan struct{})
			done := make(chan error, 1)
			prompt := "call"
			if name == "codex" {
				prompt = "blocked-tool"
			}
			go func() {
				_, err := h.Execute(ctx, Input{Engine: name, Prompt: prompt, Tools: []ToolSpec{{Name: "shared_tool"}}, Call: func(ctx context.Context, _ string, _ json.RawMessage) (string, error) {
					close(started)
					<-ctx.Done()
					close(stopped)
					return "", ctx.Err()
				}})
				done <- err
			}()
			select {
			case <-started:
			case err := <-done:
				t.Fatal("execution ended before its tool started", err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			h.Close()
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("closed host completed a running execution")
				}
			case <-ctx.Done():
				t.Fatal("execution did not stop after Close")
			}
			select {
			case <-stopped:
			default:
				t.Fatal("Execute returned before its local tool stopped")
			}
			if _, err := h.Execute(ctx, Input{Engine: name, Prompt: "quick"}); err == nil {
				t.Fatal("closed host started another execution")
			}
		})
	}
}
