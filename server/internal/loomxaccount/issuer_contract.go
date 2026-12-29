//go:build integration

package loomxaccount

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Cross-repository contract test against a disposable, real loomx-account issuer.
// It uses fixture users and never contacts a supplier or real user account.
func VerifyIssuerContract(t *testing.T, secrets Secrets) {
	t.Helper()
	issuer := os.Getenv("YOBO_ACCOUNT_TEST_ISSUER")
	if issuer == "" {
		t.Skip("set YOBO_ACCOUNT_TEST_ISSUER to the disposable local account issuer")
	}
	parsed, err := url.Parse(issuer)
	if err != nil || parsed.Scheme != "http" || parsed.Hostname() != "127.0.0.1" {
		t.Fatal("test issuer must be numeric loopback HTTP")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	account := New(secrets, nil)
	account.issuer = issuer
	t.Cleanup(account.Close)
	if err = account.Begin(ctx); err != nil {
		t.Fatal(err)
	}
	destination, err := account.Authorization()
	if err != nil {
		t.Fatal(err)
	}
	jar, _ := cookiejar.New(nil)
	browser := &http.Client{Jar: jar, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	action := regexp.MustCompile(`action="([^"]+)"`)
	response, err := browser.Get(destination)
	if err != nil {
		t.Fatal(err)
	}
	for step := 0; step < 15; step++ {
		content, _ := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if account.Status().UserID != "" {
			if response.StatusCode != http.StatusOK || response.Header.Get("Cache-Control") != "no-store" ||
				!strings.Contains(string(content), "<h1>Signed in to Yobo</h1>") {
				t.Fatal("native sign-in did not return the confirmation page")
			}
			break
		}
		if response.StatusCode == 303 || response.StatusCode == 302 {
			target, err := response.Location()
			if err != nil {
				t.Fatal("missing auth redirect")
			}
			response, err = browser.Get(target.String())
			if err != nil {
				t.Fatal(err)
			}
			continue
		}
		if response.StatusCode != 200 {
			t.Fatalf("authorization failed at step %d: status %d", step, response.StatusCode)
		}
		match := action.FindSubmatch(content)
		if len(match) != 2 {
			t.Fatal("missing login or consent form")
		}
		target := issuer + string(match[1])
		body := url.Values{}
		if strings.HasSuffix(target, "/login") {
			body.Set("email", "native@example.test")
			body.Set("password", "native contract password")
		}
		request, _ := http.NewRequestWithContext(ctx, "POST", target, strings.NewReader(body.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Origin", issuer)
		response, err = browser.Do(request)
		if err != nil {
			t.Fatal(err)
		}
	}
	status := account.Status()
	if status.UserID != "native-contract-user" || status.Email != "native@example.test" {
		t.Fatalf("native sign-in did not establish the original identity: %+v", status)
	}
	if status.DisplayName != "Native Profile" || status.AvatarURL != "https://avatars.githubusercontent.com/u/123?v=4" {
		t.Fatalf("native sign-in lost the scoped profile: %+v", status)
	}
	account.mu.Lock()
	previous := account.credentials.RefreshToken
	account.token.Expiry = time.Now().Add(-time.Minute)
	account.mu.Unlock()
	token, user, err := account.Access(ctx)
	if err != nil || user != "native-contract-user" {
		t.Fatal("native token refresh failed", err)
	}
	account.mu.Lock()
	rotated := account.credentials.RefreshToken
	account.mu.Unlock()
	if rotated == "" || rotated == previous {
		t.Fatal("refresh was not rotated and saved")
	}
	reloaded := New(secrets, nil).Status()
	if reloaded.DisplayName != status.DisplayName || reloaded.AvatarURL != status.AvatarURL {
		t.Fatalf("token refresh or credential reload lost the profile: %+v", reloaded)
	}
	introspect := func() bool {
		request, _ := http.NewRequestWithContext(ctx, "POST", issuer+"/token/introspection", strings.NewReader(url.Values{"token": {token}}.Encode()))
		request.SetBasicAuth("yobo-connect", strings.Repeat("c", 32))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		result, e := http.DefaultClient.Do(request)
		if e != nil {
			t.Fatal(e)
		}
		defer result.Body.Close()
		var claims struct {
			Active   bool   `json:"active"`
			Audience string `json:"aud"`
		}
		if json.NewDecoder(result.Body).Decode(&claims) != nil {
			t.Fatal("bad introspection response")
		}
		return claims.Active && claims.Audience == ConnectOrigin
	}
	if !introspect() {
		t.Fatal("native resource token is not active for the gateway")
	}
	if err = account.Logout(ctx); err != nil {
		t.Fatal(err)
	}
	if introspect() {
		t.Fatal("native logout did not revoke the real issuer session")
	}
	if _, err = secrets.Get("loomx-account"); err == nil {
		t.Fatal("refresh credential survived logout")
	}
}
