package devicesync

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"yobo/server/internal/engine"
	"yobo/server/internal/state"
)

func TestMigrationPublishReplayRequiresSameOfferDecisionAndGrant(t *testing.T) {
	a, b := newFixture(t), newFixture(t)
	var lost atomic.Bool
	pairMigrationDevices(t, a, b, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sync/v1/migration-transfer/publish" && !lost.Swap(true) {
			if out := call(b.remote, r); out.Code != 200 {
				t.Errorf("first publish failed: %d", out.Code)
			}
			writeError(w, 502, "connection_failed")
			return
		}
		b.remote.ServeHTTP(w, r)
	}))
	id := state.ID()
	wantStatus(t, call(a.local, httptest.NewRequest("POST", "/v1/device-sync/migration-requests/"+id,
		jsonRequest(t, migrationRequest{Bot: "bot", Target: b.environment}))), 200)
	a.host.MigrationCoordinator().Advance(t.Context())
	assertMigrationPhase(t, a, id, "decided")
	assertMigrationPhase(t, b, id, "published")
	source, _ := a.store.ReadOnly()
	m := source.Sync.Migrations[id]
	peer, _, err := a.host.connectMigrationPeer(t.Context(), b.environment, &source)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.client.CloseIdleConnections()
	send := func(m state.Migration) (migrationReply, error) {
		return peer.send(t.Context(), "publish", migrationTransfer{Migration: m})
	}
	_, cursor := b.store.ReadOnly()
	for _, change := range []func(*state.Migration){
		func(m *state.Migration) { m.Size++ },
		func(m *state.Migration) { m.Prepared += "other" },
		func(m *state.Migration) { m.Decision += "other" },
	} {
		changed := m
		change(&changed)
		var failure *migrationRemoteError
		if _, err := send(changed); !errors.As(err, &failure) || failure.status != 409 {
			t.Fatalf("changed migration replay was not rejected: %v", err)
		}
	}
	if out, err := send(m); err != nil || out.Phase != "published" || out.Prepared != m.Prepared {
		t.Fatalf("valid replay did not return the receipt: %+v, %v", out, err)
	}
	target, after := b.store.ReadOnly()
	if cursor != after || !source.MigrationLocked(m.Source.Bot) || target.MigrationLocked(m.Target.Bot) {
		t.Fatal("replay changed the target or ownership")
	}
	wantStatus(t, groupLocal(t, b, "DELETE", "/members/"+a.environment, nil), 200)
	var failure *migrationRemoteError
	if _, err := send(m); !errors.As(err, &failure) || failure.status != 403 && failure.status != 401 {
		t.Fatalf("revoked sender obtained the receipt: %v", err)
	}
}

type migrationRuntimeHook struct {
	Execution
	beforeLookup func()
}

func (h migrationRuntimeHook) RuntimeInfos() []engine.RuntimeInfo {
	h.beforeLookup()
	return h.Execution.RuntimeInfos()
}

func TestMigrationPublishRechecksPreparedStateAfterRuntimeLookup(t *testing.T) {
	a, b := newFixture(t), newFixture(t)
	pairMigrationDevices(t, a, b, b.remote)
	id := state.ID()
	wantStatus(t, call(a.local, httptest.NewRequest("POST", "/v1/device-sync/migration-requests/"+id,
		jsonRequest(t, migrationRequest{Bot: "bot", Target: b.environment}))), 200)
	b.host.exec = migrationRuntimeHook{Execution: b.host.exec, beforeLookup: func() {
		if err := b.store.Update("test.invalidate_preparation", "", "", func(st *state.State) error {
			if prior := st.Sync.Migrations[id]; prior.Phase == "prepared" {
				prior.Phase = "aborted"
				st.SaveMigration(prior)
			}
			return nil
		}); err != nil {
			t.Error(err)
		}
	}}
	a.host.MigrationCoordinator().Advance(t.Context())
	assertMigrationPhase(t, b, id, "aborted")
	assertMigrationPhase(t, a, id, "decided")
	st, _ := b.store.ReadOnly()
	if st.Bot(st.Sync.Migrations[id].Target.Bot) != nil {
		t.Fatal("aborted preparation became writable")
	}
}
