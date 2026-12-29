package devicesync

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"yobo/server/internal/app/connections"
	"yobo/server/internal/connectors"
	"yobo/server/internal/secrets"
	"yobo/server/internal/secrets/secretstest"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
)

type accessResources struct {
	connections.Provider
	read func(context.Context, connectors.Connection) ([]connectors.ConnectorResource, error)
}

func (p accessResources) Resources(ctx context.Context, account connectors.Connection) ([]connectors.ConnectorResource, error) {
	return p.read(ctx, account)
}

func TestSignedConnectionAccessLimitsOptionsAndRemember(t *testing.T) {
	f := newFixture(t)
	viewer, approver, manager := newTestDevice(), newTestDevice(), newTestDevice()
	f.addDevice(t, viewer, []string{state.SyncView})
	f.addDevice(t, approver, []string{state.SyncView, state.SyncApprove})
	f.addDevice(t, manager, []string{state.SyncView, state.SyncApprove, state.SyncManageBot})
	revokeWhileReading, changeAccountWhileReading := false, false
	resourceCalls := 0
	provider := accessResources{read: func(_ context.Context, account connectors.Connection) ([]connectors.ConnectorResource, error) {
		resourceCalls++
		if account.ID != "mail" {
			t.Fatalf("provider unexpectedly called for %q", account.ID)
		}
		if revokeWhileReading {
			if err := f.store.Update("test.revoke", "", "", func(st *state.State) error {
				delete(st.Sync.Devices, approver.id)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		}
		if changeAccountWhileReading {
			if err := f.store.Update("test.reconnect", "", "", func(st *state.State) error {
				st.Connection("mail").Revision++
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		}
		return []connectors.ConnectorResource{{ID: "inbox", Name: "Inbox"}}, nil
	}}
	f.host.Connections = connections.New(t.Context(), f.store, &secrets.Vault{Store: secretstest.NewStore()}, connections.Config{
		Providers: map[string]connections.Provider{"gmail": provider}, Workflows: connections.Workflows{Wake: func() {}},
	})
	if err := f.store.Update("test.connection_requests", "", "", func(st *state.State) error {
		for _, target := range []struct{ id, bot, conversation, expiry string }{
			{"once", "bot", "talk", time.Now().Add(time.Hour).Format(time.RFC3339Nano)},
			{"remember", "bot", "talk", time.Now().Add(2 * time.Hour).Format(time.RFC3339Nano)},
			{"expired", "bot", "talk", time.Now().Add(-time.Hour).Format(time.RFC3339Nano)},
			{"private", "private", "secret", time.Now().Add(time.Hour).Format(time.RFC3339Nano)},
		} {
			st.Runs = append(st.Runs, state.Run{ID: target.id + "-run", BotID: target.bot, ConversationID: target.conversation, WorkItemID: target.id + "-work"})
			st.WorkItems = append(st.WorkItems, work.WorkItem{ID: target.id + "-work", BotID: target.bot, ConversationID: target.conversation,
				ActiveRunID: target.id + "-run", Status: "waiting_connection", ConnectorPending: target.id})
			st.ConnectionRequests = append(st.ConnectionRequests, connectors.ConnectionRequest{ID: target.id, BotID: target.bot,
				WorkItemID: target.id + "-work", OriginRunID: target.id + "-run", AppID: "gmail", Status: "pending", Expires: target.expiry})
		}
		st.SetInstalled("gmail", true)
		st.SetInstalled("163", true)
		st.Connections = []connectors.Connection{
			{ID: "mail", AppID: "gmail", Alias: "Work mail", Status: "active", CanRead: true, Revision: 1, RemoteID: "secret-upstream", OwnerID: "secret-owner"},
			{ID: "other-app", AppID: "163", Status: "active", CanRead: true},
			{ID: "disconnected", AppID: "gmail", Status: "disconnected", CanRead: true},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if value := f.detail(t, viewer)["connectionRequests"]; value != nil {
		t.Fatalf("view-only device received %s", value)
	}
	if value := string(f.detail(t, approver)["connectionRequests"]); !strings.Contains(value, `"workItemId":"once-work"`) || strings.Contains(value, `"id":"private"`) {
		t.Fatalf("incorrect request detail %s", value)
	}
	path := "/sync/v1/connection-requests/once"
	for _, read := range []struct {
		device testDevice
		path   string
		status int
	}{
		{viewer, path, 403}, {approver, "/sync/v1/connection-requests/private", 403},
		{approver, path + "/accounts/other-app/resources", 403}, {approver, path + "/accounts/disconnected/resources", 403},
		{approver, "/sync/v1/connection-requests/expired/accounts/mail/resources", 409},
	} {
		wantStatus(t, call(f.remote, read.device.request("GET", read.path, f.environment, nil)), read.status)
	}
	if resourceCalls != 0 {
		t.Fatalf("out-of-scope reads reached provider %d times", resourceCalls)
	}
	options := call(f.remote, approver.request("GET", path, f.environment, nil))
	wantStatus(t, options, 200)
	body := options.Body.String()
	if !strings.Contains(body, `"alias":"Work mail"`) || !strings.Contains(body, `"mail_read_message"`) {
		t.Fatalf("missing account options %s", body)
	}
	for _, hidden := range []string{"secret-upstream", "secret-owner", "other-app", "disconnected", "mail_send_message"} {
		if strings.Contains(body, hidden) {
			t.Fatalf("options expose %q in %s", hidden, body)
		}
	}
	read := call(f.remote, approver.request("GET", path+"/accounts/mail/resources", f.environment, nil))
	wantStatus(t, read, 200)
	if !strings.Contains(read.Body.String(), `"id":"inbox"`) {
		t.Fatalf("missing resource %s", read.Body.String())
	}

	decide := func(target string, remember bool) command {
		return envelope(t, f, "connection.decide", target, connectors.ResolveConnectionInput{
			WorkItemID: target + "-work", ConnectionID: "mail", Actions: []string{"mail_read_message"},
			Resources: []string{"inbox"}, Remember: remember,
		})
	}
	post := func(device testDevice, cmd command, status int) {
		wantStatus(t, call(f.remote, device.request("POST", "/sync/v1/commands", f.environment, cmd)), status)
	}
	post(approver, decide("once", true), 403)
	st, _ := f.store.Snapshot()
	if len(st.ConnectionGrants) != 0 || st.ConnectionRequests[0].Status != "pending" || resourceCalls != 1 {
		t.Fatal("refused remembered grant reached the provider or changed host state")
	}
	managerCursor := f.detail(t, manager)["cursor"]
	viewerCursor := f.detail(t, viewer)["cursor"]
	once := decide("once", false)
	post(approver, once, 200)
	post(approver, once, 200)
	st, _ = f.store.Snapshot()
	if len(st.ConnectionGrants) != 1 || st.ConnectionGrants[0].WorkItemID != "once-work" || resourceCalls != 2 {
		t.Fatalf("expected one Work grant and idempotent receipt, got %+v (%d resource calls)", st.ConnectionGrants, resourceCalls)
	}
	observed := call(f.remote, manager.request("GET", path, f.environment, nil))
	wantStatus(t, observed, 200)
	var terminal map[string]json.RawMessage
	if err := json.Unmarshal(observed.Body.Bytes(), &terminal); err != nil || string(terminal["status"]) != `"selected"` || terminal["accounts"] != nil {
		t.Fatalf("terminal response %s, %v", observed.Body.String(), err)
	}
	if !strings.Contains(string(f.detail(t, manager)["connectionRequests"]), `"status":"selected"`) {
		t.Fatal("second device did not observe the decision")
	}

	server := httptest.NewTLSServer(f.remote)
	t.Cleanup(server.Close)
	for _, check := range []struct {
		device  testDevice
		cursor  json.RawMessage
		visible bool
	}{{manager, managerCursor, true}, {viewer, viewerCursor, false}} {
		scanner := streamScanner(t, server, f, check.device, streamPath(t, f, check.device, check.cursor, false))
		var result batch
		if err := json.Unmarshal(streamFrame(t, scanner, "commit"), &result); err != nil {
			t.Fatal(err)
		}
		var found bool
		for _, change := range result.Changes {
			if change.Kind == "connectionRequest" && change.ID == "once" && strings.Contains(string(change.Value), `"status":"selected"`) {
				found = true
			}
		}
		if found != check.visible {
			t.Fatalf("expected decision visibility %v, got %+v", check.visible, result.Changes)
		}
	}

	revokeWhileReading = true
	read = call(f.remote, approver.request("GET", "/sync/v1/connection-requests/remember/accounts/mail/resources", f.environment, nil))
	wantStatus(t, read, 403)
	if strings.Contains(read.Body.String(), "inbox") {
		t.Fatal("resource response exposed a revoked selection")
	}
	revokeWhileReading = false
	changeAccountWhileReading = true
	post(manager, decide("remember", true), 409)
	st, _ = f.store.Snapshot()
	if len(st.ConnectionGrants) != 1 || st.ConnectionRequests[1].Status != "pending" {
		t.Fatal("stale account selection changed the grant or the pending request")
	}
	changeAccountWhileReading = false
	post(manager, decide("remember", true), 200)
	st, _ = f.store.Snapshot()
	if len(st.ConnectionGrants) != 3 || st.ConnectionGrants[1].WorkItemID != "remember-work" || st.ConnectionGrants[2].WorkItemID != "" {
		t.Fatalf("expected one extra Work grant and one remembered grant, got %+v", st.ConnectionGrants)
	}
}
