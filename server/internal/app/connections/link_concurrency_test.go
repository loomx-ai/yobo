package connections

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
	"yobo/server/internal/connectors"
	"yobo/server/internal/connectors/connectortest"
	"yobo/server/internal/state"
)

type heldConnectorLink struct {
	*linkProvider
	holdBegin     bool
	holdCheck     bool
	entered       chan struct{}
	proceed       chan struct{}
	remoteID      string
	cancelled     atomic.Int32
	revoked       atomic.Int32
	cancelError   bool
	checkFailures atomic.Int32
}

func (p *heldConnectorLink) Begin(ctx context.Context, app, owner string, input connectors.ConnectorLinkInput) (connectors.AuthorizationAttempt, error) {
	if p.holdBegin {
		close(p.entered)
		<-p.proceed
	}
	if p.remoteID != "" {
		return connectors.AuthorizationAttempt{ID: p.remoteID + "-attempt"}, nil
	}
	return p.linkProvider.Begin(ctx, app, owner, input)
}

func (p *heldConnectorLink) Check(_ context.Context, link connectors.ConnectorLink) (connectors.Connection, bool, error) {
	if p.holdCheck {
		close(p.entered)
		<-p.proceed
	}
	if p.checkFailures.Add(-1) >= 0 {
		return connectors.Connection{}, false, errors.New("fixture: status unavailable")
	}
	remoteID := p.remoteID
	if remoteID == "" {
		remoteID = "remote-link"
	}
	return connectors.Connection{OwnerID: link.OwnerID, RemoteID: remoteID, Subject: "race@example.test", Status: "active", CanRead: true}, true, nil
}

func (p *heldConnectorLink) CancelAttempt(context.Context, connectors.ConnectorLink) error {
	p.cancelled.Add(1)
	if p.cancelError {
		return errors.New("Authorization is already finishing. Check the connection before trying again.")
	}
	return nil
}

func (p *heldConnectorLink) Revoke(context.Context, connectors.Connection) error {
	p.revoked.Add(1)
	return nil
}

func TestConnectorRemovalCommitsWhileAuthorizationStarts(t *testing.T) {
	c := linkService(t)
	p := &heldConnectorLink{
		linkProvider: &linkProvider{}, holdBegin: true,
		entered: make(chan struct{}), proceed: make(chan struct{}),
	}
	c.providers["gmail"] = p
	ctx := context.Background()
	begin := make(chan error, 1)
	go func() {
		_, err := c.Begin(ctx, "gmail", connectors.ConnectorLinkInput{Read: true})
		begin <- err
	}()
	release := true
	defer func() {
		if release {
			close(p.proceed)
			<-begin
		}
	}()
	awaitConnectorLink(t, p.entered)
	removeAndReinstall(t, c.store, c, ctx)
	close(p.proceed)
	release = false
	if err := <-begin; err == nil {
		t.Fatal("an obsolete authorization was published after removal and reinstallation")
	}
	st, _ := c.store.Snapshot()
	if len(st.ConnectorLinks) != 1 || st.ConnectorLinks[0].Status != "expired" ||
		st.ConnectorLinks[0].DiscardPending || p.cancelled.Load() != 1 {
		t.Fatalf("stale authorization was not canceled: links=%+v cancellations=%d", st.ConnectorLinks, p.cancelled.Load())
	}
}

func TestConnectorRemovalDoesNotImportLateAuthorization(t *testing.T) {
	c := linkService(t)
	p := &heldConnectorLink{
		linkProvider: &linkProvider{}, holdCheck: true,
		entered: make(chan struct{}), proceed: make(chan struct{}),
	}
	c.providers["gmail"] = p
	ctx := context.Background()
	attempt, err := c.Begin(ctx, "gmail", connectors.ConnectorLinkInput{Read: true})
	if err != nil {
		t.Fatal(err)
	}
	check := make(chan error, 1)
	go func() {
		_, err := c.Check(ctx, attempt.ID)
		check <- err
	}()
	release := true
	defer func() {
		if release {
			close(p.proceed)
			<-check
		}
	}()
	awaitConnectorLink(t, p.entered)
	removeAndReinstall(t, c.store, c, ctx)
	close(p.proceed)
	release = false
	_ = <-check
	st, _ := c.store.Snapshot()
	if st.ConnectorLinks[0].Status != "expired" || len(st.Connections) != 1 ||
		st.Connections[0].Status != "disconnected" || !st.Connections[0].RevocationConfirmed || p.revoked.Load() != 1 {
		t.Fatalf("late connection was not revoked: links=%+v connections=%+v revocations=%d",
			st.ConnectorLinks, st.Connections, p.revoked.Load())
	}
}

