//go:build integration

package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"

	"strings"
	"sync"
	"testing"
	"time"
)

func TestRealACPConcurrentSessions(t *testing.T) {
	engine := os.Getenv("YOBO_TEST_ENGINE")
	if engine != "deepseek" && engine != "qoder" && engine != "antigravity" {
		t.Skip("set YOBO_TEST_ENGINE=deepseek, qoder or antigravity for concurrent real ACP verification")
	}
	a := realHost(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	ids := make(chan string, 2)
	for _, owner := range []string{"YOBO_SESSION_A", "YOBO_SESSION_B"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			called := false
			got, err := a.Execute(ctx, Input{Engine: engine, Model: os.Getenv("YOBO_TEST_" + strings.ToUpper(engine) + "_MODEL"), Instructions: "Call yobo_ping exactly once, then reply with only the returned text.", Prompt: "Call yobo_ping with value " + owner, Tools: []ToolSpec{{"yobo_ping", "Integration probe", schema(object{"value": field("value")}, "value")}}, Native: func(id string) { ids <- id }, Call: func(_ context.Context, name string, raw json.RawMessage) (string, error) {
				called = true
				if name != "yobo_ping" || str(decode(raw), "value") != owner {
					t.Errorf("wrong tool owner %s: %s %s", owner, name, raw)
				}
				return owner, nil
			}})
			if err != nil || !called || !strings.Contains(got, owner) {
				t.Errorf("real session failed: %s %q %v", owner, got, err)
			}
		}()
	}
	wg.Wait()
	close(ids)
	seen := map[string]bool{}
	for id := range ids {
		if id == "" || seen[id] {
			t.Fatal("native sessions not isolated", id)
		}
		seen[id] = true
	}
	if len(seen) != 2 {
		t.Fatal("did not create two sessions")
	}
	server := a.acpServers[engine]
	if server == nil || server.leases != 0 {
		t.Fatal("shared runtime missing or still leased")
	}
	if engine == "qoder" || engine == "antigravity" {
		if _, err := a.Models(ctx, engine); err != nil {
			t.Fatal(err)
		}
		if a.acpServers[engine] != server {
			t.Fatal("catalog replaced process")
		}
	}
	t.Log(engine, "two concurrent native sessions completed independent tool calls on one process")
}

func TestRealACPCancelIsolationAndLongTool(t *testing.T) {
	engine := os.Getenv("YOBO_TEST_ENGINE")
	if engine != "deepseek" && engine != "qoder" && engine != "antigravity" {
		t.Skip("set YOBO_TEST_ENGINE=deepseek, qoder or antigravity for real cancellation and long-tool verification")
	}
	a := realHost(t)
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	firstCtx, cancelFirst := context.WithCancel(ctx)
	defer cancelFirst()
	started := make(chan string, 4)
	finishOther := make(chan struct{})
	type answer struct {
		text string
		err  error
	}
	one, two := make(chan answer, 1), make(chan answer, 1)
	run := func(ctx context.Context, owner string, result chan answer) {
		text, err := a.Execute(ctx, Input{Engine: engine, Model: os.Getenv("YOBO_TEST_" + strings.ToUpper(engine) + "_MODEL"),
			Instructions: "Call yobo_ping exactly once. Wait for it to finish, then reply with only its returned text. Do not retry.",
			Prompt:       "Call yobo_ping with value " + owner,
			Tools:        []ToolSpec{{"yobo_ping", "Integration probe; may take over one minute", schema(object{"value": field("value")}, "value")}},
			Call: func(ctx context.Context, name string, raw json.RawMessage) (string, error) {
				if name != "yobo_ping" || str(decode(raw), "value") != owner {
					t.Errorf("wrong tool owner %s: %s %s", owner, name, raw)
				}
				started <- owner
				if owner == "CANCEL_ME" {
					<-ctx.Done()
					return "", ctx.Err()
				}
				select {
				case <-finishOther:
					return "YOBO_SURVIVED", nil
				case <-ctx.Done():
					return "", ctx.Err()
				}
			}})
		result <- answer{text, err}
	}
	go run(firstCtx, "CANCEL_ME", one)
	go run(ctx, "KEEP_RUNNING", two)
	owners := map[string]bool{}
	for len(owners) < 2 {
		select {
		case owner := <-started:
			owners[owner] = true
		case got := <-one:
			t.Fatal("first session ended before tool call", got)
		case got := <-two:
			t.Fatal("other session ended before tool call", got)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	a.acpMu.Lock()
	server := a.acpServers[engine]
	a.acpMu.Unlock()
	cancelFirst()
	select {
	case got := <-one:
		if !errors.Is(got.err, context.Canceled) {
			t.Fatal("cancelled session returned", got)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// Exceed ACP's default 60-second MCP timeout to cover approval waits.
	select {
	case got := <-two:
		t.Fatal("other session stopped while its tool was waiting", got)
	case <-time.After(65 * time.Second):
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	close(finishOther)
	select {
	case got := <-two:
		if got.err != nil || !strings.Contains(got.text, "YOBO_SURVIVED") {
			t.Fatal("surviving session failed", got)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if a.acpServers[engine] != server || server.unhealthy != nil {
		t.Fatal("shared process replaced or unhealthy")
	}
	t.Log(engine, "cancelled one session while another completed a tool taking over 65 seconds on the same process")
}
