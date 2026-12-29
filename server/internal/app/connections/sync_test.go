package connections

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"yobo/server/internal/connectors"
	"yobo/server/internal/connectors/connectortest"
	"yobo/server/internal/state"
)

func TestHostedSyncRemovesGitHubWritesAndExpiresTheirApprovals(t *testing.T) {
	const read = "read.github.get_repository"
	const write = "call.github.create_issue"
	_, _, account := connectortest.Gateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/yobo/connections" {
			t.Error(r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode([]connectors.Connection{{
			ID: "remote", AppID: "github", Subject: "octocat", Status: "active", Revision: 3,
			Actions: []string{read}, CanRead: true,
		}})
	})
	c := linkService(t)
	c.account = account
	if err := c.store.Update("fixture", "", "", func(st *state.State) error {
		st.Connections = []connectors.Connection{{ID: "account-a", Status: "active", Revision: 1, CanRead: true, CanSend: true}}
		conn := st.Connection("account-a")
		conn.AppID, conn.OwnerID, conn.RemoteID, conn.RemoteRevision = "github", "alice", "remote", 3
		conn.Actions = []string{read, write}
		st.ConnectorIntents = append(st.ConnectorIntents, connectors.ConnectorIntent{
			ID: state.ID(), ConnectionID: conn.ID, Status: "approved", SealedPayload: "old",
		})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := c.SyncCloudConnections(context.Background()); err != nil {
		t.Fatal(err)
	}
	st, _ := c.store.Snapshot()
	conn := st.Connection("account-a")
	if conn.CanSend || !conn.CanRead || conn.Revision != 2 || !connectors.Allows(*conn, read) || connectors.Allows(*conn, write) {
		t.Fatalf("stale permissions after sync: %+v", conn)
	}
	if intent := st.ConnectorIntents[0]; intent.Status != "expired" || intent.SealedPayload != "" {
		t.Fatalf("stale approval after sync: %+v", intent)
	}
}
