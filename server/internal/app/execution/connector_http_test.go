package execution

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestConnectorUserRoutesRequireSessionAndOrigin(t *testing.T) {
	a, r, _ := connectorFixture(t)
	in, _ := prepareMail(t, a, r)
	handler := a.Handler("user-session", "127.0.0.1:45100", "", "")
	request := func(method, path, token, origin string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://127.0.0.1:45100"+path, strings.NewReader(`{}`))
		req.Host = "127.0.0.1:45100"
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, req)
		return out
	}
	for _, path := range []string{"/v1/connector-apps", "/v1/connector-intents/" + in.ID + "/preview", "/v1/connections/account-a/resources"} {
		if response := request("GET", path, "", ""); response.Code != http.StatusUnauthorized || strings.Contains(response.Body.String(), "PRIVATE_FROZEN_BODY") {
			t.Fatal("private connector endpoint exposed", response.Code, response.Body)
		}
	}
	if response := request("POST", "/v1/connector-apps/github/install", "user-session", "https://untrusted.example"); response.Code != http.StatusForbidden {
		t.Fatal("foreign origin accepted", response.Code)
	}
	if response := request("GET", "/v1/connector-intents/"+in.ID+"/preview", "user-session", ""); response.Code != 200 || !strings.Contains(response.Body.String(), "PRIVATE_FROZEN_BODY") {
		t.Fatal("private preview unavailable", response.Code, response.Body)
	}
	if response := request("POST", "/v1/connector-apps/custom/install", "user-session", ""); response.Code != 400 {
		t.Fatal("custom app registered")
	}
	if response := request("POST", "/v1/connector-registrations/probe", "user-session", ""); response.Code != 404 {
		t.Fatal("personal registration API unexpectedly exists", response.Code)
	}
}
