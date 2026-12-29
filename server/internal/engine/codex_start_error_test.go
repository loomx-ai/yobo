package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// Drive the real RPC deadlines in virtual time without waiting on a subprocess.
func TestCodexSlowThreadStart(t *testing.T) {
	for _, tc := range []struct {
		name        string
		threadDelay time.Duration
		turnDelay   time.Duration
		want        error
	}{
		{"after wake", 72 * time.Second, 0, nil},
		{"separate turn deadline", 115 * time.Second, 10 * time.Second, nil},
		{"cancel before reply", 72 * time.Second, 0, context.Canceled},
		{"timeout before reply", 125 * time.Second, 0, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				testCodexThreadStart(t, tc.threadDelay, tc.turnDelay, tc.want)
			})
		})
	}
}

func testCodexThreadStart(t *testing.T, threadDelay, turnDelay time.Duration, want error) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	client := &rpc{in: writer, writing: make(chan struct{}, 1), pending: map[string]chan wire{}, ended: make(chan struct{})}
	server := &codexServer{client: client, sessions: map[string]*codexSession{}}
	host := &Host{ctx: context.Background(), codexServer: server}
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		_, err := host.codex(ctx, RuntimeInfo{}, Input{Prompt: "Review changes"})
		done <- err
	}()

	requests := json.NewDecoder(reader)
	request := func(method string) chan wire {
		t.Helper()
		synctest.Wait()
		select {
		case err := <-done:
			t.Fatalf("execution ended before %s: %v", method, err)
		default:
		}
		if len(client.pending) != 1 {
			t.Fatalf("expected one pending %s", method)
		}
		var req wire
		if err := requests.Decode(&req); err != nil || req.Method != method {
			t.Fatalf("expected %s, got %s (%v)", method, req.Method, err)
		}
		return client.pending[string(req.ID)]
	}
	thread := request("thread/start")
	if want == context.Canceled {
		cancel()
	}
	time.Sleep(threadDelay)
	synctest.Wait()
	if want != nil {
		select {
		case err := <-done:
			if !errors.Is(err, want) || errors.Is(err, ErrExecutionUnknown) {
				t.Fatalf("unexpected pre-turn error: %v", err)
			}
			if want == context.DeadlineExceeded && !strings.Contains(err.Error(), "Codex session creation") {
				t.Fatalf("missing timeout phase: %v", err)
			}
		default:
			t.Fatal("still waiting for thread after cancellation or timeout")
		}
	}
	thread <- wire{Result: json.RawMessage(`{"thread":{"id":"worker","ephemeral":true}}`)}
	if want == nil {
		turn := request("turn/start")
		time.Sleep(turnDelay)
		turn <- wire{Result: json.RawMessage(`{"turn":{"id":"turn-1"}}`)}
		server.dispatch(wire{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"worker","turn":{"id":"turn-1","status":"completed"}}`)})
	}
	request("thread/unsubscribe") <- wire{Result: json.RawMessage(`{}`)}
	if want == nil {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

func TestCodexTurnStartRejectionAndDisconnect(t *testing.T) {
	for _, tc := range []struct {
		prompt string
		want   error
	}{
		{"reject-schema", errRPCInvalidParams},
		{"disconnect-before-start-reply", ErrExecutionUnknown},
	} {
		t.Run(tc.prompt, func(t *testing.T) {
			host, _, logPath := fakeCodexHost(t)
			_, err := host.Execute(codexTestContext(t), Input{Engine: "codex", Prompt: tc.prompt, OutputSchema: schema(object{})})
			if !errors.Is(err, tc.want) || errors.Is(err, ErrExecutionUnknown) != (tc.want == ErrExecutionUnknown) {
				t.Fatalf("unexpected turn/start error: %v", err)
			}
			if tc.want == errRPCInvalidParams && !strings.Contains(err.Error(), "unsupported outputSchema") {
				t.Fatalf("rejection lost its cause: %v", err)
			}
			log, err := os.ReadFile(logPath)
			if err != nil || strings.Count(string(log), "turn/start ") != 1 {
				t.Fatalf("expected one turn/start, got %q, %v", log, err)
			}
		})
	}
}
