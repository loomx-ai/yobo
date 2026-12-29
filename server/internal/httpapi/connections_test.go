package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"yobo/server/internal/app/connections"
	"yobo/server/internal/connectors"
	"yobo/server/internal/connectors/catalog"
	"yobo/server/internal/connectors/connectortest"
	"yobo/server/internal/secrets"
	"yobo/server/internal/secrets/secretstest"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
)

func connectorAPI(t *testing.T, account connections.Account, provider connections.Provider) *API {
	t.Helper()
	store, err := state.Open(t.TempDir(), func() state.State { return state.State{} }, func(st *state.State) error { connections.Recover(st); return nil })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()
	service := connections.New(ctx, store, &secrets.Vault{Store: secretstest.NewStore()}, connections.Config{Account: account, Providers: map[string]connections.Provider{"gmail": provider, "163": provider}})
	return New(ctx, store, nil, nil, nil, service, nil)
}
func TestConnectorCatalogWorksWithoutTheGateway(t *testing.T) {
	provider, _, account := connectortest.Gateway(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("listing bundled apps must not contact the gateway: %s", r.URL.Path)
		http.Error(w, "temporarily offline", http.StatusServiceUnavailable)
	})
	a := connectorAPI(t, account, provider)
	handler := a.Handler("user-session", "127.0.0.1:45100", "", "")
	load := func() map[string]map[string]any {
		t.Helper()
		req := httptest.NewRequest("GET", "http://127.0.0.1:45100/v1/connector-apps", nil)
		req.Header.Set("Authorization", "Bearer user-session")
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, req)
		var apps []map[string]any
		if out.Code != http.StatusOK || json.Unmarshal(out.Body.Bytes(), &apps) != nil {
			t.Fatalf("catalog returned %d: %s", out.Code, out.Body)
		}
		byID := map[string]map[string]any{}
		for _, app := range apps {
			id := app["id"].(string)
			if byID[id] != nil {
				t.Fatalf("duplicate catalog entry for %s", id)
			}
			byID[id] = app
		}
		return byID
	}
	apps := load()
	for id, app := range apps {
		summary, _ := app["summary"].(map[string]any)
		for _, locale := range []string{"en", "zh-CN", "zh-TW"} {
			if text, _ := summary[locale].(string); strings.TrimSpace(text) == "" {
				t.Errorf("%s: catalog response is missing its %s summary", id, locale)
			}
		}
	}
	if slack := apps["slack"]; slack["catalogDriven"] != true {
		t.Fatalf("Slack should be discoverable in the desktop catalog: %v", slack)
	}
	if site := apps["slack"]["homepageUrl"]; site != "https://slack.com" {
		t.Fatalf("catalog lost the provider website: %v", site)
	}
	if apps["github"] == nil || apps["gmail"] == nil {
		t.Fatal("GitHub and Gmail should be listed with the gateway offline")
	}
	req := httptest.NewRequest("GET", "http://127.0.0.1:45100/v1/connector-apps/youtube/setup", nil)
	req.Header.Set("Authorization", "Bearer user-session")
	out := httptest.NewRecorder()
	handler.ServeHTTP(out, req)
	var youtube connectors.ConnectorSetup
	if out.Code != http.StatusOK || json.Unmarshal(out.Body.Bytes(), &youtube) != nil ||
		youtube.Summary["zh-CN"] == "" || youtube.Overview["en"] == "" ||
		youtube.Tools["read.youtube.search"]["zh-CN"] == "" || youtube.Tools["call.youtube.create_playlist"]["en"] == "" ||
		len(youtube.Methods) != 0 {
		t.Fatalf("expected localized YouTube reference tools without a connection method: %d %s", out.Code, out.Body.String())
	}
	if summary, _ := apps["youtube"]["summary"].(map[string]any); summary["zh-CN"] != youtube.Summary["zh-CN"] {
		t.Fatal("the catalog card and details should use the same summary")
	}
	apify, err := catalog.Setup("apify")
	if err != nil || !slices.Contains(apify.Categories, "Developer Tools") || !slices.Contains(apify.Categories, "Data") ||
		len(apify.Methods) != 1 || apify.Methods[0].Type != "api_key" || len(apify.Methods[0].Actions) != 5 ||
		!slices.Contains(apify.Methods[0].Actions, "call.apify.run_actor") {
		t.Fatalf("missing local Apify detail metadata: %+v (%v)", apify, err)
	}
	if got, ok := apps["apify"]["categories"].([]any); !ok || len(got) != 2 || got[0] != apify.Categories[0] || got[1] != apify.Categories[1] {
		t.Fatalf("catalog should list the same OpenConnector categories as the app details: %v", got)
	}
	if apps["126"] != nil || apps["163"] != nil || apps["netease_mail"] == nil {
		t.Fatal("NetEase must use one catalog entry")
	}
	if err := a.store.Update("legacy account", "", "", func(st *state.State) error {
		st.Connections = append(st.Connections, connectors.Connection{ID: "legacy-126", AppID: "126", Status: "active"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if legacy := load(); legacy["126"] == nil || legacy["163"] != nil {
		t.Fatal("historical NetEase accounts must remain manageable")
	}
	account.SetUser("")
	if github := load()["github"]; github["name"] != "GitHub" || github["unavailableReason"] != nil || github["available"] != nil {
		t.Fatalf("the directory should not predict availability for a signed-out account: %v", github)
	}
}

func TestHostedReceiptCheckUsesOriginalAccountAndDoesNotResend(t *testing.T) {
	const intent = "unique-persisted-intent"
	var writes, checks atomic.Int32
	var account *connectortest.Account
	provider, conn, account := connectortest.Gateway(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/yobo/executions":
			writes.Add(1)
			http.Error(w, "result lost after commit", http.StatusServiceUnavailable)
		case "/v1/yobo/recovery/executions":
			var input struct{ IntentID string }
			if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&input) != nil || input.IntentID != intent {
				t.Errorf("unexpected recovery request: %v", input)
			}
			switch checks.Add(1) {
			case 1:
				_, _ = w.Write([]byte(`{"intentId":"unique-persisted-intent","state":"unknown","receipt":null}`))
				return
			case 2:
				account.SetUser("bob")
			}
			_, _ = w.Write([]byte(`{"intentId":"unique-persisted-intent","state":"succeeded","receipt":{"providerId":"mail-id","summary":"SMTP accepted the message; delivery is unconfirmed"}}`))
		default:
			t.Errorf("unexpected network call %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	if _, err := provider.Execute(context.Background(), conn, "mail_send_message", connectors.ConnectorPayload{}, intent); err == nil {
		t.Fatal("fixture did not lose write response")
	}
	a := connectorAPI(t, account, provider)
	if err := a.store.Update("fixture", "", "", func(st *state.State) error {
		st.Connections = []connectors.Connection{conn}
		st.ConnectorIntents = []connectors.ConnectorIntent{{ID: intent, ConnectionID: conn.ID, ReceiptID: "receipt", Status: "unknown", WorkItemID: "work"}}
		st.ConnectorReceipts = []connectors.ConnectorReceipt{{ID: "receipt", IntentID: intent, ConnectionID: conn.ID, Status: "unknown", WorkItemID: "work"}}
		st.WorkItems = []work.WorkItem{{ID: "work", Status: "interrupted"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	mux := a.Handler("token", "localhost:45100", "", "")
	check := func(code int) {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "http://localhost:45100/v1/connector-intents/"+intent+"/receipt/check", nil)
		req.Header.Set("Authorization", "Bearer token")
		mux.ServeHTTP(w, req)
		if w.Code != code {
			t.Fatalf("check result: %d %s", w.Code, w.Body.String())
		}
	}
	check(400) // Remote result unknown.
	check(400) // Account changed during network read.
	check(400) // Different account cannot query at all.
	st, _ := a.store.Snapshot()
	if checks.Load() != 2 || st.ConnectorReceipts[0].Status != "unknown" {
		t.Fatalf("unknown or account switch changed the receipt: %+v, checks=%d", st.ConnectorReceipts, checks.Load())
	}
	account.SetUser("alice")
	check(200)
	st, _ = a.store.Snapshot()
	if writes.Load() != 1 || checks.Load() != 3 || st.ConnectorIntents[0].Status != "succeeded" ||
		len(st.ConnectorReceipts) != 1 || st.ConnectorReceipts[0].ProviderID != "mail-id" ||
		!strings.Contains(st.ConnectorReceipts[0].Summary, "delivery is unconfirmed") || st.WorkItems[0].Status != "interrupted" {
		t.Fatalf("recovery did not update only the receipt: %+v, %+v, writes=%d", st.ConnectorIntents, st.ConnectorReceipts, writes.Load())
	}
}
