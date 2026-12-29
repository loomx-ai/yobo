package devicesync

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"yobo/server/internal/bots"
	"yobo/server/internal/chat"
	peerclient "yobo/server/internal/devicesync/client"
	"yobo/server/internal/state"
)

const pairedProgressNote = "Found the record. Checking its details."

type pairedProgressExecution struct{ Execution }

func (f pairedProgressExecution) CaptureSyncLive(scopes []string) (int64, []state.Run, map[string]chat.ReplyWindow, map[string][]chat.ProgressStep) {
	sequence, runs, windows, progress := f.Execution.CaptureSyncLive(scopes)
	if !slices.Contains(scopes, "talk") {
		return sequence, runs, windows, progress
	}
	runs = append(runs,
		state.Run{ID: "progress-parent", ConversationID: "talk", BotID: "bot", Status: "running", AttemptEpoch: "parent-attempt"},
		state.Run{ID: "progress-run", ParentID: "progress-parent", ConversationID: "talk", BotID: "bot", Role: "worker", Status: "running", AttemptEpoch: "attempt"})
	progress = map[string][]chat.ProgressStep{"progress-run": {
		{ID: "note", Kind: "note", Target: pairedProgressNote, Status: "reported"},
		{ID: "command", Kind: "command", Target: "host-only tool detail", Status: "running"},
	}}
	return sequence, runs, windows, progress
}

