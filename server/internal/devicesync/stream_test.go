package devicesync

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"yobo/server/internal/chat"
	"yobo/server/internal/state"
)

func streamPath(t *testing.T, f fixture, d testDevice, cursor json.RawMessage, multipart bool) string {
	t.Helper()
	path := "/sync/v1/subscriptions"
	if multipart {
		path += "?multipart=1"
	}
	response := call(f.remote, d.request("POST", path, f.environment, map[string]any{"scopes": []json.RawMessage{cursor}}))
	wantStatus(t, response, 200)
	return "/sync/v1/subscriptions/" + parseResponse[map[string]string](t, response)["id"] + "/events"
}

func streamScanner(t *testing.T, server *httptest.Server, f fixture, d testDevice, path string) *bufio.Scanner {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	request, err := http.NewRequestWithContext(ctx, "GET", server.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header = d.request("GET", path, f.environment, nil).Header
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = response.Body.Close() })
	if response.StatusCode != http.StatusOK {
		t.Fatalf("opening stream returned %d", response.StatusCode)
	}
	scanner := bufio.NewScanner(response.Body)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	return scanner
}

func streamFrame(t *testing.T, scanner *bufio.Scanner, event string) []byte {
	t.Helper()
	if !scanner.Scan() || scanner.Text() != "event: "+event || !scanner.Scan() {
		t.Fatalf("expected SSE %s, got %q (%v)", event, scanner.Text(), scanner.Err())
	}
	data, ok := strings.CutPrefix(scanner.Text(), "data: ")
	if !ok || !scanner.Scan() || scanner.Text() != "" {
		t.Fatal("invalid SSE frame delimiter")
	}
	if len(data)+len(event)+16 > 1<<20 {
		t.Fatal("stream frame exceeds 1 MiB")
	}
	return []byte(data)
}

type slowStreamConn struct {
	net.Conn
	started   chan struct{}
	done      chan error
	writes    atomic.Int64
	completed atomic.Int64
}

func (c *slowStreamConn) Write(p []byte) (int, error) {
	if len(p) < 64<<10 {
		return c.Conn.Write(p)
	}
	write := c.writes.Add(1)
	if write == 1 {
		close(c.started)
	}
	n, err := c.Conn.Write(p)
	c.completed.Store(write)
	if err != nil {
		c.done <- err
	}
	return n, err
}

type slowStreamListener struct {
	*net.TCPListener
	accepted chan *slowStreamConn
	first    atomic.Bool
}

func (l *slowStreamListener) Accept() (net.Conn, error) {
	conn, err := l.AcceptTCP()
	if err != nil {
		return nil, err
	}
	if !l.first.CompareAndSwap(false, true) {
		return conn, nil
	}
	if err := conn.SetWriteBuffer(4096); err != nil {
		_ = conn.Close()
		return nil, err
	}
	slow := &slowStreamConn{Conn: conn, started: make(chan struct{}), done: make(chan error, 1)}
	l.accepted <- slow
	return slow, nil
}

