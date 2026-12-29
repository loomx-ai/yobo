package connections

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
	"yobo/server/internal/connectors"
	"yobo/server/internal/connectors/connectortest"
	"yobo/server/internal/state"
)

func TestHostedRevocationSurvivesRestartAndAccountSwitch(t *testing.T) {
	dir := t.TempDir()
	store, err := openLinkStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = store.Close() })
	var deletes atomic.Int32
	provider, _, account := connectortest.Gateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer PRIVATE_ACCESS" {
			t.Error("revocation used the wrong account credential")
		}
		if deletes.Load() == 0 {
			st, _ := store.Snapshot()
			if conn := st.Connection("account-a"); conn.Status != "revocation_pending" || !conn.RevokedLocally {
				t.Error("revocation was not pending before network I/O", conn)
			}
			if len(st.ConnectionGrants[0].Actions) != 0 {
				t.Error("local grants were still enabled when revoking")
			}
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/yobo/connections":
			if deletes.Load() == 0 {
				_, _ = w.Write([]byte(`[{"id":"remote","appId":"gmail","status":"active"}]`))
			} else {
				_, _ = w.Write([]byte(`[{"id":"remote","appId":"gmail","status":"disconnected"},{"id":"older","appId":"gmail","status":"disconnected","subject":"older@example.org","revision":3}]`))
			}
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/yobo/connections/remote":
			deletes.Add(1)
			w.WriteHeader(http.StatusBadGateway)
		default:
			t.Errorf("unexpected revocation request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})
	newService := func() *Service {
		c := newLinkService(context.Background(), store)
		c.account = account
		c.providers["gmail"] = provider
		return c
	}
	c := newService()
	if err := store.Update("fixture", "", "", func(st *state.State) error {
		st.Connections = []connectors.Connection{
			{ID: "account-a", AppID: "gmail", OwnerID: "alice", RemoteID: "remote", Status: "active", Revision: 1},
			{ID: "old-tombstone", AppID: "gmail", OwnerID: "alice", RemoteID: "older", Status: "disconnected", RevokedLocally: true, Revision: 3},
		}
		st.ConnectionGrants = []connectors.ConnectionGrant{{ID: "grant-a", ConnectionID: "account-a", Actions: []string{"mail_read_message"}, Revision: 1}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := c.Disconnect("account-a"); err == nil {
		t.Fatal("ambiguous DELETE was reported as confirmed")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = openLinkStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	c = newService()
	switchOwner := func(owner string) {
		t.Helper()
		if err := account.SwitchUser(owner, c.accountChanged); err != nil {
			t.Fatal(err)
		}
	}
	switchOwner("bob")
	if err := c.Disconnect("account-a"); err == nil {
		t.Fatal("another account was able to revoke the connection")
	}
	st, _ := store.Snapshot()
	if got := st.Connection("account-a"); got.Status != "revocation_pending" {
		t.Fatal("restart or account switch lost pending revocation", got)
	}
	if got := st.Connection("old-tombstone"); got.Status != "revocation_pending" {
		t.Fatal("startup assumed the old tombstone proved remote revocation", got)
	}
	switchOwner("alice")
	for range 2 {
		if err := c.Disconnect("account-a"); err != nil {
			t.Fatal(err)
		}
	}
	st, _ = store.Snapshot()
	if got := st.Connection("account-a"); got.Status != "disconnected" || deletes.Load() != 1 {
		t.Fatal("verified revocation was not settled without another DELETE", got, deletes.Load())
	}
	if err := c.SyncCloudConnections(context.Background()); err != nil {
		t.Fatal(err)
	}
	st, _ = store.Snapshot()
	if got := st.Connection("old-tombstone"); got.Status != "disconnected" || deletes.Load() != 1 {
		t.Fatal("sync did not reconcile a previously revoked cloud connection", got, deletes.Load())
	}
}

func TestHostedRevocationStopsWhenAccountChangesBeforeDelete(t *testing.T) {
	var account *connectortest.Account
	provider, conn, account := connectortest.Gateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/yobo/connections" {
			t.Errorf("revocation continued after the owner changed: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		account.SetUser("bob")
		_, _ = w.Write([]byte(`[{"id":"remote","appId":"163","status":"active"}]`))
	})
	if err := provider.Revoke(context.Background(), conn); err == nil {
		t.Fatal("account change was reported as confirmed revocation")
	}
}

type blockedConnectorRemoval struct {
	linkProvider
	revoking, finishRevoke, canceling, finishCancel chan struct{}
}

func (p *blockedConnectorRemoval) Revoke(ctx context.Context, _ connectors.Connection) error {
	close(p.revoking)
	select {
	case <-p.finishRevoke:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *blockedConnectorRemoval) CancelAttempt(ctx context.Context, _ connectors.ConnectorLink) error {
	close(p.canceling)
	select {
	case <-p.finishCancel:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestRemovingConnectorDoesNotBlockOtherAppAuthorization(t *testing.T) {
	c := linkService(t)
	if err := c.store.Update("fixture", "", "", func(st *state.State) error {
		st.SetInstalled("gmail", true)
		st.Connections = []connectors.Connection{{ID: "account-a", AppID: "gmail", Status: "active", Revision: 1}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	p := &blockedConnectorRemoval{revoking: make(chan struct{}), finishRevoke: make(chan struct{}), canceling: make(chan struct{}), finishCancel: make(chan struct{})}
	c.providers["gmail"], c.providers["163"] = p, &linkProvider{}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	old, err := c.Begin(ctx, "gmail", connectors.ConnectorLinkInput{Read: true})
	if err != nil {
		t.Fatal(err)
	}
	removed := make(chan error, 1)
	go func() { removed <- c.Install(ctx, "gmail", false) }()
	t.Cleanup(func() {
		for _, ch := range []chan struct{}{p.finishRevoke, p.finishCancel} {
			select {
			case <-ch:
			default:
				close(ch)
			}
		}
		select {
		case <-removed:
		case <-time.After(time.Second):
		}
	})
	await := func(ch chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-ctx.Done():
			t.Fatal("removal did not reach blocked fixture")
		}
	}
	beginOther := func() {
		t.Helper()
		done := make(chan error, 1)
		go func() {
			_, err := c.Begin(ctx, "163", connectors.ConnectorLinkInput{Read: true})
			done <- err
		}()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("another app's authorization was blocked by removal")
		}
	}
	await(p.revoking)
	beginOther()
	status, err := c.Check(ctx, old.ID)
	if err != nil || status.Status != "expired" {
		t.Fatal("removed app's in-flight authorization remained active", status, err)
	}
	close(p.finishRevoke)
	await(p.canceling)
	beginOther()
	close(p.finishCancel)
	if err := <-removed; err != nil {
		t.Fatal(err)
	}
	close(removed)
}
