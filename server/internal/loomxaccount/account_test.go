package loomxaccount

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"yobo/server/internal/productcopy"
)

func TestLoomxLoginExplainsBlockedDiscovery(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		want   string
	}{
		{"access blocked", http.StatusForbidden, "Access to accounts.loomx.ai was blocked. Allow access on your network and try again."},
		{"service unavailable", http.StatusServiceUnavailable, "LoomX Account is unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issuer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "upstream diagnostic", tc.status)
			}))
			defer issuer.Close()
			account := New(&memorySecrets{values: map[string]string{}}, nil)
			account.issuer = issuer.URL
			defer account.Close()

			if err := account.Begin(context.Background()); err == nil || err.Error() != tc.want {
				t.Fatalf("begin() = %v; want %q", err, tc.want)
			}
			if account.Status().SigningIn {
				t.Fatal("failed discovery left a sign-in attempt pending")
			}
		})
	}
}

func TestLoomxNativeLoginUsesPKCEAndRejectsWrongState(t *testing.T) {
	var issuer *httptest.Server
	issuer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/openid-configuration" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"issuer": issuer.URL, "authorization_endpoint": issuer.URL + "/auth", "token_endpoint": issuer.URL + "/token", "jwks_uri": issuer.URL + "/jwks", "id_token_signing_alg_values_supported": []string{"RS256"}})
	}))
	defer issuer.Close()
	account := New(&memorySecrets{values: map[string]string{}}, nil)
	account.issuer = issuer.URL
	defer account.Close()
	if err := account.Begin(context.Background()); err != nil {
		t.Fatal(err)
	}
	raw, err := account.Authorization()
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(raw)
	q := u.Query()
	if q.Get("client_id") != "yobo-desktop" || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("nonce") == "" || q.Get("state") == "" || q.Get("client_secret") != "" {
		t.Fatal("incomplete native security parameters")
	}
	callback, _ := url.Parse(q.Get("redirect_uri"))
	if callback.Hostname() != "127.0.0.1" || callback.Port() == "" || callback.Path != "/callback" {
		t.Fatal("not an ephemeral loopback callback")
	}
	callback.RawQuery = "state=incorrect&error=access_denied"
	response, err := http.Get(callback.String())
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != 400 {
		t.Fatal("wrong state accepted")
	}
	if !account.Status().SigningIn {
		t.Fatal("untrusted request consumed the valid attempt")
	}
	if strings.Contains(raw, "refresh_token") {
		t.Fatal("credential exposed in authorization URL")
	}
}

func TestLoomxNativeLoginStopsOnAuthorizationError(t *testing.T) {
	var issuer *httptest.Server
	var exchanges atomic.Int32
	issuer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			exchanges.Add(1)
			http.Error(w, "unexpected exchange", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"issuer": issuer.URL, "authorization_endpoint": issuer.URL + "/auth", "token_endpoint": issuer.URL + "/token", "jwks_uri": issuer.URL + "/jwks"})
	}))
	defer issuer.Close()

	for _, tc := range []struct{ reason, want string }{
		{"loomx_social_unlinked", "This sign-in method is not linked to a LoomX account. If you already have an account, sign in with your original method and link it in Account Management."},
		{"loomx_social_provider", "Could not complete sign-in with the selected provider. Try again or use another sign-in method."},
		{"", "Sign-in was canceled"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			account := New(&memorySecrets{values: map[string]string{}}, nil)
			account.issuer = issuer.URL
			defer account.Close()
			if err := account.Begin(context.Background()); err != nil {
				t.Fatal(err)
			}
			raw, _ := account.Authorization()
			auth, _ := url.Parse(raw)
			callback, _ := url.Parse(auth.Query().Get("redirect_uri"))
			q := url.Values{"state": {auth.Query().Get("state")}, "error": {"access_denied"}}
			if tc.reason != "" {
				q.Set("error_description", tc.reason)
			}
			callback.RawQuery = q.Encode()
			request, err := http.NewRequest(http.MethodGet, callback.String(), nil)
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Accept-Language", "zh-CN, en;q=0.8")
			response, err := http.DefaultClient.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(response.Body)
			_ = response.Body.Close()
			source := "Return to Yobo to see what happened and try again."
			if tc.reason == "" {
				source = "Return to Yobo to sign in again."
			}
			want := productcopy.Text("zh-CN", source)
			if err != nil || want == source || !strings.Contains(string(body), want) || strings.Contains(string(body), `class="seal"`) {
				t.Fatalf("missing localized authorization error or unexpected success (%v)", err)
			}
			if response.StatusCode != http.StatusBadRequest {
				t.Fatalf("callback status: %d", response.StatusCode)
			}
			deadline := time.Now().Add(time.Second)
			for account.Status().SigningIn && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			if status := account.Status(); status.SigningIn || status.Error != tc.want || status.UserID != "" {
				t.Fatalf("status after error = %+v; want %q", status, tc.want)
			}
		})
	}
	if calls := exchanges.Load(); calls != 0 {
		t.Fatalf("authorization errors caused %d token exchanges", calls)
	}
}

