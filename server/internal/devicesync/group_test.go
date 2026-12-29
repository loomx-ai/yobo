package devicesync

import (
	"context"
	"crypto/ed25519"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"yobo/server/internal/app/eventtasks"
	"yobo/server/internal/bots"
	membership "yobo/server/internal/devicesync/group"
	"yobo/server/internal/engine"
	"yobo/server/internal/eventsource"
	"yobo/server/internal/routines"
	"yobo/server/internal/state"
)

type groupTestExecution struct{ Execution }

func (groupTestExecution) RuntimeInfos() []engine.RuntimeInfo {
	return []engine.RuntimeInfo{{Engine: "codex", Status: "ready", Authenticated: true}}
}

func groupLocal(t *testing.T, f fixture, method, path string, data any) *httptest.ResponseRecorder {
	return call(f.local, httptest.NewRequest(method, "/v1/device-sync/group"+path, jsonRequest(t, data)))
}

func TestLANGroupPairsWithoutBonjour(t *testing.T) {
	host, guest := newFixture(t), newFixture(t)
	for _, f := range []fixture{host, guest} {
		if err := f.host.configureLAN(lanConfig{Address: "127.0.0.1", Name: "unresolvable-yobo.local", Port: 8443, adapter: "loopback"}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(f.host.StopLAN)
		wantStatus(t, groupLocal(t, f, "POST", "", map[string]bool{"enabled": true}), 200)
	}
	window := groupLocal(t, host, "POST", "/pairing", nil)
	wantStatus(t, window, 200)
	pair := parseResponse[struct{ Code, Address string }](t, window)
	if want := net.JoinHostPort("127.0.0.1", strconv.Itoa(host.host.savedLAN().Port)); pair.Address != want {
		t.Fatalf("pairing address = %q, want %q", pair.Address, want)
	}
	wantStatus(t, groupLocal(t, guest, "POST", "/join", pair), 200)
	incoming := host.host.group.window.pending
	wantStatus(t, groupLocal(t, host, "POST", "/decision", map[string]any{"id": incoming, "approve": true}), 200)
	guest.host.pollGroupPair(t.Context())
	for _, f := range []fixture{host, guest} {
		f.host.syncGroupPeers(t.Context())
	}
	for _, f := range []fixture{host, guest} {
		status := parseResponse[struct{ Members []groupPeer }](t, groupLocal(t, f, "GET", "", nil))
		if len(status.Members) != 1 || !status.Members[0].Online {
			t.Fatal("paired peer did not come online without Bonjour")
		}
	}
}

func TestLANGroupKeepsPeerNamesOfflineAfterRestart(t *testing.T) {
	host, guest := newFixture(t), newFixture(t)
	hostListener := httptest.NewTLSServer(host.remote)
	t.Cleanup(hostListener.Close)
	guestListener := httptest.NewTLSServer(guest.remote)
	t.Cleanup(guestListener.Close)
	host.host.SetLANURL(hostListener.URL)
	guest.host.SetLANURL(guestListener.URL)
	wantStatus(t, groupLocal(t, host, "POST", "", map[string]any{"enabled": true, "name": "host-original"}), http.StatusOK)
	wantStatus(t, groupLocal(t, guest, "POST", "", map[string]any{"enabled": true, "name": "guest-original"}), http.StatusOK)
	window := groupLocal(t, host, "POST", "/pairing", nil)
	wantStatus(t, window, http.StatusOK)
	pair := parseResponse[struct{ Code, Address string }](t, window)
	wantStatus(t, groupLocal(t, guest, "POST", "/join", pair), http.StatusOK)
	wantStatus(t, groupLocal(t, host, "POST", "/decision", map[string]any{"id": host.host.group.window.pending, "approve": true}), http.StatusOK)
	guest.host.pollGroupPair(t.Context())

	wantStatus(t, groupLocal(t, host, "POST", "", map[string]string{"name": "laptop"}), http.StatusOK)
	wantStatus(t, groupLocal(t, guest, "POST", "", map[string]string{"name": "macmini"}), http.StatusOK)
	host.host.syncGroupPeers(t.Context())

	peer := func(viewer fixture) groupPeer {
		t.Helper()
		response := groupLocal(t, viewer, "GET", "", nil)
		wantStatus(t, response, http.StatusOK)
		peers := parseResponse[struct{ Members []groupPeer }](t, response).Members
		if len(peers) != 1 {
			t.Fatalf("group has %d peers, want 1", len(peers))
		}
		return peers[0]
	}
	if got := peer(host); got.Name != "macmini" || !got.Online {
		t.Fatalf("peer after exchange = %q (online=%t), want macmini online", got.Name, got.Online)
	}
	if got := peer(guest); got.Name != "laptop" {
		t.Fatalf("peer after inbound exchange = %q, want laptop", got.Name)
	}

	hostListener.Close()
	guestListener.Close()
	host.host.group.mu.Lock()
	grant := host.host.group.active().Active[guest.environment]
	reachable := host.host.group.reachable[grant]
	reachable.at = time.Time{}
	host.host.group.reachable[grant] = reachable
	host.host.group.mu.Unlock()
	if got := peer(host); got.Name != "macmini" || got.Online {
		t.Fatalf("peer after disconnect = %q (online=%t), want macmini offline", got.Name, got.Online)
	}

	for _, test := range []struct {
		viewer fixture
		name   string
	}{{host, "macmini"}, {guest, "laptop"}} {
		viewer := test.viewer
		if err := viewer.store.Close(); err != nil {
			t.Fatal(err)
		}
		store, err := state.Open(viewer.dir, nil, func(*state.State) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		restarted := New(t.Context(), store, viewer.host.vault, viewer.host.exec)
		restarted.DataDir = viewer.dir
		if err := restarted.InitGroup(); err != nil {
			t.Fatal(err)
		}
		viewer.local = http.NewServeMux()
		restarted.RegisterLocal(viewer.local)
		if got := peer(viewer); got.Name != test.name || got.Online {
			t.Errorf("peer after restart = %q (online=%t), want %s offline", got.Name, got.Online, test.name)
		}
	}
}

func TestLANGroupJoinReportsUnresolvedAddress(t *testing.T) {
	guest := newFixture(t)
	listener := httptest.NewTLSServer(guest.remote)
	defer listener.Close()
	guest.host.SetLANURL(listener.URL)
	wantStatus(t, groupLocal(t, guest, "POST", "", map[string]bool{"enabled": true}), 200)
	guest.host.groupPairLAN.Transport.(*http.Transport).DialContext = func(context.Context, string, string) (net.Conn, error) {
		return nil, &net.DNSError{Name: "unresolvable-yobo.local", IsNotFound: true}
	}
	response := groupLocal(t, guest, "POST", "/join", map[string]string{"address": "unresolvable-yobo.local:8443", "code": "123456"})
	wantStatus(t, response, 409)
	if got := parseResponse[struct{ Error string }](t, response).Error; got != "lan_name_unresolved" {
		t.Fatalf("error = %q, want lan_name_unresolved", got)
	}
}

func TestPairedGroupSyncAcrossSubnets(t *testing.T) {
	host, guest := newFixture(t), newFixture(t)
	host.host.exec = groupTestExecution{host.host.exec}
	var routed atomic.Bool
	listener := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if routed.Load() {
			r.RemoteAddr = "198.51.100.2:23456"
		}
		host.remote.ServeHTTP(w, r)
	}))
	t.Cleanup(listener.Close)
	host.host.SetLANURL(listener.URL)
	guest.host.SetLANURL("https://127.0.0.1:8443")
	for _, f := range []fixture{host, guest} {
		wantStatus(t, groupLocal(t, f, "POST", "", map[string]bool{"enabled": true}), 200)
	}
	window := groupLocal(t, host, "POST", "/pairing", nil)
	wantStatus(t, window, 200)
	pair := parseResponse[struct{ Code, Address string }](t, window)
	wantStatus(t, groupLocal(t, guest, "POST", "/join", pair), 200)
	id := host.host.group.window.pending
	wantStatus(t, groupLocal(t, host, "POST", "/decision", map[string]any{"id": id, "approve": true}), 200)
	guest.host.pollGroupPair(t.Context())

	// The OS can reach the saved peer address, but the guest's listener is now on another subnet.
	routed.Store(true)
	guest.host.lanBind = "192.0.2.2:8443"
	guest.host.syncGroupPeers(t.Context())
	status := parseResponse[struct{ Members []groupPeer }](t, groupLocal(t, guest, "GET", "", nil))
	if len(status.Members) != 1 || !status.Members[0].Online {
		t.Fatal("paired peer stayed offline on the routed network")
	}

	peer := status.Members[0]
	request := httptest.NewRequest("GET", "/v1/device-sync/client/environments/"+peer.ID+"/sync/v1/shell", nil)
	request.Header.Set("X-Yobo-Profile", peer.Profile)
	request.Header.Set("X-Yobo-Host-Key", peer.HostKey)
	wantStatus(t, call(guest.local, request), 200)

	response, err := listener.Client().Get(listener.URL + "/sync/v1/shell")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusForbidden {
		t.Fatalf("unsigned request across subnets returned %d, want 403", response.StatusCode)
	}
}

