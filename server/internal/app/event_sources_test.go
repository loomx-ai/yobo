package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"yobo/server/internal/engine"
	"yobo/server/internal/eventactions"
	"yobo/server/internal/eventsource"
	"yobo/server/internal/routines"
)

func TestHostConfiguresEventSourcesWithoutStartingThem(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "node", "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	cli := filepath.Join(bin, "gh")
	if err := os.WriteFile(cli, []byte("must not run"), 0700); err != nil {
		t.Fatal(err)
	}
	argv := []string{filepath.Join(dir, "query"), "inbox"}
	data, _ := json.Marshal(argv)
	t.Setenv("YOBO_EVENT_QUERY_ARGV", string(data))
	workers, _ := json.Marshal([]eventsource.Worker{{ID: "worker", Directory: dir, Routes: map[string]string{"inbox": "Inbox"}}})
	if err := os.WriteFile(filepath.Join(dir, "event-workers.json"), workers, 0600); err != nil {
		t.Fatal(err)
	}
	runtimes := engine.NewRuntimes(dir)
	defer runtimes.Close()
	sources := eventSources(dir, runtimes, nil)
	if sources.Actions.(eventactions.CLI).GH != cli || !slices.Equal(sources.Adapters["query"].(eventsource.Query).Command, argv) ||
		sources.Workers["worker"].Routes["inbox"] != "Inbox" || sources.DingTalk == nil ||
		sources.Adapters[routines.EventDingTalkKind] != sources.DingTalk || sources.DingTalk.Path() != runtimes.Path() {
		t.Fatal("host source configuration was not passed through")
	}
	t.Setenv("YOBO_EVENT_QUERY_ARGV", `["relative"]`)
	if eventSources(dir, runtimes, nil).Adapters["query"] != nil {
		t.Fatal("relative command must not be resolved from the host working directory")
	}
}
