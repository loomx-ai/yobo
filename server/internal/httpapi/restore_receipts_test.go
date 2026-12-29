package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"yobo/server/internal/app/connections"
	"yobo/server/internal/connectors"
	"yobo/server/internal/connectors/connectortest"
	"yobo/server/internal/secrets"
	"yobo/server/internal/secrets/secretstest"
	"yobo/server/internal/state"
)

func TestRestoredConnectorCanCheckReceiptMissingFromBackup(t *testing.T) {
	const (
		intentID = "approved-before-backup"
		closedID = "closed-review"
	)
	var writes, reads atomic.Int32
	lookupStarted, resumeLookup := make(chan struct{}), make(chan struct{})
	provider, conn, account := connectortest.Gateway(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/yobo/executions":
			writes.Add(1)
			http.Error(w, "response lost after the provider accepted the operation", http.StatusServiceUnavailable)
		case "/v1/yobo/recovery/executions":
			var request struct{ IntentID string }
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || (request.IntentID != intentID && request.IntentID != closedID) {
				t.Errorf("invalid receipt lookup: %+v, %v", request, err)
				http.NotFound(w, r)
				return
			}
			if request.IntentID == closedID {
				reads.Add(1)
				_, _ = w.Write([]byte(`{"intentId":"closed-review","state":"succeeded","receipt":{"providerId":"confirmed-later"}}`))
				return
			}
			switch reads.Add(1) {
			case 1:
				_, _ = w.Write([]byte(`{"intentId":"approved-before-backup","state":"unknown"}`))
				return
			case 2:
				http.NotFound(w, r)
				return
			case 3:
				close(lookupStarted)
				select {
				case <-resumeLookup:
				case <-r.Context().Done():
					return
				}
			}
			_, _ = w.Write([]byte(`{"intentId":"approved-before-backup","state":"succeeded","receipt":{"id":"cloud-id","workItemId":"cloud-work","connectionId":"cloud-connection","providerId":"mail-after-backup","summary":"SMTP accepted the message"}}`))
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	dir := t.TempDir()
	open := func() *state.Store {
		t.Helper()
		store, err := state.Open(dir, func() state.State { return state.State{} }, func(st *state.State) error { connections.Recover(st); return nil })
		if err != nil {
			t.Fatal(err)
		}
		return store
	}
	store := open()
	if err := store.Update("fixture.approved", "", "", func(st *state.State) error {
		st.Connections = []connectors.Connection{conn}
		st.ConnectorIntents = []connectors.ConnectorIntent{
			{ID: intentID, ConnectionID: conn.ID, Status: "approved", WorkItemID: "original-work", OriginRunID: "original-run"},
			{ID: closedID, ConnectionID: conn.ID, Status: "dispatching", WorkItemID: "other-work", OriginRunID: "other-run"},
		}
		return nil
	}); err != nil {
		_ = store.Close()
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "backup.sqlite")
	db, err := sql.Open("sqlite", filepath.Join(dir, "yobo.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	_, backupErr := db.Exec("VACUUM INTO ?", backup)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if backupErr != nil {
		t.Fatal(backupErr)
	}
	if _, err := provider.Execute(t.Context(), conn, "mail_send_message", connectors.ConnectorPayload{}, intentID); err == nil {
		t.Fatal("expected the write response to be lost")
	}
	if err := state.RestoreDatabase(dir, backup); err != nil {
		t.Fatal(err)
	}
	store = open()
	defer store.Close()
	service := connections.New(context.Background(), store, &secrets.Vault{Store: secretstest.NewStore()}, connections.Config{
		Account: account, Providers: map[string]connections.Provider{"gmail": provider},
	})
	before, _ := store.Snapshot()
	if !store.SyncRecoveryPending() || before.ConnectorIntents[0].Status != "unknown" || len(before.ConnectorReceipts) != 0 {
		t.Fatalf("restored action was not quarantined as expected: %+v", before.ConnectorIntents)
	}
	api := New(context.Background(), store, nil, nil, nil, service, nil)
	handler := api.Handler("local-token", "localhost:45100", "", "")
	post := func(id, action string, body []byte) *httptest.ResponseRecorder {
		request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://localhost:45100/v1/connector-intents/"+id+"/"+action, bytes.NewReader(body))
		request.Header.Set("Authorization", "Bearer local-token")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	check := func() *httptest.ResponseRecorder { return post(intentID, "receipt/check", nil) }
	assertUnresolved := func(response *httptest.ResponseRecorder) {
		t.Helper()
		current, _ := store.Snapshot()
		if response.Code != http.StatusBadRequest || len(current.ConnectorReceipts) != 0 ||
			current.ConnectorIntents[0].ReceiptID != "" || current.ConnectorIntents[0].Status != "unknown" {
			t.Fatalf("unresolved check changed the intent: %d %s, %+v", response.Code, response.Body, current.ConnectorIntents)
		}
	}
	assertUnresolved(check()) // The provider has no confirmed result.
	assertUnresolved(check()) // The provider has no record.

	finished := make(chan *httptest.ResponseRecorder, 1)
	go func() { finished <- check() }()
	select {
	case <-lookupStarted:
	case response := <-finished:
		t.Fatalf("receipt check returned before querying provider: %d %s", response.Code, response.Body)
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	changeErr := store.Update("fixture.restore_again", "", "", func(st *state.State) error {
		st.BeginSyncRecovery("replacement-recovery")
		return nil
	})
	close(resumeLookup)
	assertUnresolved(<-finished)
	if changeErr != nil {
		t.Fatal(changeErr)
	}

	closeReview := func(id string) *httptest.ResponseRecorder {
		body, err := json.Marshal(map[string]string{"reviewId": id})
		if err != nil {
			t.Fatal(err)
		}
		return post(closedID, "recovery-review/close", body)
	}
	for _, id := range []string{"", before.Sync.RecoveryID} {
		if response := closeReview(id); response.Code != http.StatusBadRequest {
			t.Fatalf("stale review closed: %d %s", response.Code, response.Body)
		}
	}
	for range 2 {
		if response := closeReview("replacement-recovery"); response.Code != http.StatusOK {
			t.Fatalf("close review: %d %s", response.Code, response.Body)
		}
	}
	closed, _ := store.Snapshot()
	if intent := closed.Intent(closedID); !intent.RecoveryReviewClosed || intent.Status != "unknown" || intent.ReceiptID != "" {
		t.Fatalf("closing the review changed the outcome: %+v", intent)
	}

	// The host can reconcile the original operation with no connected client.
	service.ReconcileRestoredReceipts(t.Context())
	settled, _ := store.Snapshot()
	if len(settled.ConnectorReceipts) != 1 {
		t.Fatalf("host recovery did not reconcile the original receipt: %+v", settled.ConnectorIntents)
	}
	result := settled.ConnectorReceipts[0]
	if result.ProviderID != "mail-after-backup" || result.Status != "succeeded" ||
		result.ID == "" || result.ID == "cloud-id" || result.IntentID != intentID ||
		result.WorkItemID != "original-work" || result.ConnectionID != conn.ID {
		t.Fatalf("failed to recover the provider receipt against the original intent: %+v", result)
	}
	if response := check(); response.Code != http.StatusBadRequest {
		t.Fatalf("repeated check: %d %s", response.Code, response.Body)
	}
	service.ReconcileRestoredReceipts(t.Context())
	after, _ := store.Snapshot()
	if len(after.ConnectorReceipts) != 1 || after.ConnectorReceipts[0] != result ||
		after.ConnectorIntents[0].ReceiptID != result.ID || after.ConnectorIntents[0].Status != "succeeded" ||
		len(after.Deliveries) != len(before.Deliveries) || writes.Load() != 1 || reads.Load() != 4 {
		t.Fatalf("expected one reconciled receipt, no new delivery, and no new write: %+v, writes=%d, reads=%d", after.ConnectorReceipts, writes.Load(), reads.Load())
	}
	if response := post(closedID, "receipt/check", nil); response.Code != http.StatusOK {
		t.Fatalf("explicit receipt lookup after closing the review: %d %s", response.Code, response.Body)
	}
	verified, _ := store.Snapshot()
	if intent := verified.Intent(closedID); intent.Status != "succeeded" || intent.ReceiptID == "" || reads.Load() != 5 || writes.Load() != 1 {
		t.Fatalf("later evidence did not settle the outcome without writing: %+v, writes=%d, reads=%d", intent, writes.Load(), reads.Load())
	}
}