func TestLANDeviceGroupDirectSync(t *testing.T) {
	query := filepath.Join(t.TempDir(), "query-events")
	if err := os.WriteFile(query, []byte("#!/bin/sh\nprintf '[]'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	var listeners []*httptest.Server
	var devices []fixture
	for _, name := range []string{"A", "B", "C"} {
		f := newFixtureWithSources(t, eventtasks.Sources{Adapters: map[string]eventsource.Adapter{
			"query": eventsource.Query{Command: []string{query}, Interval: 15 * time.Second},
		}})
		f.host.exec = groupTestExecution{f.host.exec}
		listener := httptest.NewTLSServer(f.remote)
		t.Cleanup(listener.Close)
		f.host.SetLANURL(listener.URL)
		wantStatus(t, call(f.local, httptest.NewRequest("POST", "/v1/device-sync/sharing", strings.NewReader(`{"enabled":false}`))), 200)
		wantStatus(t, groupLocal(t, f, "POST", "", map[string]any{"enabled": true, "name": name}), 200)
		if err := f.store.Update("bot.saved", "", "", func(st *state.State) error {
			st.Bot("bot").Name = strings.ToLower(name) + "1"
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		devices, listeners = append(devices, f), append(listeners, listener)
	}
	a, b, c := devices[0], devices[1], devices[2]
	pair := func(host, guest fixture, route string, rejectCode bool) {
		t.Helper()
		window := groupLocal(t, host, "POST", "/pairing", nil)
		wantStatus(t, window, 200)
		code := parseResponse[struct{ Code string }](t, window).Code
		if rejectCode {
			wrong := "000000"
			if wrong == code {
				wrong = "000001"
			}
			if err := guest.host.requestGroupPair(ctx, route, wrong); err != errInvalidGroupCode {
				t.Fatalf("wrong code: %v", err)
			}
		}
		if err := guest.host.requestGroupPair(ctx, route, code); err != nil {
			t.Fatal(err)
		}
		id := host.host.group.window.pending
		if id == "" {
			t.Fatal("missing pending request")
		}
		decision := map[string]any{"id": id, "approve": true}
		wantStatus(t, groupLocal(t, host, "POST", "/decision", decision), 200)
		wantStatus(t, groupLocal(t, host, "POST", "/decision", decision), 409)
		if !rejectCode {
			wantStatus(t, groupLocal(t, host, "POST", "/pairing", nil), 200)
		}
		guest.host.pollGroupPair(ctx)
		if guest.host.group.outgoing.status != "approved" {
			t.Fatalf("guest did not receive approval: %s", guest.host.group.outgoing.status)
		}
		if rejectCode {
			if err := guest.host.requestGroupPair(ctx, route, code); err != errInvalidGroupCode {
				t.Fatalf("used code was accepted: %v", err)
			}
		}
	}
	pair(a, b, listeners[0].URL, true)
	pair(a, c, listeners[0].URL, false)
	b.host.syncGroupPeers(ctx)
	c.host.syncGroupPeers(ctx)
	beforeRevocation, err := os.ReadFile(b.host.groupPath())
	if err != nil {
		t.Fatal(err)
	}
	peerRequest := func(from, target fixture, method, path string, payload any) *httptest.ResponseRecorder {
		t.Helper()
		contacts := from.host.groupContacts("", target.environment)
		if len(contacts) != 1 {
			t.Fatalf("peer not discovered: %s -> %s", from.environment, target.environment)
		}
		contact := contacts[0]
		profile := cacheProfile(contact.ledger, contact.self, contact.grant)
		request := httptest.NewRequest(method, "/v1/device-sync/client/environments/"+target.environment+"/sync/v1/"+path, jsonRequest(t, payload))
		request.Header.Set("X-Yobo-Profile", profile)
		request.Header.Set("X-Yobo-Host-Key", contact.ledger.ByID[contact.grant].Member.HostKey)
		request.Header.Set("Content-Type", "application/json")
		return call(from.local, request)
	}
	for _, from := range devices {
		for _, target := range devices {
			if from.environment == target.environment {
				continue
			}
			shell := peerRequest(from, target, "GET", "shell", nil)
			wantStatus(t, shell, 200)
			shellData := parseResponse[struct{ Bots []state.SyncObject }](t, shell)
			if len(shellData.Bots) != 2 {
				t.Fatalf("expected all Bots, including the former private Bot: %s", shell.Body.String())
			}
			detail := peerRequest(from, target, "GET", "conversations/talk", nil)
			wantStatus(t, detail, 200)
			if !strings.Contains(detail.Body.String(), "hello") {
				t.Fatal("missing conversation history")
			}
		}
	}

	t.Run("rename a sidebar group on its owning device", func(t *testing.T) {
		create := envelope(t, b, "bot.group.create", "private", map[string]string{"name": "Weekly"})
		created := peerRequest(a, b, "POST", "commands", create)
		wantStatus(t, created, 200)
		id := parseResponse[state.SyncReceipt](t, created).GroupID
		rename := func(target, name string) command {
			return envelope(t, b, "bot.group.rename", target, map[string]string{"name": name})
		}
		for _, invalid := range []command{
			rename("", "Other"), rename("ungrouped", "Other"), rename("absent", "Other"),
			rename(id, "  "), rename(id, strings.Repeat("x", 31)),
			envelope(t, b, "bot.group.rename", id, map[string]string{"name": "Other", "direction": "down"}),
		} {
			wantStatus(t, peerRequest(a, b, "POST", "commands", invalid), 400)
		}
		change := rename(id, "  Reports  ")
		stale := change
		stale.Epoch = state.ID()
		wantStatus(t, peerRequest(a, b, "POST", "commands", stale), 409)
		result := peerRequest(a, b, "POST", "commands", change)
		wantStatus(t, result, 200)
		saved := parseResponse[state.SyncReceipt](t, result)
		if saved.GroupID != id || saved.CommandID != change.ID || saved.BotID != "" {
			t.Fatalf("unexpected rename receipt: %+v", saved)
		}
		observer := peerRequest(c, b, "GET", "shell", nil)
		wantStatus(t, observer, 200)
		shell := parseResponse[struct {
			BotGroups              []bots.BotGroup
			EnvironmentPermissions []string
		}](t, observer)
		if !slices.Contains(shell.EnvironmentPermissions, "rename_bot_group") ||
			!slices.Contains(shell.BotGroups, bots.BotGroup{ID: id, Name: "Reports"}) {
			t.Fatal("the third device did not receive the renamed group and permission")
		}
		wantStatus(t, peerRequest(c, b, "POST", "commands", rename(id, "Daily")), 200)
		for _, retry := range []*httptest.ResponseRecorder{
			peerRequest(a, b, "POST", "commands", change),
			peerRequest(a, b, "GET", "commands/"+change.ID+"?expectedDataEpoch="+b.epoch, nil),
		} {
			wantStatus(t, retry, 200)
			if parseResponse[state.SyncReceipt](t, retry) != saved {
				t.Fatal("retry did not return the original group receipt")
			}
		}
		host, _ := b.store.Snapshot()
		if host.Bot("private").GroupID != id || host.BotGroups[0].Name != "Daily" {
			t.Fatal("retry changed group membership or overwrote a newer name")
		}
	})

	commandID := state.ID()
	create := map[string]any{"commandId": commandID, "environmentId": b.environment, "expectedDataEpoch": b.epoch,
		"type": "bot.create", "target": "", "payload": map[string]string{"name": "Target Bot", "engine": "codex", "color": "teal"}}
	var concurrent sync.WaitGroup
	results := make([]*httptest.ResponseRecorder, 2)
	for i := range results {
		concurrent.Go(func() { results[i] = peerRequest(a, b, "POST", "commands", create) })
	}
	concurrent.Wait()
	for _, result := range results {
		wantStatus(t, result, 200)
	}
	receipt := parseResponse[state.SyncReceipt](t, results[0])
	if second := parseResponse[state.SyncReceipt](t, results[1]); receipt.BotID == "" || receipt != second {
		t.Fatalf("duplicate creation: %+v %+v", receipt, second)
	}
	lookup := peerRequest(a, b, "GET", "commands/"+commandID+"?expectedDataEpoch="+b.epoch, nil)
	wantStatus(t, lookup, 200)
	if parseResponse[state.SyncReceipt](t, lookup) != receipt {
		t.Fatal("lost-response lookup returned a different receipt")
	}
	for _, f := range devices {
		st, _ := f.store.ReadOnly()
		bot := st.Bot(receipt.BotID)
		if (f.environment == b.environment) != (bot != nil) || bot != nil && bot.Color != "teal" {
			t.Fatalf("unexpected ownership on %s: %+v", f.environment, bot)
		}
	}

	conversationPath := "conversations/" + receipt.ConversationID
	opened := parseResponse[struct{ WorkspaceRef string }](t, peerRequest(a, b, "GET", conversationPath, nil))
	send := envelope(t, b, "message.send", receipt.ConversationID, map[string]string{
		"text": "Set up an event-triggered task.", "workspaceRef": opened.WorkspaceRef,
	})
	accepted := peerRequest(a, b, "POST", "commands", send)
	wantStatus(t, accepted, 200)
	sent := parseResponse[state.SyncReceipt](t, accepted)
	hostState, _ := b.store.Snapshot()
	clientState, _ := a.store.Snapshot()
	var sender state.SyncDevice
	for _, record := range hostState.Sync.Receipts {
		if record.CommandID == send.ID {
			sender, _ = hostState.Sync.Device(record.OriginDeviceID)
		}
	}
	if run := hostState.Run(sent.RunID); run == nil || !run.SyncedInput || run.BotID != receipt.BotID ||
		clientState.Run(sent.RunID) != nil || sender.PeerEnvironment != a.environment {
		t.Fatal("paired chat did not record its authenticated sender and enqueue work on the Bot's host")
	}

	const taskID = "paired-event-task"
	if err := b.store.Update("test.event_task", receipt.ConversationID, "", func(st *state.State) error {
		st.Routines = append(st.Routines, routines.Routine{
			ID: taskID, BotID: receipt.BotID, ConversationID: receipt.ConversationID, Name: "Query task",
			Instructions: "Report in this conversation.", Workdir: b.dir, StateVersion: 1, Revision: 1, Created: state.Now(),
			EventTrigger: &routines.EventTrigger{Kind: "query", Workflow: "mr_review", Scope: "local", Condition: "A new merge request appears in the query results.", DeviceID: b.environment},
		})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	config := peerRequest(a, b, "GET", "routines/"+taskID, nil)
	wantStatus(t, config, 200)
	patch := envelope(t, b, "routine.patch", taskID, map[string]any{"instructions": "Summarize the findings.", "expectedInstructionRevision": 1})
	wantStatus(t, peerRequest(a, b, "POST", "commands", patch), 200)
	resume := envelope(t, b, "routine.control", taskID, map[string]any{"action": "resume", "expectedVersion": 2})
	wantStatus(t, peerRequest(a, b, "POST", "commands", resume), 200)
	eventDetail := peerRequest(a, b, "GET", conversationPath, nil)
	wantStatus(t, eventDetail, 200)
	visible := parseResponse[struct {
		Routines []struct{ Value routines.Routine }
	}](t, eventDetail)
	if len(visible.Routines) != 1 || !visible.Routines[0].Value.Enabled || visible.Routines[0].Value.ListenerStatus != "connecting" ||
		visible.Routines[0].Value.EventTrigger == nil || visible.Routines[0].Value.EventTrigger.Kind != "query" ||
		visible.Routines[0].Value.EventTrigger.Condition != "A new merge request appears in the query results." ||
		strings.Contains(eventDetail.Body.String(), b.dir) {
		t.Fatalf("paired view did not receive the host's updated task state: %s", eventDetail.Body.String())
	}

	t.Run("read matched messages on the owning device", func(t *testing.T) {
		if err := b.store.Update("test.event_task", receipt.ConversationID, "", func(st *state.State) error {
			trigger := routines.EventTrigger{Kind: routines.EventDingTalkKind, Profile: "org:me", DeviceID: b.environment}
			st.Routines = append(st.Routines, routines.Routine{ID: "inbox", Name: "Inbox", BotID: receipt.BotID,
				ConversationID: receipt.ConversationID, EventTrigger: &trigger})
			st.Occurrences = append(st.Occurrences, routines.RoutineOccurrence{ID: "incoming", RoutineID: "inbox", ObservedAt: state.Now(),
				Event: &routines.EventReceipt{Trigger: trigger, MessageID: "private-id",
					Payload: []byte(`{"type":"user_im_message_receive_at","sender":"Alex","content":"Matched text","subscribe_id":"private-subscription"}`)}})
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		detail := peerRequest(a, b, "GET", conversationPath, nil)
		wantStatus(t, detail, 200)
		if strings.Contains(detail.Body.String(), "Matched text") {
			t.Fatal("monitored messages leaked into the default snapshot")
		}
		cursor := parseResponse[struct{ Cursor Cursor }](t, detail).Cursor
		path := conversationPath + "/monitored-messages?routine=inbox&dataEpoch=" + cursor.DataEpoch + "&authorizationVersion="
		read := peerRequest(a, b, "GET", path+strconv.FormatUint(cursor.AuthorizationVersion, 10), nil)
		wantStatus(t, read, 200)
		if !strings.Contains(read.Body.String(), "Matched text") || strings.Contains(read.Body.String(), "private-") ||
			strings.Contains(read.Body.String(), "org:me") {
			t.Fatalf("unexpected message projection: %s", read.Body.String())
		}
		wantStatus(t, peerRequest(a, b, "GET", path+strconv.FormatUint(cursor.AuthorizationVersion+1, 10), nil), 403)
	})

	listeners[0].Close()
	c.host.syncGroupPeers(ctx)
	for _, direction := range [][2]fixture{{b, c}, {c, b}} {
		wantStatus(t, peerRequest(direction[0], direction[1], "GET", "shell", nil), 200)
	}
	detail := peerRequest(c, b, "GET", "conversations/"+receipt.ConversationID, nil)
	wantStatus(t, detail, 200)
	shell := peerRequest(c, b, "GET", "shell", nil)
	if !strings.Contains(shell.Body.String(), "Target Bot") || !strings.Contains(shell.Body.String(), receipt.ConversationID) {
		t.Fatal(shell.Body.String())
	}

	t.Run("delete on the owning device", func(t *testing.T) {
		if !strings.Contains(shell.Body.String(), `"delete_bot"`) {
			t.Fatal("shell did not advertise remote deletion")
		}
		requestDelete := func(id string) command { return envelope(t, b, "bot.delete", id, struct{}{}) }
		for id, code := range map[string]string{receipt.BotID: "bot_delete_busy", "bot": "bot_delete_assistant"} {
			blocked := peerRequest(a, b, "POST", "commands", requestDelete(id))
			wantStatus(t, blocked, 409)
			if parseResponse[map[string]string](t, blocked)["error"] != code {
				t.Fatal(blocked.Body.String())
			}
		}
		if err := b.store.Update("test.routine", "secret", "", func(st *state.State) error {
			st.Routines = append(st.Routines, routines.Routine{ID: "private-task", BotID: "private", ConversationID: "secret", Enabled: true})
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		deleteCommand := requestDelete("private")
		stale := deleteCommand
		stale.Epoch = state.ID()
		wantStatus(t, peerRequest(a, b, "POST", "commands", stale), 409)
		deleted := peerRequest(a, b, "POST", "commands", deleteCommand)
		wantStatus(t, deleted, 200)
		deletedReceipt := parseResponse[state.SyncReceipt](t, deleted)
		if !deletedReceipt.BotDeleted || deletedReceipt.BotID != "private" {
			t.Fatalf("unexpected deletion receipt: %+v", deletedReceipt)
		}
		path := "commands/" + deleteCommand.ID + "?expectedDataEpoch=" + b.epoch
		for _, retry := range []*httptest.ResponseRecorder{
			peerRequest(a, b, "POST", "commands", deleteCommand), peerRequest(a, b, "GET", path, nil),
		} {
			wantStatus(t, retry, 200)
			if parseResponse[state.SyncReceipt](t, retry) != deletedReceipt {
				t.Fatal("retry did not return the deletion receipt")
			}
		}
		wantStatus(t, peerRequest(c, b, "GET", path, nil), 404)
		observer := peerRequest(c, b, "GET", "shell", nil)
		wantStatus(t, observer, 200)
		if strings.Contains(observer.Body.String(), `"id":"private"`) {
			t.Fatal("the deleted Bot remained in the observer's shell")
		}
		host, _ := b.store.Snapshot()
		local, _ := a.store.Snapshot()
		taskStopped := slices.ContainsFunc(host.Routines, func(task routines.Routine) bool {
			return task.ID == "private-task" && task.Deleted && !task.Enabled
		})
		if host.Bot("private") != nil || host.Conversation("secret") == nil || local.Bot("private") == nil || !taskStopped {
			t.Fatal("deletion must remove the host's Bot and stop its task while preserving history and the other device's Bot")
		}
	})

	wantStatus(t, groupLocal(t, b, "DELETE", "/members/"+c.environment, nil), 200)
	wantStatus(t, peerRequest(c, b, "GET", "shell", nil), 403)
	c.host.syncGroupPeers(ctx)
	if c.host.group.active() != nil {
		t.Fatal("removed device did not learn its revocation")
	}
	old, _ := c.store.ReadOnly()
	if old.Bot("bot") == nil || old.Conversation("talk") == nil {
		t.Fatal("leaving the group affected local data")
	}
	pair(b, c, listeners[1].URL, false)
	wantStatus(t, peerRequest(c, b, "GET", "shell", nil), 200)

	aListener := httptest.NewTLSServer(a.remote)
	defer aListener.Close()
	a.host.SetLANURL(aListener.URL)
	wantStatus(t, groupLocal(t, c, "POST", "/members/"+a.environment+"/address", map[string]string{"address": aListener.URL}), 200)
	wantStatus(t, peerRequest(c, a, "GET", "descriptor?challenge="+state.ID(), nil), 200)
	wantStatus(t, peerRequest(c, a, "GET", "shell", nil), 200)
	wantStatus(t, groupLocal(t, b, "POST", "", map[string]any{"enabled": false}), 200)
	c.host.syncGroupPeers(ctx)
	a.host.syncGroupPeers(ctx)
	wantStatus(t, peerRequest(c, a, "GET", "shell", nil), 200)
	if c.host.group.active().Active[b.environment] != "" || a.host.group.active().Active[b.environment] != "" {
		t.Fatal("the remaining devices did not apply B's self-revocation")
	}
	if err := os.WriteFile(b.host.groupPath(), beforeRevocation, 0600); err != nil {
		t.Fatal(err)
	}
	restarted := New(ctx, b.store, b.host.vault, b.host.exec)
	restarted.DataDir = b.dir
	if err := restarted.InitGroup(); err != nil {
		t.Fatal(err)
	}
	if restarted.group.active() != nil || restarted.group.disk.Enabled {
		t.Fatal("rolling back the group file resurrected old grants")
	}
	st, _ := b.store.ReadOnly()
	if st.Bot(receipt.BotID) == nil || st.Conversation(receipt.ConversationID) == nil {
		t.Fatal("discarding an untrusted group file affected local Bot data")
	}
}

func TestLANGroupConcurrentRevocation(t *testing.T) {
	member := func() (membership.Member, ed25519.PrivateKey) {
		host, key, _ := ed25519.GenerateKey(nil)
		client, _, _ := ed25519.GenerateKey(nil)
		return membership.Member{ID: state.ID(), Name: "Device", HostKey: encoding.EncodeToString(host), ClientKey: encoding.EncodeToString(client), Route: "https://127.0.0.1:8443"}, key
	}
	a, ka := member()
	b, kb := member()
	c, _ := member()
	d, _ := member()
	ledger, err := membership.Verify([]membership.Record{(membership.Record{Group: state.ID(), Kind: "root", Member: &a, Generation: 1}).Signed(ka)})
	if err != nil {
		t.Fatal(err)
	}
	ledger, err = ledger.Append(ledger.Add(a.ID, b, ka))
	if err != nil {
		t.Fatal(err)
	}
	ledger, err = ledger.Append(ledger.Add(b.ID, c, kb))
	if err != nil {
		t.Fatal(err)
	}
	removed, invitation := ledger.Remove(a.ID, b.ID, ka), ledger.Add(b.ID, d, kb)
	for _, order := range [][]membership.Record{{removed, invitation}, {invitation, removed, invitation}} {
		updated, err := ledger.Append(order...)
		if err != nil {
			t.Fatal(err)
		}
		if updated.Active[b.ID] != "" || updated.Active[d.ID] != "" || updated.Active[c.ID] == "" {
			t.Fatalf("revocation boundary did not converge: %+v", updated.Active)
		}
		rejoined, err := updated.Append(updated.Add(a.ID, b, ka))
		if err != nil || rejoined.ByID[rejoined.Active[b.ID]].Generation != 2 || rejoined.Active[d.ID] != "" {
			t.Fatalf("invalid rejoin: %v", err)
		}
	}
}

func TestLANGroupReplaysAndExpiredWindows(t *testing.T) {
	f := newFixture(t)
	listener := httptest.NewTLSServer(f.remote)
	defer listener.Close()
	f.host.SetLANURL(listener.URL)
	wantStatus(t, groupLocal(t, f, "POST", "", map[string]any{"enabled": true}), 200)
	wantStatus(t, groupLocal(t, f, "POST", "/pairing", nil), 200)
	ctx := context.Background()
	id := state.ID()
	frame := groupPairFrame{"begin", id, []byte("not a CPace point")}
	req := func() error {
		_, _, err := groupPairHTTP(ctx, f.host.desktopLAN, listener.URL, frame)
		return err
	}
	if req() != errInvalidGroupCode || req() != errInvalidGroupCode || len(f.host.group.window.attempts) != 1 {
		t.Fatal("pair transcript replay opened a second attempt")
	}
	f.host.group.window.expires = time.Now().Add(-time.Second)
	frame.ID = state.ID()
	if req() != errInvalidGroupCode || len(f.host.group.window.attempts) != 1 {
		t.Fatal("an expired window accepted an attempt")
	}
	for _, path := range []string{"shell", "subscriptions", "commands", "files/a/versions/b"} {
		method := http.MethodGet
		if path == "subscriptions" || path == "commands" {
			method = http.MethodPost
		}
		request, _ := http.NewRequest(method, listener.URL+"/sync/v1/"+path, nil)
		response, err := f.host.desktopLAN.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, response.Body)
		response.Body.Close()
		if response.StatusCode != 403 {
			t.Fatalf("unpaired access to %s returned %d", path, response.StatusCode)
		}
	}
}

func TestLANGroupConcurrentPairingAndRefusal(t *testing.T) {
	host, one, two := newFixture(t), newFixture(t), newFixture(t)
	var listeners []*httptest.Server
	for _, f := range []fixture{host, one, two} {
		listener := httptest.NewTLSServer(f.remote)
		listeners = append(listeners, listener)
		t.Cleanup(listener.Close)
		f.host.SetLANURL(listener.URL)
		wantStatus(t, groupLocal(t, f, "POST", "", map[string]any{"enabled": true}), 200)
	}
	code := parseResponse[struct{ Code string }](t, groupLocal(t, host, "POST", "/pairing", nil)).Code
	var calls sync.WaitGroup
	guests := []fixture{one, two}
	out := make([]error, len(guests))
	for i, guest := range guests {
		calls.Go(func() { out[i] = guest.host.requestGroupPair(t.Context(), listeners[0].URL, code) })
	}
	calls.Wait()
	if (out[0] == nil) == (out[1] == nil) {
		t.Fatalf("expected exactly one pending request, got %v", out)
	}
	id := host.host.group.window.pending
	decision := map[string]any{"id": id, "approve": false}
	wantStatus(t, groupLocal(t, host, "POST", "/decision", decision), 200)
	decision["approve"] = true
	wantStatus(t, groupLocal(t, host, "POST", "/decision", decision), 409)
	for i, guest := range guests {
		guest.host.pollGroupPair(t.Context())
		if guest.host.group.active() != nil || out[i] == nil && guest.host.group.outgoing.status != "rejected" {
			t.Fatal("a replay of the declined request obtained authorization")
		}
	}
	if host.host.group.active() != nil {
		t.Fatal("declining the request created a group")
	}
}
