package engine

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestWindowsRPCPipeDeadline(t *testing.T) {
	if os.Getenv("YOBO_TEST_RPC_STALL") == "1" {
		if !bufio.NewScanner(os.Stdin).Scan() {
			os.Exit(2)
		}
		fmt.Println(`{"id":1,"result":"ready"}`)
		time.Sleep(30 * time.Second)
		return
	}
	host, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	cmd := exec.Command(os.Args[0], "-test.run=^TestWindowsRPCPipeDeadline$")
	cmd.Env = append(os.Environ(), "YOBO_TEST_RPC_STALL=1")
	client, err := startRPC(host, cmd, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if result, err := client.Call(host, "hello", nil); err != nil || string(result) != `"ready"` {
		t.Fatalf("first RPC write failed: %s, %v", result, err)
	}
	ctx, cancel := context.WithTimeout(host, 500*time.Millisecond)
	defer cancel()
	before := time.Now()
	if _, err := client.Call(ctx, "stall", strings.Repeat("x", 1<<20)); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("blocked pipe: %v", err)
	}
	if time.Since(before) > 3*time.Second {
		t.Fatal("write exceeded the caller's deadline")
	}
	select {
	case <-client.ended:
	case <-time.After(3 * time.Second):
		t.Fatal("broken transport was not retired")
	}
	if !errors.Is(client.shutdownError(host, ErrExecutionUnknown), ErrExecutionUnknown) {
		t.Fatal("unexpected exit was reported as a confirmed cancellation")
	}
	stop()
	if !errors.Is(client.shutdownError(host, ErrExecutionUnknown), context.Canceled) {
		t.Fatal("job exit was not confirmed")
	}
}
