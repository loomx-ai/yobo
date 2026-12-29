package execution

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"yobo/server/internal/connectors/connectortest"

	"yobo/server/internal/connectors"
)

func TestHostedSyncCannotReviveLocallyRevokedAccount(t *testing.T) {
	provider, _, account := connectortest.Gateway(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodDelete:
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"status":"revocation_pending"}`))
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode([]connectors.Connection{{ID: "remote", AppID: "gmail", Subject: "work@example.org",
				Status: "active", Revision: 3, CanRead: true}})
		}
	})
	a, r, backend := connectorFixtureWithAccount(t, account)
	backend.providers["gmail"] = provider
	if err := a.store.Update("fixture", "", "", func(st *State) error {
		conn := st.Connection("account-a")
		conn.OwnerID, conn.RemoteID = "alice", "remote"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.connectors.Disconnect("account-a"); err == nil {
		t.Fatal("upstream revocation failure must stay visible")
	}
	ctx := context.Background()
	if err := a.connectors.SyncCloudConnections(ctx); err != nil {
		t.Fatal(err)
	}
	st, _ := a.store.Snapshot()
	if conn := st.Connection("account-a"); conn.Status != "revocation_pending" || !conn.RevokedLocally {
		t.Fatal("sync revived a revoked account", conn)
	}
	if _, err := a.connectors.Call(ctx, r, "app_gmail_read_message", json.RawMessage(`{"resource":"INBOX","messageId":"x"}`)); err == nil {
		t.Fatal("disconnected account allowed a read")
	}
}
