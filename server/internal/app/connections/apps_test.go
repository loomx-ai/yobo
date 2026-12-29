package connections

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"yobo/server/internal/connectors"
	"yobo/server/internal/connectors/catalog"
	"yobo/server/internal/connectors/connectortest"
)

func TestConnectorSetupIsBundledAndRejectsUnsupportedCredentials(t *testing.T) {
	c := linkService(t)
	provider, _, account := connectortest.Gateway(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("setup and rejected requests must not reach the hosted provider: %s", r.URL.Path)
	})
	c.account = account
	c.providers["gmail"] = provider
	setup, err := catalog.Setup("github")
	if err != nil || len(setup.Methods) != 2 || len(setup.Methods[0].Fields) != 0 ||
		!slices.Contains(setup.Methods[0].Actions, "call.github.create_issue") ||
		slices.Contains(setup.Methods[0].Actions, "call.github.delete_repository") ||
		len(setup.Methods[1].Fields) != 1 || !setup.Methods[1].Fields[0].Secret {
		t.Fatalf("unexpected setup: %+v, %v", setup, err)
	}
	for _, input := range []connectors.ConnectorLinkInput{
		{AuthType: "oauth2", Credentials: map[string]string{"clientId": "fixture"}},
		{AuthType: "custom_credential", Credentials: map[string]string{"privateKey": "fixture"}},
	} {
		if _, err := c.Begin(context.Background(), "github", input); err == nil {
			t.Fatal("unsupported GitHub credentials or actions were accepted")
		}
	}
}

func TestHostedAttemptCompletionWinsOverCancelAndSyncImportsOnce(t *testing.T) {
	var account *connectortest.Account
	provider, _, account := connectortest.Gateway(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/yobo/connection-attempts" && r.Method == http.MethodPost:
			_, _ = w.Write([]byte(`{"id":"remote-attempt","authorizationUrl":"https://accounts.google.com/consent"}`))
		case r.URL.Path == "/v1/yobo/connection-attempts/remote-attempt" && r.Method == http.MethodDelete:
			_, _ = w.Write([]byte(`{"status":"connected"}`))
		case r.URL.Path == "/v1/yobo/connection-attempts/remote-attempt" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"status":"connected","connection":{"id":"remote","appId":"gmail","revision":1,"subject":"me@example.test","canRead":true,"status":"active"}}`))
		case r.URL.Path == "/v1/yobo/connections" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`[{"id":"remote","appId":"gmail","revision":1,"subject":"me@example.test","canRead":true,"status":"active"}]`))
		default:
			t.Errorf("unexpected connector operation: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})
	c := linkService(t)
	c.account, c.providers["gmail"] = account, provider
	ctx := context.Background()
	attempt, err := c.Begin(ctx, "gmail", connectors.ConnectorLinkInput{Read: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.LinkAuthorization(attempt.ID); err != nil {
		t.Fatal(err)
	}
	if err = c.CancelLink(ctx, attempt.ID); err == nil {
		t.Fatal("completed attempt was reported canceled")
	}
	if err = c.SyncCloudConnections(ctx); err != nil {
		t.Fatal(err)
	}
	st, _ := c.store.Snapshot()
	if len(st.Connections) != 1 || st.Connections[0].ID != attempt.ID || st.ConnectorLinks[0].Status != "connected" {
		t.Fatalf("completed attempt was lost or double imported: %+v, %+v", st.Connections, st.ConnectorLinks)
	}
}
