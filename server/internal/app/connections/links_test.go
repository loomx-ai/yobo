package connections

import (
	"context"
	"testing"

	"yobo/server/internal/connectors"
	"yobo/server/internal/secrets"
	"yobo/server/internal/secrets/secretstest"
	"yobo/server/internal/state"
)

func openLinkStore(dir string) (*state.Store, error) {
	return state.Open(dir, func() state.State { return state.State{} }, func(st *state.State) error { Recover(st); return nil })
}

func newLinkService(ctx context.Context, store *state.Store) *Service {
	return New(ctx, store, &secrets.Vault{Store: secretstest.NewStore()}, Config{})
}

func linkService(t *testing.T) *Service {
	t.Helper()
	s, err := openLinkStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return newLinkService(context.Background(), s)
}

type linkProvider struct{ Provider }

func (linkProvider) Begin(context.Context, string, string, connectors.ConnectorLinkInput) (connectors.AuthorizationAttempt, error) {
	return connectors.AuthorizationAttempt{ID: "external"}, nil
}
