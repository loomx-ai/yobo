package loomxaccount

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const issuerOrigin = "https://accounts.loomx.ai"
const ConnectOrigin = "https://connect.loomx.ai"
const DevicesOrigin = "https://devices.loomx.ai"

var ErrLogin = errors.New("Sign in to LoomX to use cloud connectors")
var errSignInCanceled = errors.New("Sign-in was canceled")
var errLoomxAccessBlocked = errors.New("Access to accounts.loomx.ai was blocked. Allow access on your network and try again.")

type loomxDiscoveryTransport struct{ http.RoundTripper }

func (t loomxDiscoveryTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.RoundTripper.RoundTrip(r)
	if err == nil && resp.StatusCode == http.StatusForbidden {
		_ = resp.Body.Close()
		return nil, errLoomxAccessBlocked
	}
	return resp, err
}

type Secrets interface {
	Get(string) (string, error)
	Set(string, string) error
	Delete(string) error
}

type loomxCredentials struct {
	UserID       string `json:"userId"`
	Email        string `json:"email"`
	DisplayName  string `json:"displayName,omitempty"`
	AvatarURL    string `json:"avatarUrl,omitempty"`
	RefreshToken string `json:"refreshToken"`
}
type loomxIdentityClaims struct {
	Email       string `json:"email"`
	DisplayName string `json:"name"`
	AvatarURL   string `json:"picture"`
}
type Account struct {
	loaded           bool
	mu               sync.Mutex
	secrets          Secrets
	issuer           string
	connectOrigin    string
	clientID         string
	resourceScope    string
	credentialKey    string
	http             *http.Client
	token            *oauth2.Token
	credentials      loomxCredentials
	authorizationURL string
	loginCancel      context.CancelFunc
	loginGeneration  uint64
	loginError       string
	onChange         func(string, string) error
}
type Status struct {
	UserID      string `json:"userId"`
	Email       string `json:"email"`
	DisplayName string `json:"displayName,omitempty"`
	AvatarURL   string `json:"avatarUrl,omitempty"`
	SigningIn   bool   `json:"signingIn"`
	Error       string `json:"error,omitempty"`
}

func New(secrets Secrets, onChange func(string, string) error) *Account {
	return &Account{secrets: secrets, issuer: issuerOrigin, connectOrigin: ConnectOrigin, onChange: onChange,
		clientID: "yobo-desktop", resourceScope: "connect", credentialKey: "loomx-account",
		http: &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("Unexpected identity redirect") }}}
}

func randomAccountToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
func (a *Account) loadLocked() {
	if a.loaded {
		return
	}
	a.loaded = true
	raw, err := a.secrets.Get(a.credentialKey)
	if err == nil {
		_ = json.Unmarshal([]byte(raw), &a.credentials)
	}
}
func (a *Account) Status() Status {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.loadLocked()
	return Status{
		UserID: a.credentials.UserID, Email: a.credentials.Email,
		DisplayName: a.credentials.DisplayName, AvatarURL: a.credentials.AvatarURL,
		SigningIn: a.loginCancel != nil, Error: a.loginError,
	}
}
func (a *Account) oauth(ctx context.Context) (*oauth2.Config, *oidc.IDTokenVerifier, error) {
	// OIDC discovery otherwise folds the HTTP status and upstream body into a string.
	discovery := *a.http
	if discovery.Transport == nil {
		discovery.Transport = http.DefaultTransport
	}
	discovery.Transport = loomxDiscoveryTransport{discovery.Transport}
	ctx = oidc.ClientContext(ctx, &discovery)
	provider, err := oidc.NewProvider(ctx, a.issuer)
	if err != nil {
		if errors.Is(err, errLoomxAccessBlocked) {
			return nil, nil, errLoomxAccessBlocked
		}
		return nil, nil, errors.New("LoomX Account is unavailable")
	}
	endpoint := provider.Endpoint()
	endpoint.AuthStyle = oauth2.AuthStyleInParams
	for _, raw := range []string{endpoint.AuthURL, endpoint.TokenURL} {
		u, e := url.Parse(raw)
		origin, e2 := url.Parse(a.issuer)
		if e != nil || e2 != nil || u.Scheme != origin.Scheme || u.Host != origin.Host || u.User != nil {
			return nil, nil, errors.New("Invalid identity endpoint")
		}
	}
	scopes := []string{"openid", "email", "offline_access", a.resourceScope}
	var metadata struct {
		Scopes []string `json:"scopes_supported"`
	}
	if provider.Claims(&metadata) == nil && slices.Contains(metadata.Scopes, "profile") {
		scopes = append(scopes, "profile")
	}
	return &oauth2.Config{ClientID: a.clientID, Endpoint: endpoint, Scopes: scopes}, provider.Verifier(&oidc.Config{ClientID: a.clientID, SupportedSigningAlgs: []string{"RS256"}}), nil
}
func (a *Account) Begin(parent context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cancelLoginLocked()
	ctx, cancel := context.WithTimeout(parent, 10*time.Minute)
	config, verifier, err := a.oauth(ctx)
	if err != nil {
		cancel()
		return err
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		cancel()
		return errors.New("Could not open the sign-in callback")
	}
	config.RedirectURL = "http://" + listener.Addr().String() + "/callback"
	state, nonce, pkce := randomAccountToken(), randomAccountToken(), oauth2.GenerateVerifier()
	a.loginGeneration++
	generation := a.loginGeneration
	a.loginCancel = cancel
	a.loginError = ""
	a.authorizationURL = config.AuthCodeURL(state, oauth2.S256ChallengeOption(pkce), oauth2.SetAuthURLParam("nonce", nonce), oauth2.SetAuthURLParam("resource", ConnectOrigin), oauth2.SetAuthURLParam("prompt", "consent"))
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 8192}
	var once sync.Once
	server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		query := r.URL.Query()
		if r.Host != listener.Addr().String() || r.URL.Path != "/callback" || r.Method != "GET" || subtle.ConstantTimeCompare([]byte(query.Get("state")), []byte(state)) != 1 {
			http.Error(w, "Invalid sign-in callback", 400)
			return
		}
		used := false
		once.Do(func() { used = true })
		if !used {
			http.Error(w, "Sign-in callback already used", 400)
			return
		}
		var completeErr error
		if query.Get("error") != "" || query.Get("code") == "" {
			completeErr = loomxAuthorizationError(query)
		} else {
			completeErr = a.finish(ctx, config, verifier, query.Get("code"), pkce, nonce, generation)
		}
		a.mu.Lock()
		if a.loginGeneration == generation && completeErr != nil {
			a.loginError = completeErr.Error()
			a.loginCancel = nil
			a.authorizationURL = ""
		}
		a.mu.Unlock()
		language, _, _ := strings.Cut(r.Header.Get("Accept-Language"), ",")
		language, _, _ = strings.Cut(language, ";")
		writeSignInResult(w, language, completeErr)
		cancel()
	})
	go func() { _ = server.Serve(listener) }()
	go func() {
		<-ctx.Done()
		// Let the browser receive the callback response before closing its connection.
		shutdown, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		if server.Shutdown(shutdown) != nil {
			_ = server.Close()
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.loginGeneration == generation {
			a.loginCancel = nil
			a.authorizationURL = ""
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				a.loginError = "Sign-in expired. Start again"
			}
		}
	}()
	return nil
}

func loomxAuthorizationError(query url.Values) error {
	if query.Get("error") == "access_denied" {
		switch query.Get("error_description") {
		case "loomx_social_unlinked":
			return errors.New("This sign-in method is not linked to a LoomX account. If you already have an account, sign in with your original method and link it in Account Management.")
		case "loomx_social_provider":
			return errors.New("Could not complete sign-in with the selected provider. Try again or use another sign-in method.")
		default:
			return errSignInCanceled
		}
	}
	return errors.New("LoomX sign-in did not complete")
}

