package engine

import (
	"errors"
	"io"
	"os"
	"testing"
	"time"
)

func TestRPCWriteTimer(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	client := &rpc{in: writer}
	for range 2 {
		if _, err := client.writeWithTimer([]byte("ok\n"), time.Now().Add(100*time.Millisecond)); err != nil {
			t.Fatal(err)
		}
		frame := make([]byte, 3)
		if _, err := io.ReadFull(reader, frame); err != nil || string(frame) != "ok\n" {
			t.Fatalf("incomplete RPC frame: %q, %v", frame, err)
		}
		time.Sleep(120 * time.Millisecond)
	}
	done := make(chan error, 1)
	go func() {
		_, err := client.writeWithTimer(make([]byte, 4<<20), time.Now().Add(100*time.Millisecond))
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("blocked write: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timer failed to interrupt pipe write")
	}
	if _, err := writer.Write([]byte("late\n")); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("partial RPC transport remained writable: %v", err)
	}
}