func TestStreamSlowReaderDoesNotBlockCommandsAndCanReplayMultipartCommit(t *testing.T) {
	f, d := newFixture(t), newTestDevice()
	f.addDevice(t, d, []string{state.SyncView, state.SyncSend})
	if err := f.store.Update("test.slow_stream_approval", "secret", "", func(st *state.State) error {
		st.Sync.SharedBots = append(st.Sync.SharedBots, "private")
		st.Sync.Devices[d.id].Bots["private"] = []string{state.SyncView, state.SyncApprove}
		st.Runs = append(st.Runs, state.Run{ID: "awaiting", BotID: "private", ConversationID: "secret", Workdir: f.dir, Status: "waiting_approval", Created: state.Now()})
		st.Approvals = append(st.Approvals, testFileApproval("awaiting", "frozen"))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	oldCursor := f.detail(t, d)["cursor"]
	// Just over one frame, so command timing measures socket backpressure
	// without rebuilding a multi-megabyte fixture for each command.
	longText := strings.Repeat("ré🌍\n", 132000)
	if err := f.store.Update("test.large_commit", "talk", "", func(st *state.State) error {
		st.Messages = append(st.Messages,
			chat.Message{ID: "large", ConversationID: "talk", Role: "assistant", Text: longText, Created: state.Now()},
			chat.Message{ID: "small", ConversationID: "talk", Role: "assistant", Text: "same transaction", Created: state.Now()},
		)
		st.Runs = append(st.Runs, state.Run{ID: "active", BotID: "bot", ConversationID: "talk", Status: "running", AttemptEpoch: "a", Created: state.Now()})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	slow := &slowStreamListener{TCPListener: listener, accepted: make(chan *slowStreamConn, 1)}
	server := httptest.NewUnstartedServer(f.remote)
	_ = server.Listener.Close()
	server.Listener = slow
	server.Start()
	t.Cleanup(server.Close)
	path := streamPath(t, f, d, oldCursor, true)
	conn, err := net.DialTCP("tcp4", nil, listener.Addr().(*net.TCPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetReadBuffer(4096); err != nil {
		t.Fatal(err)
	}
	if err := d.request("GET", path, f.environment, nil).Write(conn); err != nil {
		t.Fatal(err)
	}
	var writing *slowStreamConn
	select {
	case writing = <-slow.accepted:
	case <-time.After(3 * time.Second):
		t.Fatal("stream socket was not accepted")
	}
	select {
	case <-writing.started:
	case <-time.After(3 * time.Second):
		t.Fatal("stream did not attempt a large write")
	}
	var pending int64
	var pendingSince time.Time
	waiting := time.NewTimer(2 * time.Second)
	defer waiting.Stop()
	poll := time.NewTicker(10 * time.Millisecond)
	defer poll.Stop()
waitForBackpressure:
	for {
		select {
		case <-waiting.C:
			t.Fatal("the TCP write buffer did not fill while the consumer was stopped")
		case now := <-poll.C:
			write := writing.writes.Load()
			if write == writing.completed.Load() {
				pending = 0
			} else if write != pending {
				pending, pendingSince = write, now
			}
			if pending != 0 && now.Sub(pendingSince) >= 100*time.Millisecond {
				break waitForBackpressure
			}
		}
	}

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	submit := func(kind, target string, args map[string]string) {
		t.Helper()
		cmd := envelope(t, f, kind, target, args)
		request := d.request("POST", "/sync/v1/commands", f.environment, cmd).WithContext(ctx)
		request.URL.Scheme, request.URL.Host = "http", listener.Addr().String()
		request.RequestURI = ""
		receipt, err := server.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		_ = receipt.Body.Close()
		if receipt.StatusCode < 200 || receipt.StatusCode >= 300 {
			t.Fatalf("%s returned %d with blocked consumer", kind, receipt.StatusCode)
		}
	}
	submit("run.stop", "active", map[string]string{"attemptEpoch": "a"})
	submit("approval.decide", "approval", map[string]string{"decision": "approved", "digest": "frozen"})
	select {
	case writeErr := <-writing.done:
		t.Fatalf("network write failed before the command could be accepted: %v", writeErr)
	default:
	}
	select {
	case writeErr := <-writing.done:
		if !errors.Is(writeErr, os.ErrDeadlineExceeded) {
			t.Fatalf("expected slow client write deadline, got %v", writeErr)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("slow write was not released")
	}

	scanner := streamScanner(t, server, f, d, streamPath(t, f, d, oldCursor, true))
	var replay batch
	readMultipartEvent(t, scanner, "commit", &replay)
	var before Cursor
	if err := json.Unmarshal(oldCursor, &before); err != nil {
		t.Fatal(err)
	}
	st, sequence := f.store.Snapshot()
	if replay.Scope != "talk" || replay.From != before || replay.Through.Sequence != sequence || st.Run("active").Status != "cancelled" {
		t.Fatalf("unexpected replay cursors or final run: %v to %v, %s", replay.From, replay.Through, st.Run("active").Status)
	}
	if st.Approval("approval").Status != "approved" {
		t.Fatalf("approval was not applied while the consumer was blocked: %s", st.Approval("approval").Status)
	}
	messages := map[string]string{}
	for _, row := range replay.Changes {
		if row.Kind == "message" {
			var message chat.Message
			if err := json.Unmarshal(row.Value, &message); err != nil {
				t.Fatal(err)
			}
			messages[row.ID] = message.Text
		}
	}
	if messages["large"] != longText || messages["small"] != "same transaction" {
		t.Fatalf("replayed message sizes were %d and %d", len(messages["large"]), len(messages["small"]))
	}
	live := streamFrame(t, scanner, "live_snapshot")
	if !strings.Contains(string(live), `"runs":[]`) {
		t.Fatalf("stopped run appeared in live state: %s", live)
	}

	metrics := &f.host.metrics
	peak := metrics.peakSendBufferBytes.Load()
	if peak == 0 || peak > 1<<20 {
		t.Fatalf("peak send buffer = %d bytes, want 1..1048576", peak)
	}
	if metrics.writeTimeouts.Load() != 1 || metrics.sendBufferOverflows.Load() != 0 || metrics.replayResets.Load() != 0 {
		t.Fatalf("slow reader diagnostics: timeouts=%d overflows=%d resets=%d", metrics.writeTimeouts.Load(),
			metrics.sendBufferOverflows.Load(), metrics.replayResets.Load())
	}
	legacy := streamScanner(t, server, f, d, streamPath(t, f, d, oldCursor, false))
	streamFrame(t, legacy, "reset_required")
	if metrics.resumedStreams.Load() == 0 || metrics.maxCursorLag.Load() == 0 ||
		metrics.replayedBytes.Load() < uint64(len(longText)) || metrics.replayResets.Load() != 0 ||
		metrics.sendBufferOverflows.Load() != 1 || metrics.writeTimeouts.Load() != 1 {
		t.Fatal("stream diagnostics missed resumptions, replayed bytes, or the legacy frame overflow")
	}
	t.Logf("peak send buffer = %d bytes, write timeouts = %d, send buffer overflows = %d", peak,
		metrics.writeTimeouts.Load(), metrics.sendBufferOverflows.Load())
}

func readMultipartEvent(t *testing.T, scanner *bufio.Scanner, event string, value any) {
	t.Helper()
	var encoded []byte
	for index := 0; ; index++ {
		var part eventPart
		if err := json.Unmarshal(streamFrame(t, scanner, event+"_part"), &part); err != nil {
			t.Fatal(err)
		}
		if part.Index != index || part.Final && index == 0 || len(part.Data) == 0 {
			t.Fatalf("invalid %s part %d, final=%t, %d bytes", event, part.Index, part.Final, len(part.Data))
		}
		encoded = append(encoded, part.Data...)
		if part.Final {
			break
		}
	}
	if err := json.Unmarshal(encoded, value); err != nil {
		t.Fatal(err)
	}
}

type streamFlushRecorder struct {
	*httptest.ResponseRecorder
	afterFirstFlush func()
}

func (r *streamFlushRecorder) Flush() {
	r.ResponseRecorder.Flush()
	if r.afterFirstFlush != nil {
		r.afterFirstFlush()
		r.afterFirstFlush = nil
	}
}

func TestStreamRechecksAuthorizationBetweenCommitParts(t *testing.T) {
	f, d := newFixture(t), newTestDevice()
	f.addDevice(t, d, []string{state.SyncView})
	cursor := f.detail(t, d)["cursor"]
	if err := f.store.Update("test.multipart_access", "talk", "", func(st *state.State) error {
		st.Messages = append(st.Messages, chat.Message{
			ID: "large", ConversationID: "talk", Role: "assistant", Text: strings.Repeat("x", 2<<20), Created: state.Now(),
		})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	path := streamPath(t, f, d, cursor, true)
	recorder := &streamFlushRecorder{ResponseRecorder: httptest.NewRecorder(), afterFirstFlush: func() {
		if err := f.store.Update("test.multipart_revoked", "", "", func(st *state.State) error {
			st.Sync.RemoveSharedBot("bot")
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}}
	f.remote.ServeHTTP(recorder, d.request("GET", path, f.environment, nil))
	wantStatus(t, recorder.ResponseRecorder, 200)
	scanner := bufio.NewScanner(recorder.Body)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	var first eventPart
	if err := json.Unmarshal(streamFrame(t, scanner, "commit_part"), &first); err != nil || first.Index != 0 || first.Final {
		t.Fatalf("expected the first unfinished part, got index %d, final=%t (%v)", first.Index, first.Final, err)
	}
	if reset := string(streamFrame(t, scanner, "reset_required")); reset != "{}" {
		t.Fatalf("expected an authority reset, got %s", reset)
	}
	if scanner.Scan() || scanner.Err() != nil || f.host.metrics.authorityResets.Load() != 1 {
		t.Fatal("revocation must end the stream after the authority reset")
	}
}

func TestStreamResetsBeforeSendingReplayOverBudget(t *testing.T) {
	f, d := newFixture(t), newTestDevice()
	f.addDevice(t, d, []string{state.SyncView})
	cursor := f.detail(t, d)["cursor"]
	if err := f.store.Update("test.replay_overflow", "talk", "", func(st *state.State) error {
		for _, id := range []string{"m1", "m2"} {
			st.Messages = append(st.Messages, chat.Message{
				ID: id, ConversationID: "talk", Role: "assistant", Text: strings.Repeat("x", 2200000), Created: state.Now(),
			})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(f.remote)
	t.Cleanup(server.Close)
	scanner := streamScanner(t, server, f, d, streamPath(t, f, d, cursor, true))
	var reset struct{ Scope string }
	if err := json.Unmarshal(streamFrame(t, scanner, "reset_required"), &reset); err != nil || reset.Scope != "talk" {
		t.Fatalf("replay reset did not identify the affected conversation: %+v (%v)", reset, err)
	}
	if scanner.Scan() || scanner.Err() != nil {
		t.Fatalf("reset stream did not end cleanly: %q (%v)", scanner.Text(), scanner.Err())
	}
	metrics := &f.host.metrics
	if metrics.replayResets.Load() != 1 || metrics.sendBufferOverflows.Load() != 0 || metrics.writeTimeouts.Load() != 0 {
		t.Fatal("replay limit should record one replay reset")
	}
}

func TestStreamPreflightsReplayBytesAcrossScopesBeforeWriting(t *testing.T) {
	f, d := newFixture(t), newTestDevice()
	f.addDevice(t, d, []string{state.SyncView})
	if err := f.store.Update("test.second_scope", "side", "", func(st *state.State) error {
		st.Conversations = append(st.Conversations, chat.Conversation{ID: "side", BotID: "bot"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var scopes []Cursor
	for _, scope := range []string{"talk", "side"} {
		result := call(f.remote, d.request("GET", "/sync/v1/conversations/"+scope, f.environment, nil))
		wantStatus(t, result, 200)
		scopes = append(scopes, parseResponse[struct{ Cursor Cursor }](t, result).Cursor)
	}
	if err := f.store.Update("test.replay_envelope_overflow", "", "", func(st *state.State) error {
		text := strings.Repeat("x", (maxReplayBytes-600)/2)
		for _, scope := range scopes {
			st.Messages = append(st.Messages, chat.Message{
				ID: scope.Scope + "-large", ConversationID: scope.Scope, Role: "assistant", Text: text, Created: state.Now(),
			})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	st, seq := f.store.Snapshot()
	device, _ := st.Sync.Device(d.id)
	batches, err := f.host.batches(principal{Device: device, Version: scopes[0].AuthorizationVersion}, scopes, seq, false)
	if err != nil || len(batches) != 2 {
		t.Fatalf("logical replay should fit across both scopes: %d batches, %v", len(batches), err)
	}
	encodedBytes := 0
	for _, batch := range batches {
		data, err := json.Marshal(batch)
		if err != nil || len(data) >= maxReplayBytes {
			t.Fatalf("scope %s should fit on its own: %d bytes, %v", batch.Scope, len(data), err)
		}
		encodedBytes += len(data)
	}
	if encodedBytes <= maxReplayBytes {
		t.Fatalf("fixture JSON must exceed the combined replay limit: %d bytes", encodedBytes)
	}
	response := call(f.remote, d.request("POST", "/sync/v1/subscriptions?multipart=1", f.environment, map[string]any{"scopes": scopes}))
	wantStatus(t, response, 200)
	id := parseResponse[map[string]string](t, response)["id"]
	server := httptest.NewTLSServer(f.remote)
	t.Cleanup(server.Close)
	scanner := streamScanner(t, server, f, d, "/sync/v1/subscriptions/"+id+"/events")
	if reset := string(streamFrame(t, scanner, "reset_required")); reset != `{"scope":"side"}` {
		t.Fatalf("expected a reset for the scope that exceeds the combined budget, got %s", reset)
	}
	if scanner.Scan() || scanner.Err() != nil {
		t.Fatalf("reset stream did not end cleanly: %q (%v)", scanner.Text(), scanner.Err())
	}
}

type interleavedReplayFixture struct {
	Execution
	capture func() int64
}

func (f interleavedReplayFixture) CaptureSyncLive([]string) (int64, []state.Run, map[string]chat.ReplyWindow, map[string][]chat.ProgressStep) {
	return f.capture(), nil, nil, nil
}

func TestStreamReplaysCapturedCommitBeforeLaterOversizedCommit(t *testing.T) {
	f, d := newFixture(t), newTestDevice()
	f.addDevice(t, d, []string{state.SyncView})
	cursor := f.detail(t, d)["cursor"]
	if err := f.store.Update("test.replay_small", "talk", "", func(st *state.State) error {
		st.Messages = append(st.Messages, chat.Message{ID: "before-watermark", ConversationID: "talk", Role: "assistant", Text: "Visible before capture", Created: state.Now()})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, watermark := f.store.ReadOnly()
	if err := f.store.Update("test.replay_large", "talk", "", func(st *state.State) error {
		created := state.Now()
		for i := range maxReplayItems + 1 {
			st.Messages = append(st.Messages, chat.Message{ID: fmt.Sprintf("after-watermark-%05d", i), ConversationID: "talk", Role: "assistant", Text: "Later", Created: created})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Return the earlier capture on the first pass, with the later commit
	// already visible to the store. The HTTP deadline covers streaming only.
	var first atomic.Bool
	f.host.exec = interleavedReplayFixture{Execution: f.host.exec, capture: func() int64 {
		if first.CompareAndSwap(false, true) {
			return watermark
		}
		_, captured := f.store.ReadOnly()
		return captured
	}}
	server := httptest.NewTLSServer(f.remote)
	t.Cleanup(server.Close)
	scanner := streamScanner(t, server, f, d, streamPath(t, f, d, cursor, true))
	var delivered batch
	if err := json.Unmarshal(streamFrame(t, scanner, "commit"), &delivered); err != nil {
		t.Fatal(err)
	}
	if delivered.Through.Sequence != watermark || len(delivered.Changes) != 1 || delivered.Changes[0].ID != "before-watermark" {
		t.Fatalf("wrong changes at captured watermark: %+v", delivered)
	}
	streamFrame(t, scanner, "live_snapshot")
	if reset := string(streamFrame(t, scanner, "reset_required")); reset != `{"scope":"talk"}` {
		t.Fatalf("expected a scoped reset for the later oversized commit, got %s", reset)
	}
}

type rollingLiveFixture struct {
	Execution
	replies  *chat.Replies
	sequence int64
}

func (f rollingLiveFixture) CaptureSyncLive([]string) (int64, []state.Run, map[string]chat.ReplyWindow, map[string][]chat.ProgressStep) {
	return f.sequence, []state.Run{{ID: "live", ConversationID: "talk", BotID: "bot", Status: "running", AttemptEpoch: "attempt"}},
		f.replies.SnapshotWindows(func() {}), nil
}

func TestStreamSendsByteDeltasAndResumesWithCurrentReplyWindow(t *testing.T) {
	f, d := newFixture(t), newTestDevice()
	f.addDevice(t, d, []string{state.SyncView})
	cursor := f.detail(t, d)["cursor"]
	_, sequence := f.store.Snapshot()
	replies := &chat.Replies{}
	position := func() chat.StreamPosition { return chat.StreamPosition{ID: "reply"} }
	original := strings.Repeat("\u754c", 10666) + "é"
	replies.Append("live", original, position)
	f.host.exec = rollingLiveFixture{f.host.exec, replies, sequence}
	server := httptest.NewTLSServer(f.remote)
	t.Cleanup(server.Close)
	open := func() *bufio.Scanner {
		response := call(f.remote, d.request("POST", "/sync/v1/subscriptions?multipart=1&live_delta=1", f.environment,
			map[string]any{"scopes": []json.RawMessage{cursor}}))
		wantStatus(t, response, 200)
		id := parseResponse[map[string]string](t, response)["id"]
		return streamScanner(t, server, f, d, "/sync/v1/subscriptions/"+id+"/events")
	}
	decode := func(scanner *bufio.Scanner, event string, revision int64) liveRun {
		t.Helper()
		var result liveFrame
		if err := json.Unmarshal(streamFrame(t, scanner, event), &result); err != nil {
			t.Fatal(err)
		}
		if result.Scope != "talk" || result.LiveRevision != revision || len(result.Runs) != 1 {
			t.Fatalf("unexpected live frame scope %q revision %d with %d runs", result.Scope, result.LiveRevision, len(result.Runs))
		}
		return result.Runs[0]
	}
	scanner := open()
	initial := decode(scanner, "live_snapshot", 1)
	if initial.Position.ID != "reply" || initial.StartByte != 0 || initial.FromByte != 0 || initial.ThroughByte != 32000 || initial.Text != original {
		t.Fatalf("unexpected initial window %d..%d (%d bytes)", initial.StartByte, initial.ThroughByte, len(initial.Text))
	}
	replies.Append("live", "🌙", position)
	delta := decode(scanner, "live_delta", 2)
	if delta.StartByte != 6 || delta.FromByte != 32000 || delta.ThroughByte != 32004 || delta.Text != "🌙" {
		t.Fatalf("unexpected delta: %+v", delta)
	}
	resumed := decode(open(), "live_snapshot", 1)
	if resumed.StartByte != 6 || resumed.FromByte != 6 || resumed.ThroughByte != 32004 || resumed.Text != original[6:]+"🌙" {
		t.Fatalf("unexpected resumed window %d..%d (%d bytes)", resumed.StartByte, resumed.ThroughByte, len(resumed.Text))
	}
	if err := replies.Split(func(split func(string) (string, chat.StreamPosition)) error {
		text, pos := split("live")
		if text != original+"🌙" || pos.ID != "reply" {
			t.Fatalf("split should save the entire reply, got %d bytes at %+v", len(text), pos)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if gap := decode(scanner, "live_snapshot", 3); gap.Position.ID != "" || gap.Text != "" {
		t.Fatalf("the previous window should be closed after the split: %+v", gap)
	}
	replies.Append("live", "New reply", func() chat.StreamPosition { return chat.StreamPosition{ID: "new-reply"} })
	if next := decode(scanner, "live_snapshot", 4); next.Position.ID != "new-reply" || next.StartByte != 0 || next.FromByte != 0 || next.Text != "New reply" {
		t.Fatalf("the new window should start at byte zero with its own identity: %+v", next)
	}
}

type largeLiveFixture struct {
	Execution
	replies  *chat.Replies
	runs     []state.Run
	progress map[string][]chat.ProgressStep
	sequence int64
}

func (f largeLiveFixture) CaptureSyncLive([]string) (int64, []state.Run, map[string]chat.ReplyWindow, map[string][]chat.ProgressStep) {
	progress := make(map[string][]chat.ProgressStep, len(f.progress))
	for run, steps := range f.progress {
		progress[run] = slices.Clone(steps)
	}
	return f.sequence, f.runs, f.replies.SnapshotWindows(func() {}), progress
}

func TestStreamSplitsLargeLiveSnapshotWithinSendBuffer(t *testing.T) {
	f, d := newFixture(t), newTestDevice()
	f.addDevice(t, d, []string{state.SyncView})
	cursor := f.detail(t, d)["cursor"]
	_, sequence := f.store.Snapshot()
	live := largeLiveFixture{Execution: f.host.exec, replies: &chat.Replies{}, sequence: sequence}
	text := strings.Repeat("\x01", 31992) + "<&🌍\n"
	for i := range 7 {
		id := fmt.Sprintf("live-%d", i)
		live.runs = append(live.runs, state.Run{ID: id, ConversationID: "talk", BotID: "bot", Status: "running", AttemptEpoch: "attempt"})
		live.replies.Append(id, text, func() chat.StreamPosition { return chat.StreamPosition{ID: id + "-reply"} })
	}
	stepID := strings.Repeat("x", 4095) + "🌍" + strings.Repeat("é<&", 1<<15)
	live.progress = map[string][]chat.ProgressStep{live.runs[0].ID: {
		{ID: stepID, Kind: "tool", Status: "running"},
		{ID: "note", Kind: "note", Status: "reported", Target: "Owner's progress note"},
	}}
	f.host.exec = live
	server := httptest.NewTLSServer(f.remote)
	t.Cleanup(server.Close)
	scanner := streamScanner(t, server, f, d, streamPath(t, f, d, cursor, true))
	var snapshot liveFrame
	readMultipartEvent(t, scanner, "live_snapshot", &snapshot)
	if snapshot.Scope != "talk" || snapshot.LiveRevision != 1 || len(snapshot.Runs) != len(live.runs) {
		t.Fatalf("unexpected live frame scope %q revision %d with %d runs", snapshot.Scope, snapshot.LiveRevision, len(snapshot.Runs))
	}
	for i, run := range snapshot.Runs {
		id := live.runs[i].ID
		if run.RunID != id || run.Position.ID != id+"-reply" || run.Text != text || run.ThroughByte != len(text) {
			t.Fatalf("live reply %s has position %q and length %d, through byte %d", run.RunID, run.Position.ID, len(run.Text), run.ThroughByte)
		}
	}
	steps := snapshot.Runs[0].Steps
	if len(steps) != 2 || steps[0] != live.progress[live.runs[0].ID][0] {
		t.Fatal("large progress identifier did not survive serialization")
	}
	if steps[1].Kind != "note" || steps[1].Target != "" {
		t.Fatalf("shared device received paired-only note text: %+v", steps[1])
	}
	if peak := f.host.metrics.peakSendBufferBytes.Load(); peak == 0 || peak > 1<<20 {
		t.Fatalf("peak live send buffer = %d bytes, want 1..1048576", peak)
	}
}