func TestSignInResultIsSelfContained(t *testing.T) {
	for _, tc := range []struct{ language, locale string }{
		{"en-US", "en"}, {"zh", "zh-CN"}, {"zh-Hant-HK", "zh-TW"},
	} {
		t.Run(tc.language, func(t *testing.T) {
			rec := httptest.NewRecorder()
			writeSignInResult(rec, tc.language, nil)
			body := rec.Body.String()
			if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/html; charset=utf-8" {
				t.Fatal("expected an HTML confirmation")
			}
			for _, want := range []string{
				`<html lang="` + tc.locale + `">`,
				"<h1>" + productcopy.Text(tc.locale, "Signed in to Yobo") + "</h1>",
				productcopy.Text(tc.locale, "You can now close this page and return to Yobo."),
				`class="seal"`, `src="data:image/webp;base64,`, `src="data:image/svg+xml;base64,`, "</html>",
			} {
				if !strings.Contains(body, want) {
					t.Errorf("missing %q", want)
				}
			}
			if strings.Count(body, `src="`) != 2 || strings.Contains(body, "ZgotmplZ") || strings.Contains(body, "<script") {
				t.Fatal("expected two embedded images and no scripts")
			}
			policy := rec.Header().Get("Content-Security-Policy")
			_, rest, _ := strings.Cut(policy, "style-src 'nonce-")
			nonce, _, _ := strings.Cut(rest, "'")
			if nonce == "" || !strings.Contains(body, `<style nonce="`+nonce+`">`) {
				t.Fatal("inline styles must be authorized for this response")
			}
		})
	}
}

func TestLoomxAmbiguousRefreshIsSingleFlightAndNeverReplayed(t *testing.T) {
	var issuer *httptest.Server
	var calls atomic.Int32
	issuer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{"issuer": issuer.URL, "authorization_endpoint": issuer.URL + "/auth", "token_endpoint": issuer.URL + "/token", "jwks_uri": issuer.URL + "/jwks", "id_token_signing_alg_values_supported": []string{"RS256"}})
		case "/token":
			calls.Add(1)
			time.Sleep(10 * time.Millisecond)
			http.Error(w, "unavailable", 503)
		default:
			http.NotFound(w, r)
		}
	}))
	defer issuer.Close()
	// oauth2 may try two auth styles when discovery omits auth method metadata.
	// Pin the public client's none behavior in account.oauth before testing rotation ambiguity.
	secrets := &memorySecrets{values: map[string]string{}}
	raw, _ := json.Marshal(loomxCredentials{UserID: "existing-user", RefreshToken: "one-use-refresh"})
	_ = secrets.Set("loomx-account", string(raw))
	account := New(secrets, nil)
	account.issuer = issuer.URL
	done := make(chan struct{}, 2)
	for i := 0; i < 2; i++ {
		go func() { _, _, _ = account.Access(context.Background()); done <- struct{}{} }()
	}
	<-done
	<-done
	if calls.Load() != 1 {
		t.Fatalf("ambiguous refresh replayed %d times", calls.Load())
	}
	if account.Status().UserID != "" {
		t.Fatal("failed rotation retained a reusable credential")
	}
	if _, err := secrets.Get("loomx-account"); err == nil {
		t.Fatal("ambiguous refresh persisted")
	}
}

type memorySecrets struct {
	mu     sync.Mutex
	values map[string]string
}

func (s *memorySecrets) Get(id string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.values[id]
	if !ok {
		return "", errors.New("credential not found")
	}
	return value, nil
}

func (s *memorySecrets) Set(id, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values[id] = value
	return nil
}

func (s *memorySecrets) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.values, id)
	return nil
}
