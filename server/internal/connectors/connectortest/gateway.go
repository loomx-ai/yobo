// Package connectortest supplies a local hosted gateway for connector tests.
package connectortest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"yobo/server/internal/connectors"
	"yobo/server/internal/connectors/hosted"
	"yobo/server/internal/loomxaccount"
	"yobo/server/internal/secrets/secretstest"
)

func Gateway(t *testing.T, handler http.HandlerFunc) (*hosted.Provider, connectors.Connection, *Account) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	account := &Account{
		Account: loomxaccount.New(secretstest.NewStore(), nil),
		user:    "alice", origin: server.URL, client: server.Client(),
	}
	return hosted.NewProvider(account), connectors.Connection{ID: "local", OwnerID: "alice", RemoteID: "remote", RemoteRevision: 3, AppID: "163", Subject: "me@163.com"}, account
}

type Account struct {
	*loomxaccount.Account
	mu     sync.Mutex
	user   string
	origin string
	client *http.Client
}

func (a *Account) Gateway() (string, *http.Client) { return a.origin, a.client }

func (a *Account) Access(context.Context) (string, string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return "PRIVATE_ACCESS", a.user, nil
}

func (a *Account) Status() loomxaccount.Status {
	a.mu.Lock()
	defer a.mu.Unlock()
	return loomxaccount.Status{UserID: a.user}
}

func (a *Account) WithUser(fn func(string) error) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return fn(a.user)
}

func (a *Account) SetUser(user string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.user = user
}

func (a *Account) SwitchUser(user string, change func(string, string) error) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := change(a.user, user); err != nil {
		return err
	}
	a.user = user
	return nil
}