func TestConnectorRemovalDoesNotImportStaleCloudList(t *testing.T) {
	entered, proceed := make(chan struct{}), make(chan struct{})
	var requests atomic.Int32
	provider, _, account := connectortest.Gateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/yobo/connection-attempts/superseded" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet || r.URL.Path != "/v1/yobo/connections" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if requests.Add(1) == 1 {
			close(entered)
			<-proceed
			_, _ = w.Write([]byte(`[{"id":"stale","appId":"gmail","revision":1,"subject":"old@example.test","status":"active","originAttemptId":"superseded"}]`))
			return
		}
		_, _ = w.Write([]byte(`[
			{"id":"fresh-one","appId":"126","revision":1,"subject":"first@126.com","status":"active"},
			{"id":"fresh-two","appId":"126","revision":1,"subject":"second@126.com","status":"active"}
		]`))
	})
	c := linkService(t)
	c.account, c.providers["gmail"] = account, provider
	if err := c.store.Update("fixture", "", "", func(st *state.State) error {
		st.ConnectorLinks = []connectors.ConnectorLink{{ID: "superseded-local", AppID: "gmail", OwnerID: "alice",
			ProviderID: "superseded", Status: "expired", DiscardPending: true}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	sync := make(chan error, 1)
	go func() { sync <- c.SyncCloudConnections(ctx) }()
	release := true
	defer func() {
		if release {
			close(proceed)
			<-sync
		}
	}()
	awaitConnectorLink(t, entered)
	removeAndReinstall(t, c.store, c, ctx)
	close(proceed)
	release = false
	if err := <-sync; err != nil {
		t.Fatal(err)
	}
	st, _ := c.store.Snapshot()
	if len(st.Connections) != 0 || !st.ConnectorLinks[0].DiscardPending {
		t.Fatalf("stale list resolved or restored an authorization: links=%+v accounts=%+v", st.ConnectorLinks, st.Connections)
	}
	if err := c.SyncCloudConnections(ctx); err != nil {
		t.Fatal(err)
	}
	st, _ = c.store.Snapshot()
	if len(st.Connections) != 2 || !st.Install("126").Enabled {
		t.Fatalf("sync did not import both accounts for a new app: %+v", st.Connections)
	}
}

func TestAbandonedConnectorAuthorizationCanBeRetiredAfterRestart(t *testing.T) {
	_, _, account := connectortest.Gateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/yobo/connections" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`[
			{"id":"remote-link","appId":"gmail","revision":1,"subject":"race@example.test","status":"active"},
			{"id":"other-app","appId":"126","revision":1,"subject":"other@126.com","status":"active"}
		]`))
	})
	p := &heldConnectorLink{
		linkProvider: &linkProvider{}, holdBegin: true, cancelError: true,
		entered: make(chan struct{}), proceed: make(chan struct{}),
	}
	p.checkFailures.Store(2)
	ctx := context.Background()
	dir := t.TempDir()
	var store *state.Store
	open := func() *Service {
		t.Helper()
		var err error
		store, err = openLinkStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		c := newLinkService(ctx, store)
		c.account = account
		c.providers["gmail"] = p
		return c
	}
	c := open()
	t.Cleanup(func() { _ = store.Close() })
	begin := make(chan error, 1)
	go func() {
		_, err := c.Begin(ctx, "gmail", connectors.ConnectorLinkInput{Read: true})
		begin <- err
	}()
	release := true
	defer func() {
		if release {
			close(p.proceed)
			<-begin
		}
	}()
	awaitConnectorLink(t, p.entered)
	removeAndReinstall(t, store, c, ctx)
	close(p.proceed)
	release = false
	if err := <-begin; err == nil {
		t.Fatal("obsolete authorization start unexpectedly succeeded")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	c = open()
	if err := c.SyncCloudConnections(ctx); err != nil {
		t.Fatal(err)
	}
	st, _ := store.Snapshot()
	if len(st.Connections) != 1 || st.Connections[0].AppID != "126" {
		t.Fatalf("unknown abandoned outcome imported a removed account or blocked another app: %+v", st.Connections)
	}
	c.providers["gmail"] = &heldConnectorLink{remoteID: "fresh-gmail"}
	fresh, err := c.Begin(ctx, "gmail", connectors.ConnectorLinkInput{Read: true})
	if err != nil {
		t.Fatal(err)
	}
	if linked, err := c.Check(ctx, fresh.ID); err != nil || linked.Status != "connected" {
		t.Fatalf("an abandoned authorization blocked an explicit fresh relink: %+v, %v", linked, err)
	}
	c.providers["gmail"] = p
	if err := c.SyncCloudConnections(ctx); err != nil {
		t.Fatal(err)
	}
	st, _ = store.Snapshot()
	if len(st.Connections) != 3 || p.revoked.Load() != 1 || st.Connections[1].RemoteID != "fresh-gmail" ||
		st.Connections[1].Status != "active" || !st.Connections[2].RevocationConfirmed {
		t.Fatalf("known abandoned completion did not settle: %+v removals=%d", st.Connections, p.revoked.Load())
	}
}

func TestCloudConnectionOriginRetiresOnlyTheAbandonedCredential(t *testing.T) {
	var revoked atomic.Int32
	provider, _, account := connectortest.Gateway(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/yobo/connection-attempts/abandoned", "/v1/yobo/connection-attempts/colliding",
			"/v1/yobo/connection-attempts/ambiguous", "/v1/yobo/connection-attempts/old-other-app":
			http.NotFound(w, r)
		case "/v1/yobo/connections":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": "abandoned-cloud", "appId": "gmail", "revision": 1, "subject": "removed@example.test", "status": "active", "originAttemptId": "abandoned"},
				{"id": "from-other-device", "appId": "gmail", "revision": 1, "subject": "other@example.test", "status": "active", "originAttemptId": "other-device-attempt"},
				{"id": "from-other-app", "appId": "126", "revision": 1, "subject": "other@126.com", "status": "active", "originAttemptId": "old-other-app"},
				{"id": "foreign-origin", "appId": "gmail", "revision": 1, "subject": "different@example.test", "status": "active", "originAttemptId": "foreign"},
				{"id": "existing-cloud", "appId": "gmail", "revision": 1, "subject": "existing@example.test", "status": "active", "originAttemptId": "colliding"},
				{"id": "ambiguous-one", "appId": "gmail", "revision": 1, "subject": "one@example.test", "status": "active", "originAttemptId": "ambiguous"},
				{"id": "ambiguous-two", "appId": "gmail", "revision": 1, "subject": "two@example.test", "status": "active", "originAttemptId": "ambiguous"},
				{"id": "legacy-cloud", "appId": "gmail", "revision": 1, "subject": "legacy@example.test", "status": "active"},
			})
		case "/v1/yobo/connections/abandoned-cloud":
			if r.Method != http.MethodDelete {
				t.Errorf("expected a DELETE for the abandoned connection, got %s", r.Method)
			}
			revoked.Add(1)
			_, _ = w.Write([]byte(`{"status":"disconnected"}`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})
	c := linkService(t)
	c.account, c.providers["gmail"] = account, provider
	if err := c.store.Update("fixture", "", "", func(st *state.State) error {
		st.AppInstalls = []connectors.AppInstall{{ID: "gmail", Enabled: true, Revision: 4}}
		st.ConnectorLinks = []connectors.ConnectorLink{
			{ID: "abandoned-local", AppID: "gmail", OwnerID: "alice", ProviderID: "abandoned", Status: "expired", DiscardPending: true},
			{ID: "collision-local", AppID: "gmail", OwnerID: "alice", ProviderID: "colliding", Status: "expired", DiscardPending: true},
			{ID: "ambiguous-local", AppID: "gmail", OwnerID: "alice", ProviderID: "ambiguous", Status: "expired", DiscardPending: true},
			{ID: "foreign-local", AppID: "gmail", OwnerID: "bob", ProviderID: "foreign", Status: "expired", DiscardPending: true},
			{ID: "historical-link", AppID: "gmail", OwnerID: "alice", ProviderID: "old-other-app", Status: "expired", DiscardPending: true},
		}
		st.Connections = []connectors.Connection{{ID: "existing-local", RemoteID: "existing-cloud", AppID: "gmail", OwnerID: "alice",
			Subject: "existing@example.test", Status: "active", Revision: 5, RemoteRevision: 1}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := c.SyncCloudConnections(context.Background()); err != nil {
		t.Fatal(err)
	}
	st, _ := c.store.Snapshot()
	expected := map[string]string{
		"abandoned-cloud": "disconnected", "existing-cloud": "active", "from-other-device": "active",
		"from-other-app": "active", "foreign-origin": "active",
	}
	if len(st.Connections) != len(expected) || revoked.Load() != 1 {
		t.Fatalf("unexpected accounts or removals: %+v, removals=%d", st.Connections, revoked.Load())
	}
	for _, conn := range st.Connections {
		if conn.OwnerID != "alice" || conn.Status != expected[conn.RemoteID] {
			t.Errorf("incorrect connection owner or disposition: %+v", conn)
		}
		if conn.RemoteID == "existing-cloud" && (conn.ID != "existing-local" || conn.Revision != 5 || conn.RevokedLocally) {
			t.Errorf("origin collision changed an established binding: %+v", conn)
		}
	}
	if st.ConnectorLinks[0].DiscardPending || st.ConnectorLinks[0].ProviderID != "" {
		t.Errorf("resolved authorization remained pending: %+v", st.ConnectorLinks[0])
	}
	for _, l := range st.ConnectorLinks[1:] {
		if !l.DiscardPending {
			t.Errorf("unrelated or ambiguous authorization was cleared: %+v", l)
		}
	}
}

func TestConnectorAccountChangeKeepsAbandonedAttemptWithOriginalOwner(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	provider, _, account := connectortest.Gateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/yobo/connection-attempts" {
			t.Errorf("authorization cleanup reached the gateway under the wrong owner: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		close(entered)
		<-release
		_, _ = w.Write([]byte(`{"id":"original-attempt","authorizationUrl":"https://accounts.google.com/consent"}`))
	})
	c := linkService(t)
	c.account, c.providers["gmail"] = account, provider
	begin := make(chan error, 1)
	go func() {
		_, err := c.Begin(context.Background(), "gmail", connectors.ConnectorLinkInput{Read: true})
		begin <- err
	}()
	held := true
	defer func() {
		if held {
			close(release)
			<-begin
		}
	}()
	awaitConnectorLink(t, entered)
	account.SetUser("bob")
	close(release)
	held = false
	if err := <-begin; err == nil {
		t.Fatal("authorization unexpectedly attached to the new owner")
	}
	st, _ := c.store.Snapshot()
	if len(st.ConnectorLinks) != 1 || st.ConnectorLinks[0].OwnerID != "alice" ||
		st.ConnectorLinks[0].ProviderID != "original-attempt" || !st.ConnectorLinks[0].DiscardPending ||
		st.ConnectorLinks[0].Status != "expired" || st.Install("gmail").Enabled {
		t.Fatalf("original owner's authorization did not remain available for cleanup: %+v", st.ConnectorLinks)
	}
}

func awaitConnectorLink(t *testing.T, entered <-chan struct{}) {
	t.Helper()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("provider call did not start")
	}
}

func removeAndReinstall(t *testing.T, store *state.Store, c *Service, ctx context.Context) {
	t.Helper()
	result := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		result <- c.Install(ctx, "gmail", false)
	}()
	t.Cleanup(func() { <-done })
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("local removal waited for a cloud request")
	}
	st, _ := store.Snapshot()
	if st.Install("gmail").Enabled {
		t.Fatal("local removal did not disable the app")
	}
	if err := c.Install(ctx, "gmail", true); err != nil {
		t.Fatal(err)
	}
}
