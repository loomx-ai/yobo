package devicesync

import (
	"sync/atomic"

	"yobo/server/internal/state"
	"yobo/server/internal/telemetry"
)

// These process-local figures contain only counts. The loopback status exposes
// them so connection troubleshooting needs no request or object identifiers.
type syncMetrics struct {
	resumedStreams      atomic.Uint64
	replayedBytes       atomic.Uint64
	maxCursorLag        atomic.Int64
	cursorResets        atomic.Uint64
	replayResets        atomic.Uint64
	authorityResets     atomic.Uint64
	writeTimeouts       atomic.Uint64
	sendBufferOverflows atomic.Uint64
	peakSendBufferBytes atomic.Uint64
	commandReplays      atomic.Uint64
	commandConflicts    atomic.Uint64
}

func (m *syncMetrics) noteCursorLag(lag int64) {
	telemetry.Observe("sync", "", "cursor_lag_hist", lag)
	for prior := m.maxCursorLag.Load(); lag > prior; prior = m.maxCursorLag.Load() {
		if m.maxCursorLag.CompareAndSwap(prior, lag) {
			return
		}
	}
}

func (m *syncMetrics) noteSendBufferBytes(bytes int) {
	telemetry.Observe("sync", "", "buffer_size_hist", int64(bytes))
	staged := uint64(bytes)
	for prior := m.peakSendBufferBytes.Load(); staged > prior; prior = m.peakSendBufferBytes.Load() {
		if m.peakSendBufferBytes.CompareAndSwap(prior, staged) {
			return
		}
	}
}

func (m *syncMetrics) snapshot(st *state.State) map[string]any {
	var unknown int
	for _, intent := range st.ConnectorIntents {
		if intent.Status == "unknown" {
			unknown++
		}
	}
	for _, delivery := range st.Deliveries {
		if delivery.State == "unknown" {
			unknown++
		}
	}
	for _, delivery := range st.DingTalkOutbox {
		if delivery.State == "unknown" {
			unknown++
		}
	}
	return map[string]any{
		"resumedStreams": m.resumedStreams.Load(), "replayedBytes": m.replayedBytes.Load(), "maxCursorLag": m.maxCursorLag.Load(),
		"cursorResets": m.cursorResets.Load(), "replayResets": m.replayResets.Load(), "authorityResets": m.authorityResets.Load(),
		"writeTimeouts": m.writeTimeouts.Load(), "commandReplays": m.commandReplays.Load(), "commandConflicts": m.commandConflicts.Load(),
		"sendBufferOverflows": m.sendBufferOverflows.Load(), "peakSendBufferBytes": m.peakSendBufferBytes.Load(),
		"unknownDeliveries": unknown,
	}
}