func (a *Account) finish(ctx context.Context, config *oauth2.Config, verify *oidc.IDTokenVerifier, code, pkce, nonce string, generation uint64) error {
	token, err := config.Exchange(oidc.ClientContext(ctx, a.http), code, oauth2.VerifierOption(pkce))
	if err != nil {
		return errors.New("LoomX sign-in did not complete")
	}
	raw, _ := token.Extra("id_token").(string)
	id, err := verify.Verify(oidc.ClientContext(ctx, a.http), raw)
	if err != nil || subtle.ConstantTimeCompare([]byte(id.Nonce), []byte(nonce)) != 1 || token.RefreshToken == "" {
		return errors.New("Invalid LoomX sign-in response")
	}
	var claims loomxIdentityClaims
	if id.Claims(&claims) != nil || id.Subject == "" {
		return errors.New("Invalid LoomX identity")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.loginGeneration != generation || ctx.Err() != nil {
		return errSignInCanceled
	}
	a.loadLocked()
	previous := a.credentials.UserID
	credentials := loomxCredentials{UserID: id.Subject, Email: claims.Email,
		DisplayName: claims.DisplayName, AvatarURL: claims.AvatarURL, RefreshToken: token.RefreshToken}
	encoded, _ := json.Marshal(credentials)
	if err = a.secrets.Set(a.credentialKey, string(encoded)); err != nil {
		return errors.New("System credential storage is unavailable")
	}
	if a.onChange != nil && previous != id.Subject {
		if err = a.onChange(previous, id.Subject); err != nil {
			_ = a.secrets.Delete(a.credentialKey)
			return err
		}
	}
	a.credentials = credentials
	a.token = token
	a.loginError = ""
	return nil
}
func (a *Account) Access(ctx context.Context) (string, string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.accessLocked(ctx)
}
func (a *Account) accessLocked(ctx context.Context) (string, string, error) {
	a.loadLocked()
	if a.credentials.UserID == "" || a.credentials.RefreshToken == "" {
		return "", "", ErrLogin
	}
	if a.token != nil && a.token.Valid() {
		return a.token.AccessToken, a.credentials.UserID, nil
	}
	config, verify, err := a.oauth(ctx)
	if err != nil {
		return "", "", err
	}
	// This mutex makes refresh single-flight. A failed/ambiguous rotation is never retried.
	old := a.credentials.RefreshToken
	token, err := config.TokenSource(oidc.ClientContext(ctx, a.http), &oauth2.Token{RefreshToken: old}).Token()
	if err != nil {
		_ = a.secrets.Delete(a.credentialKey)
		a.token = nil
		a.credentials = loomxCredentials{}
		return "", "", ErrLogin
	}
	if raw, _ := token.Extra("id_token").(string); raw != "" {
		id, e := verify.Verify(oidc.ClientContext(ctx, a.http), raw)
		if e != nil || id.Subject != a.credentials.UserID {
			_ = a.secrets.Delete(a.credentialKey)
			a.credentials = loomxCredentials{}
			a.token = nil
			return "", "", ErrLogin
		}
		var claims loomxIdentityClaims
		if id.Claims(&claims) == nil {
			if claims.Email != "" {
				a.credentials.Email = claims.Email
			}
			// Refresh responses may omit the profile altogether.
			if claims.DisplayName != "" {
				a.credentials.DisplayName = claims.DisplayName
			}
			if claims.AvatarURL != "" {
				a.credentials.AvatarURL = claims.AvatarURL
			}
		}
	}
	if token.RefreshToken == "" || token.RefreshToken == old {
		_ = a.secrets.Delete(a.credentialKey)
		a.credentials = loomxCredentials{}
		a.token = nil
		return "", "", ErrLogin
	}
	a.credentials.RefreshToken = token.RefreshToken
	encoded, _ := json.Marshal(a.credentials)
	if err = a.secrets.Set(a.credentialKey, string(encoded)); err != nil {
		a.token = nil
		_ = a.secrets.Delete(a.credentialKey)
		a.credentials = loomxCredentials{}
		return "", "", ErrLogin
	}
	a.token = token
	return token.AccessToken, a.credentials.UserID, nil
}
func (a *Account) Logout(ctx context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.loadLocked()
	hadUser := a.credentials.UserID != ""
	a.cancelLoginLocked()
	token, _, err := a.accessLocked(ctx)
	if err == nil {
		req, _ := http.NewRequestWithContext(ctx, "POST", a.issuer+"/v1/sessions/current/revoke", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		res, e := a.http.Do(req)
		if e != nil {
			return errors.New("Could not revoke this device session. Try again")
		}
		_ = res.Body.Close()
		if res.StatusCode != 204 {
			return errors.New("Could not revoke this device session. Try again")
		}
	} else if !errors.Is(err, ErrLogin) {
		return err
	} else if hadUser {
		return errors.New("Could not revoke this device session. Try again")
	}
	previous := a.credentials.UserID
	if a.onChange != nil {
		if e := a.onChange(previous, ""); e != nil {
			return e
		}
	}
	if err = a.secrets.Delete(a.credentialKey); err != nil {
		return errors.New("Could not clear system credentials")
	}
	a.credentials = loomxCredentials{}
	a.token = nil
	return nil
}
func (a *Account) cancelLoginLocked() {
	if a.loginCancel != nil {
		a.loginCancel()
		a.loginGeneration++
		a.loginCancel = nil
		a.authorizationURL = ""
	}
	a.loginError = ""
}
func (a *Account) Authorization() (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.loginCancel == nil || a.authorizationURL == "" {
		return "", errors.New("Sign-in expired. Start again")
	}
	return a.authorizationURL, nil
}
func (a *Account) Close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.loginCancel != nil {
		a.loginCancel()
	}
}

func (a *Account) CancelLogin() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cancelLoginLocked()
}

func (a *Account) WithUser(use func(string) error) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.loadLocked()
	return use(a.credentials.UserID)
}

func (a *Account) Gateway() (string, *http.Client) {
	return a.connectOrigin, a.http
}
