package client

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"yobo/server/internal/devicesync/internal/protocol"
)

func TestBackgroundScopesPrioritizeUserActionsWithinBudget(t *testing.T) {
	bots := map[string]Activity{}
	for i := range 15 {
		id := fmt.Sprintf("run-%02d", i)
		bots[id] = Activity{Scope: id}
	}
	bots["a"] = Activity{"question", 1}
	bots["b"] = Activity{"approval", 2}
	bots["duplicate"] = Activity{"approval", 2}
	got := BackgroundScopes(bots)
	if len(got) != StreamScopes-2 || !slices.Equal(got[:3], []string{"approval", "question", "run-00"}) ||
		!slices.Equal(got, BackgroundScopes(bots)) {
		t.Fatalf("unstable or unbounded background plan: %v", got)
	}
}

func TestRejectPartialRevisionAndIncompleteReplay(t *testing.T) {
	current := protocol.LiveFrame{LiveRevision: 2, Runs: []protocol.LiveRun{{RunID: "a", ThroughByte: 1, Text: "a", AttemptEpoch: "first"}}}
	next := protocol.LiveFrame{LiveRevision: 3, Runs: []protocol.LiveRun{{RunID: "a", FromByte: 1, ThroughByte: 2, Text: "b", AttemptEpoch: "first"}, {RunID: "missing"}}}
	if MergeLive(&current, next, false) || current.Runs[0].Text != "a" || current.LiveRevision != 2 {
		t.Fatal("partial revision was published")
	}
	next.Runs = next.Runs[:1]
	if !MergeLive(&current, next, false) || current.Runs[0].Text != "ab" || current.LiveRevision != 3 {
		t.Fatal("valid revision was lost")
	}
	body := strings.NewReader("event: commit_part\ndata: {\"index\":0,\"data\":\"YQ==\"}\n\n")
	if err := ReadEvents(body, func(string, []byte) error { t.Fatal("published partial event"); return nil }); err != protocol.ErrReset {
		t.Fatalf("truncated event must reset the subscription: %v", err)
	}
}