func TestLANGroupStreamContinuesWithoutDesktopSubscriber(t *testing.T) {
	local, remote := newFixture(t), newFixture(t)
	var upstream atomic.Int64
	var blockBackground atomic.Bool
	var remoteTLS *httptest.Server
	for _, f := range []fixture{local, remote} {
		f.host.exec = groupTestExecution{f.host.exec}
		if f.host == remote.host {
			f.host.exec = pairedProgressExecution{f.host.exec}
		}
		listener := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if f.host == remote.host {
				if strings.HasPrefix(r.URL.Path, "/sync/v1/subscriptions/") {
					upstream.Add(1)
				}
				if r.URL.Path == "/sync/v1/subscriptions" && blockBackground.Load() {
					raw, _ := io.ReadAll(r.Body)
					r.Body = io.NopCloser(bytes.NewReader(raw))
					if bytes.Contains(raw, []byte(`"scope":"secret"`)) {
						writeError(w, http.StatusServiceUnavailable, "subscription_unavailable")
						return
					}
				}
			}
			f.remote.ServeHTTP(w, r)
		}))
		if f.host == remote.host {
			remoteTLS = listener
		}
		t.Cleanup(listener.Close)
		f.host.SetLANURL(listener.URL)
		wantStatus(t, groupLocal(t, f, "POST", "", map[string]bool{"enabled": true}), 200)
	}
	window := parseResponse[struct{ Code string }](t, groupLocal(t, remote, "POST", "/pairing", nil))
	if err := local.host.requestGroupPair(t.Context(), remote.host.LANURL, window.Code); err != nil {
		t.Fatal(err)
	}
	incoming := remote.host.group.window.pending
	wantStatus(t, groupLocal(t, remote, "POST", "/decision", map[string]any{"id": incoming, "approve": true}), 200)
	local.host.pollGroupPair(t.Context())
	local.host.refreshGroupStreams(t.Context())
	t.Cleanup(local.host.groupStreams.stop)
	peer := local.host.groupStreams.peers[remote.environment]
	if peer == nil {
		t.Fatal("paired peer has no service-owned stream")
	}
	wait := func(ready func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			peer.mu.Lock()
			ok := ready()
			peer.mu.Unlock()
			if ok {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("service-owned stream did not advance")
	}
	wait(func() bool { return peer.scopes[""].ready })
	if upstream.Load() != 1 {
		t.Fatalf("expected background shell stream before any subscriber, got %d", upstream.Load())
	}
	st, _ := local.store.ReadOnly()
	var device state.SyncDevice
	for _, d := range st.Sync.Devices {
		if d.PeerEnvironment == remote.environment {
			device = d
		}
	}
	if rows, ok := local.host.PeerBots(device); !ok || len(rows) != 2 || rows[0].Name != "Same Bot" || rows[0].Engine != "codex" {
		t.Fatalf("paired Bot snapshot missing: %+v", rows)
	}
	stale := device
	stale.ShareEpoch = "old-grant"
	if _, ok := local.host.PeerBots(stale); ok {
		t.Fatal("an old grant still has access to the peer directory")
	}
	for _, name := range []string{"New", "Renamed", ""} {
		if err := remote.store.Update("bot.changed", "extra", "", func(st *state.State) error {
			if name == "" {
				st.Bots = st.Bots[:len(st.Bots)-1]
			} else if b := st.Bot("extra"); b != nil {
				b.Name = name
			} else {
				st.Bots = append(st.Bots, bots.Bot{ID: "extra", Name: name, Engine: "codex"})
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		wait(func() bool { return peer.bots["extra"].Name == name })
		rows, ok := local.host.PeerBots(device)
		if !ok || name == "" && len(rows) != 2 || name != "" && (len(rows) != 3 || rows[2].Name != name) {
			t.Fatalf("shell change %q was not reflected in the Bot list: %+v", name, rows)
		}
	}
	localAPI := httptest.NewServer(local.local)
	t.Cleanup(localAPI.Close)
	path := localAPI.URL + "/v1/device-sync/client/environments/" + peer.id + "/sync/v1/"
	key, err := remote.host.hostKey(remote.environment, false)
	if err != nil {
		t.Fatal(err)
	}
	hostKey := encoding.EncodeToString(key.Public().(ed25519.PublicKey))
	request := func(ctx context.Context, method, endpoint string, value any) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, path+endpoint, jsonRequest(t, value))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Yobo-Host-Key", hostKey)
		req.Header.Set("X-Yobo-Profile", peer.profile)
		req.Header.Set("Content-Type", "application/json")
		response, err := localAPI.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != 200 {
			response.Body.Close()
			t.Fatalf("%s %s = %d", method, endpoint, response.StatusCode)
		}
		return response
	}
	snapshot := func(endpoint string) Cursor {
		t.Helper()
		response := request(t.Context(), http.MethodGet, endpoint, nil)
		defer response.Body.Close()
		var out struct{ Cursor Cursor }
		if err := json.NewDecoder(response.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out.Cursor
	}
	shellCursor, talkCursor := snapshot("shell"), snapshot("conversations/talk")
	open := func(endpoint string, cursors ...Cursor) (*http.Response, context.CancelFunc) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		response := request(ctx, http.MethodPost, endpoint, map[string][]Cursor{"scopes": cursors})
		var sub struct{ ID string }
		err := json.NewDecoder(response.Body).Decode(&sub)
		response.Body.Close()
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		return request(ctx, http.MethodGet, "subscriptions/"+sub.ID+"/events", nil), cancel
	}
	if err := remote.store.Update("work.changed", "bot", "talk", func(st *state.State) error {
		st.Runs = append(st.Runs, state.Run{ID: "started-offscreen", ConversationID: "talk", BotID: "bot", Status: "running"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	wait(func() bool {
		s := peer.scopes["talk"]
		return s != nil && s.ready && s.users == 0
	})
	sidebar, cancel := open("subscriptions", shellCursor)
	planned := errors.New("received plan")
	err = peerclient.ReadEvents(sidebar.Body, func(event string, data []byte) error {
		if event != "background_scopes" {
			return nil
		}
		var scopes []string
		if json.Unmarshal(data, &scopes) != nil || !slices.Equal(scopes, []string{"talk"}) {
			return fmt.Errorf("invalid background scopes: %s", data)
		}
		return planned
	})
	cancel()
	sidebar.Body.Close()
	if !errors.Is(err, planned) {
		t.Fatal(err)
	}
	talkCursor = snapshot("conversations/talk")
	first, cancel := open("subscriptions", shellCursor, talkCursor)
	foundProgress := errors.New("found paired progress")
	err = peerclient.ReadEvents(first.Body, func(event string, data []byte) error {
		if event != "live_snapshot" {
			return nil
		}
		var frame liveFrame
		if err := json.Unmarshal(data, &frame); err != nil {
			return err
		}
		if frame.Scope != "talk" {
			return nil
		}
		for _, run := range frame.Runs {
			if run.RunID != "progress-run" {
				continue
			}
			if run.ParentID != "progress-parent" || !run.Worker {
				return fmt.Errorf("unexpected paired run role: parent %q, worker %t", run.ParentID, run.Worker)
			}
			if len(run.Steps) != 2 || run.Steps[0].Target != pairedProgressNote || run.Steps[1].Target != "" {
				return fmt.Errorf("unexpected paired progress steps: %+v", run.Steps)
			}
			return foundProgress
		}
		return errors.New("missing paired progress run")
	})
	cancel()
	first.Body.Close()
	if !errors.Is(err, foundProgress) {
		t.Fatalf("paired desktop did not receive the host's progress note: %v", err)
	}
	wait(func() bool { return peer.scopes["talk"].users == 0 })
	if err := remote.store.Update("message.saved", "bot", "talk", func(st *state.State) error {
		st.Messages = append(st.Messages, chat.Message{ID: "background-reply", ConversationID: "talk",
			Role: "assistant", Text: "synced while the desktop was gone", Created: state.Now()})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	wait(func() bool { return peer.scopes["talk"].cursor.Sequence > talkCursor.Sequence })
	resumed, cancel := open("subscriptions", shellCursor, talkCursor)
	defer cancel()
	defer resumed.Body.Close()
	found := errors.New("found background reply")
	err = peerclient.ReadEvents(resumed.Body, func(event string, data []byte) error {
		if event == "reset_required" {
			return errReset
		}
		if event == "commit" && strings.Contains(string(data), "background-reply") {
			return found
		}
		return nil
	})
	if !errors.Is(err, found) {
		t.Fatalf("desktop did not replay the background commit: %v", err)
	}
	if upstream.Load() != 2 {
		t.Fatalf("desktop reconnect replaced an upstream stream: %d opens", upstream.Load())
	}
	cancel()
	resumed.Body.Close()
	wait(func() bool { return peer.scopes["talk"].users == 0 })
	peer.mu.Lock()
	beforeReconnect := peer.scopes["talk"].cursor
	peer.mu.Unlock()
	remoteTLS.CloseClientConnections()
	if err := remote.store.Update("message.saved", "bot", "talk", func(st *state.State) error {
		st.Messages = append(st.Messages, chat.Message{ID: "missed-reply", ConversationID: "talk", Role: "assistant", Text: "replay", Created: state.Now()})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	wait(func() bool {
		scope := peer.scopes["talk"]
		return upstream.Load() >= 4 && scope.ready && scope.cursor.Sequence > beforeReconnect.Sequence &&
			scope.base.Sequence <= beforeReconnect.Sequence
	})

	secretCursor := snapshot("conversations/secret")
	blockBackground.Store(true)
	foreground, cancel := open("subscriptions?required_scopes=2", snapshot("shell"), snapshot("conversations/talk"), secretCursor)
	defer cancel()
	defer foreground.Body.Close()
	wait(func() bool { return peer.scopes["secret"].failure == http.StatusServiceUnavailable })
	if err := remote.store.Update("message.saved", "bot", "talk", func(st *state.State) error {
		st.Messages = append(st.Messages, chat.Message{ID: "foreground-during-failure", ConversationID: "talk",
			Role: "assistant", Text: "still connected", Created: state.Now()})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	seenForeground := false
	err = peerclient.ReadEvents(foreground.Body, func(event string, data []byte) error {
		if event == "reset_required" {
			return errReset
		}
		if event == "commit" && strings.Contains(string(data), "foreground-during-failure") {
			seenForeground = true
			blockBackground.Store(false)
			wait(func() bool { return peer.scopes["secret"].ready })
			return remote.store.Update("message.saved", "private", "secret", func(st *state.State) error {
				st.Messages = append(st.Messages, chat.Message{ID: "background-recovered", ConversationID: "secret",
					Role: "assistant", Text: "caught up", Created: state.Now()})
				return nil
			})
		}
		if event == "commit" && strings.Contains(string(data), "background-recovered") {
			return found
		}
		return nil
	})
	if !seenForeground || !errors.Is(err, found) {
		t.Fatalf("one stream must deliver the healthy foreground and recovered background: %v", err)
	}
}

func TestGroupStreamReplayStartsAtTheViewersSnapshot(t *testing.T) {
	base := Cursor{EnvironmentID: "peer", DataEpoch: "epoch", AuthorizationVersion: 1, Scope: "talk", Sequence: 10}
	current, through := base, base
	current.Sequence, through.Sequence = 12, 14
	kept := state.SyncObject{Kind: "message", ID: "newer", Revision: 13}
	s := &groupScopeStream{ready: true, base: base, cursor: through, replay: []groupBufferedCommit{{batch: batch{
		Scope: base.Scope, From: base, Through: through,
		Changes: []state.SyncObject{{Kind: "message", ID: "already-in-snapshot", Revision: 11}, kept},
	}}}}
	cursors := []Cursor{current}
	peer := new(groupPeerStream)
	events, ready, failure := peer.localEvents(cursors, []*groupScopeStream{s}, []int64{0}, 1)
	want := []groupStreamEvent{{"commit", batch{Scope: base.Scope, From: current, Through: through, Changes: []state.SyncObject{kept}}}}
	if !ready || failure != 0 || cursors[0] != through || !reflect.DeepEqual(events, want) {
		t.Fatalf("unexpected replay: %+v", events)
	}
	current.Sequence = base.Sequence - 1
	events, ready, failure = peer.localEvents([]Cursor{current}, []*groupScopeStream{s}, []int64{0}, 1)
	want = []groupStreamEvent{{"reset_required", map[string]string{"scope": base.Scope}}}
	if !ready || failure != 0 || !reflect.DeepEqual(events, want) {
		t.Fatalf("expired cursor was not reset for its own scope: %+v", events)
	}
}
