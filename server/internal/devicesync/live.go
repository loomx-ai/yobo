package devicesync

import (
	"slices"
	"strings"
	"unicode/utf8"

	"yobo/server/internal/devicesync/internal/protocol"
)

type liveRun = protocol.LiveRun
type liveFrame = protocol.LiveFrame

func liveUpdates(before, current []liveRun) (string, []liveRun) {
	if before == nil || len(before) != len(current) {
		return "live_snapshot", current
	}
	var deltas []liveRun
	for i, next := range current {
		old := before[i]
		if next.RunID != old.RunID || next.ParentID != old.ParentID || next.Worker != old.Worker ||
			next.AttemptEpoch != old.AttemptEpoch || next.Position != old.Position ||
			next.StartByte < old.StartByte || next.StartByte > old.ThroughByte || old.ThroughByte > next.ThroughByte {
			return "live_snapshot", current
		}
		trim := next.StartByte - old.StartByte
		if (trim < len(old.Text) && !utf8.RuneStart(old.Text[trim])) || !strings.HasPrefix(next.Text, old.Text[trim:]) {
			return "live_snapshot", current
		}
		if next.Text == old.Text && next.StartByte == old.StartByte && next.Status == old.Status && slices.Equal(next.Steps, old.Steps) {
			continue
		}
		next.FromByte = old.ThroughByte
		next.Text = next.Text[old.ThroughByte-next.StartByte:]
		deltas = append(deltas, next)
	}
	return "live_delta", deltas
}
