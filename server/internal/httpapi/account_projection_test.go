package httpapi

import (
	"encoding/json"
	"strings"
	"testing"

	"yobo/server/internal/connectors"
	"yobo/server/internal/state"
)

func TestLoomxProjectionHidesRemoteIdentityAndOtherUserReceipts(t *testing.T) {
	st := state.State{LocalState: connectors.LocalState{Connections: []connectors.Connection{{ID: "a", OwnerID: "alice", RemoteID: "upstream-a", RemoteRevision: 2}, {ID: "b", OwnerID: "bob", RemoteID: "upstream-b"}}, ConnectorReceipts: []connectors.ConnectorReceipt{{ID: "receipt-a", ConnectionID: "a", Summary: "ALICE_PRIVATE"}, {ID: "receipt-b", ConnectionID: "b"}}}}
	st.KeepOwner("bob")
	raw, _ := json.Marshal(ProjectState(st))
	for _, secret := range []string{"upstream-a", "upstream-b", "ownerId", "remoteId", "ALICE_PRIVATE"} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("projection exposed", secret)
		}
	}
	if len(st.ConnectorReceipts) != 1 || st.ConnectorReceipts[0].ID != "receipt-b" {
		t.Fatal("wrong user receipt projection")
	}
}

func TestConnectorApprovalAuditStaysInHostStorage(t *testing.T) {
	actor := connectors.ApprovalActor{Subject: "audit-subject", DeviceID: "audit-device"}
	st := state.State{LocalState: connectors.LocalState{ConnectorIntents: []connectors.ConnectorIntent{{ID: "test-intent", ApprovedBy: actor}}}}
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	var persisted state.State
	if err := json.Unmarshal(raw, &persisted); err != nil || persisted.Intent("test-intent").ApprovedBy != actor {
		t.Fatal("approval actor was not persisted", err)
	}
	projected, err := json.Marshal(ProjectState(st))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(projected), "approvedBy") || strings.Contains(string(projected), actor.Subject) || strings.Contains(string(projected), actor.DeviceID) {
		t.Fatal("projection exposed the approval audit")
	}
}
