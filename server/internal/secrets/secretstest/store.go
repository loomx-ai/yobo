package secretstest

import (
	"sync"

	"github.com/zalando/go-keyring"
)

func NewStore() *MemoryStore { return &MemoryStore{values: map[string]string{}} }

type MemoryStore struct {
	mu     sync.Mutex
	values map[string]string
}

func (s *MemoryStore) Get(id string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.values[id]
	if !ok {
		return "", keyring.ErrNotFound
	}
	return v, nil
}

func (s *MemoryStore) Set(id, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values[id] = value
	return nil
}

func (s *MemoryStore) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.values, id)
	return nil
}
