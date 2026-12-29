package eventsource

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("YOBO_EVENT_SOURCE_FIXTURE", dir)
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return dir, binary
}

func writeFixture(t *testing.T, path, value string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(value), 0600); err != nil {
		t.Fatal(err)
	}
}

func eventValue[T any](t *testing.T, values <-chan T) T {
	t.Helper()
	select {
	case value := <-values:
		return value
	case <-time.After(6 * time.Second):
		t.Fatal("timed out waiting for the event source")
		var zero T
		return zero
	}
}

func TestQueryRejectsOversizedCLIOutput(t *testing.T) {
	dir, binary := fixture(t)
	writeFixture(t, filepath.Join(dir, "snapshot.json"), "[]"+strings.Repeat(" ", 1<<20))
	query := Query{Command: []string{binary, "-test.run=^TestEventSourceFixtureProcess$", "--", "query"}}
	if err := query.Run(context.Background(), Config{}, func(bool) { t.Fatal("query accepted oversized output") }, func(Event) error { return nil }); err == nil {
		t.Fatal("query accepted oversized output")
	}
}

func TestQueryUsesFreshBaselineAfterFailure(t *testing.T) {
	dir, binary := fixture(t)
	path := filepath.Join(dir, "snapshot.json")
	writeSnapshot := func(ids ...string) {
		t.Helper()
		items := make([]Event, 0, len(ids))
		for _, id := range ids {
			items = append(items, Event{ID: id, Text: "Review request", CreatedAt: time.Now()})
		}
		payload, err := json.Marshal(items)
		if err != nil {
			t.Fatal(err)
		}
		writeFixture(t, path+".tmp", string(payload))
		if err := os.Rename(path+".tmp", path); err != nil {
			t.Fatal(err)
		}
	}
	query := Query{Command: []string{binary, "-test.run=^TestEventSourceFixtureProcess$", "--", "query"}, Interval: 10 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	statuses, events, done := make(chan bool, 4), make(chan Event, 8), make(chan error, 1)
	start := func() {
		go func() {
			done <- query.Run(ctx, Config{Kind: "query", Scope: "source-config-never-becomes-argv"}, func(online bool) { statuses <- online }, func(e Event) error { events <- e; return nil })
		}()
		if !eventValue(t, statuses) {
			t.Fatal("query did not connect after its baseline")
		}
	}
	writeSnapshot("previous")
	start()
	writeSnapshot("previous", "first")
	if got := eventValue(t, events); got.ID != "first" {
		t.Fatalf("initial query dispatched %+v", got)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := eventValue(t, done); err == nil {
		t.Fatal("query loss was not reported")
	}
	writeSnapshot("previous", "first", "gap")
	start()
	writeSnapshot("previous", "first", "gap", "second")
	if got := eventValue(t, events); got.ID != "second" {
		t.Fatalf("query replayed an existing item: %+v", got)
	}
	cancel()
	if err := eventValue(t, done); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled query returned %v", err)
	}
}

func TestEventSourceFixtureProcess(t *testing.T) {
	dir := os.Getenv("YOBO_EVENT_SOURCE_FIXTURE")
	separator := slices.Index(os.Args, "--")
	if dir == "" || separator < 0 {
		return
	}
	args := os.Args[separator+1:]
	switch {
	case slices.Equal(args, []string{"query"}):
		data, err := os.ReadFile(filepath.Join(dir, "snapshot.json"))
		if err != nil {
			os.Exit(1)
		}
		_, _ = os.Stdout.Write(data)
	default:
		os.Exit(2)
	}
	os.Exit(0)
}
