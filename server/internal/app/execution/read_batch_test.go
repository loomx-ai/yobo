package execution

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReadBatchOverlapsIndependentCalls(t *testing.T) {
	started := map[string]chan struct{}{"first": make(chan struct{}), "second": make(chan struct{})}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	raw := json.RawMessage(`{"calls":[{"tool":"read_file","path":"first"},{"tool":"read_file","path":"second"}]}`)
	got, err := readBatch(ctx, raw, func(_, path string) (string, error) {
		close(started[path])
		for _, ch := range started {
			select {
			case <-ch:
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		return path, nil
	})
	if err != nil || got != `[{"output":"first"},{"output":"second"}]` {
		t.Fatalf("overlapping reads returned %q, %v", got, err)
	}
}

func TestReadBatchUsesAuthorizedTools(t *testing.T) {
	a := workApp(t)
	r := seedRun(t, a)
	if err := os.WriteFile(filepath.Join(r.Workdir, "known.txt"), []byte("expected content"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	raw := json.RawMessage(`{"calls":[{"tool":"list_files","path":"."},{"tool":"read_file","path":"known.txt"},{"tool":"read_file","path":"attachment:unbound"},{"tool":"read_file","path":"../outside"}]}`)
	got, err := a.tool(ctx, r, "read_batch", raw)
	want := `[{"output":"known.txt"},{"output":"expected content"},{"error":"The attachment is not authorized for this work."},{"error":"The path must be within the authorized working directory."}]`
	if err != nil || got != want {
		t.Fatalf("read_batch = %q, %v; want %q", got, err, want)
	}
	for _, raw := range []string{
		`{"calls":[{"tool":"read_file","path":"known.txt"},{"tool":"write_file","path":"known.txt"}]}`,
		`{"calls":[{"tool":"read_batch","path":"."}]}`,
		`{"calls":[{},{},{},{},{}]}`,
		`{"calls":[]}`,
	} {
		if _, err := a.tool(ctx, r, "read_batch", json.RawMessage(raw)); err == nil {
			t.Fatalf("accepted invalid batch %s", raw)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := a.tool(cancelled, r, "read_batch", raw); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled batch returned %v", err)
	}
	st, _ := a.store.Snapshot()
	var reads, lists int
	for _, record := range st.Tools {
		switch record.Name {
		case "read_file":
			reads++
		case "list_files":
			lists++
		case "read_batch":
		default:
			t.Fatalf("unexpected tool invocation %q", record.Name)
		}
	}
	if reads != 3 || lists != 1 || len(st.Approvals) != 0 {
		t.Fatalf("got %d reads, %d lists, %d approvals", reads, lists, len(st.Approvals))
	}
}
