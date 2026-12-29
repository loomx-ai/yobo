package dingtalkchannel

import (
	"testing"
	"time"
	"yobo/server/internal/state"
)

func TestDingTalkQueueNoticeStillUsesTheClock(t *testing.T) {
	today := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	snapshot := state.State{Runs: []state.Run{{ID: "run", DingTalkReceipt: "receipt", Status: "queued", Created: today.Format(time.RFC3339Nano)}}}

	if !CollectReplies(&snapshot, today.Add(10*time.Second)) || len(snapshot.DingTalkOutbox) != 0 {
		t.Fatal("a recent queued Run must wait until its notice is due")
	}
	later := today.Add(16 * time.Second)
	if CollectReplies(&snapshot, later) || len(snapshot.DingTalkOutbox) != 1 || snapshot.DingTalkOutbox[0].ID != "receipt:run:queued" {
		t.Fatalf("notice was not queued at the deadline: %+v", snapshot.DingTalkOutbox)
	}
	CollectReplies(&snapshot, later.Add(time.Second))
	if len(snapshot.DingTalkOutbox) != 1 {
		t.Fatal("queue notice was duplicated")
	}
}
