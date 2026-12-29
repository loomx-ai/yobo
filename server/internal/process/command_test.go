package process

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestTreeHelper(t *testing.T) {
	address := os.Getenv("YOBO_TEST_TREE_ADDRESS")
	if address == "" {
		return
	}
	if os.Getenv("YOBO_TEST_TREE_CHILD") != "" {
		conn, err := net.DialTimeout("tcp4", address, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		_, _ = io.Copy(io.Discard, conn)
		return
	}
	child := exec.Command(os.Args[0], "-test.run=^TestTreeHelper$")
	child.Env = append(os.Environ(), "YOBO_TEST_TREE_CHILD=1")
	if runtime.GOOS == "windows" {
		child.Stdout = os.Stdout
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(os.Getenv("YOBO_TEST_TREE_EXIT")); err == nil {
			os.Exit(0)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestCommandStopsDescendants(t *testing.T) {
	for _, mode := range []string{"cancel", "exit"} {
		t.Run(mode, func(t *testing.T) {
			listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			exit := filepath.Join(t.TempDir(), "exit")
			cmd := Manage(exec.CommandContext(ctx, os.Args[0], "-test.run=^TestTreeHelper$"))
			cmd.Env = append(os.Environ(), "YOBO_TEST_TREE_ADDRESS="+listener.Addr().String(), "YOBO_TEST_TREE_EXIT="+exit)
			done := make(chan error, 1)
			go func() {
				_, err := cmd.Output()
				done <- err
			}()
			_ = listener.SetDeadline(time.Now().Add(10 * time.Second))
			conn, err := listener.Accept()
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if mode == "cancel" {
				cancel()
			} else if err := os.WriteFile(exit, nil, 0600); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if (err != nil) != (mode == "cancel") {
					t.Fatalf("unexpected parent result: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("descendant held the command open")
			}
			_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
			if _, err := conn.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("descendant survived parent %s: %v", mode, err)
			}
			if runtime.GOOS == "windows" && !cmd.Exited() {
				t.Fatal("job still contains active processes")
			}
		})
	}
}

func TestCommandCancelledBeforeStart(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	cmd := Manage(exec.CommandContext(ctx, os.Args[0], "-test.run=^TestTreeHelper$"))
	if err := cmd.Run(); !errors.Is(err, context.Canceled) || cmd.Process != nil || cmd.Exited() {
		t.Fatalf("cancelled command started: %v, %v", cmd.Process, err)
	}
}
