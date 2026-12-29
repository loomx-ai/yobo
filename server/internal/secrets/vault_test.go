package secrets

import (
	"errors"
	"testing"

	"github.com/zalando/go-keyring"
)

type credentialReadFailure struct {
	Store
	fail bool
}

func (s *credentialReadFailure) Get(id string) (string, error) {
	if s.fail {
		return "", errors.New("Keychain temporarily unavailable")
	}
	return s.Store.Get(id)
}

func TestLocalSecretsPreservesCiphertextAfterAKeyReadFailure(t *testing.T) {
	keyring.MockInit()
	store := &credentialReadFailure{Store: Keyring{Service: t.Name()}}
	secrets := &Vault{Store: store}
	sealed, err := secrets.Seal("intent", []byte("approved payload"))
	if err != nil {
		t.Fatal(err)
	}
	store.fail = true
	_, readErr := secrets.Open("intent", sealed)
	_, writeErr := secrets.Seal("other-intent", []byte("new payload"))
	store.fail = false

	opened, err := secrets.Open("intent", sealed)
	if err != nil || string(opened) != "approved payload" {
		t.Fatalf("temporary keychain failure invalidated existing ciphertext: %v", err)
	}
	if readErr == nil || writeErr == nil {
		t.Fatalf("keychain read failure was not returned: read=%v write=%v", readErr, writeErr)
	}
}

func TestLocalSecretsOpenDoesNotCreateAMissingKey(t *testing.T) {
	keyring.MockInit()
	store := Keyring{Service: t.Name()}
	secrets := &Vault{Store: store}
	if _, err := secrets.Open("old-intent", make([]byte, 32)); err == nil {
		t.Fatal("expected ciphertext without a key to fail")
	}
	if _, err := store.Get("payload-key"); err == nil {
		t.Fatal("opening ciphertext created a new key")
	}
}
