package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"sync"

	"github.com/zalando/go-keyring"
)

type Store interface {
	Get(string) (string, error)
	Set(string, string) error
	Delete(string) error
}

type Keyring struct{ Service string }

func (s Keyring) Get(id string) (string, error) { return keyring.Get(s.Service, id) }
func (s Keyring) Set(id, value string) error    { return keyring.Set(s.Service, id, value) }
func (s Keyring) Delete(id string) error {
	err := keyring.Delete(s.Service, id)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}

type Vault struct {
	Store
	mu sync.Mutex
}

func (s *Vault) encryption(createIfMissing bool) (cipher.AEAD, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key, err := s.Get("payload-key")
	if err != nil {
		if !createIfMissing || !errors.Is(err, keyring.ErrNotFound) {
			return nil, errors.New("Connector encryption key unavailable")
		}
		b := make([]byte, 32)
		if _, err = rand.Read(b); err != nil {
			return nil, err
		}
		key = base64.StdEncoding.EncodeToString(b)
		if err = s.Set("payload-key", key); err != nil {
			return nil, errors.New("System credential storage is unavailable. Connector approval cannot be saved.")
		}
	}
	b, err := base64.StdEncoding.DecodeString(key)
	if err != nil {
		return nil, errors.New("Connector encryption key unavailable")
	}
	block, err := aes.NewCipher(b)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (s *Vault) Seal(id string, plain []byte) ([]byte, error) {
	aead, err := s.encryption(true)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return nil, err
	}
	return aead.Seal(nonce, nonce, plain, []byte(id)), nil
}

func (s *Vault) Open(id string, sealed []byte) ([]byte, error) {
	aead, err := s.encryption(false)
	if err != nil {
		return nil, err
	}
	n := aead.NonceSize()
	if len(sealed) < n {
		return nil, errors.New("Approval content unavailable")
	}
	plain, err := aead.Open(nil, sealed[:n], sealed[n:], []byte(id))
	if err != nil {
		return nil, errors.New("Approval content unavailable; reconnect and prepare again")
	}
	return plain, nil
}
