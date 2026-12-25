package store

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"sync"
)

// state is everything that does not live in the pages themselves.
type state struct {
	mu   sync.RWMutex
	file string
	data stateData
}

type stateData struct {
	Secret    []byte            `json:"secret"`
	Passwords map[string]string `json:"passwords"`
}

func loadState(file string) (*state, error) {
	s := &state{file: file}
	raw, err := os.ReadFile(file)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		s.data.Secret = make([]byte, 32)
		rand.Read(s.data.Secret)
		s.data.Passwords = map[string]string{}
		return s, s.save(s.data)
	case err != nil:
		return nil, fmt.Errorf("read state: %w", err)
	}
	// Starting with a damaged file would silently drop every page password.
	if err := json.Unmarshal(raw, &s.data); err != nil {
		return nil, fmt.Errorf("state file %s is damaged: %w", file, err)
	}
	if len(s.data.Secret) < 32 {
		return nil, fmt.Errorf("state file %s is damaged: no secret", file)
	}
	if s.data.Passwords == nil {
		s.data.Passwords = map[string]string{}
	}
	return s, nil
}

func (s *state) save(data stateData) error {
	raw, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.file + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return fmt.Errorf("write state: %w", err)
	}
	return os.Rename(tmp, s.file)
}

func (s *state) secret() []byte {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data.Secret
}

func (s *state) password(page string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data.Passwords[page]
}

// setPassword stores a hash; an empty one removes the entry. Memory changes
// only after the file does, so the two cannot disagree.
func (s *state) setPassword(page, hash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.Passwords[page] == hash {
		return nil
	}
	next := stateData{Secret: s.data.Secret, Passwords: maps.Clone(s.data.Passwords)}
	if hash == "" {
		delete(next.Passwords, page)
	} else {
		next.Passwords[page] = hash
	}
	if err := s.save(next); err != nil {
		return err
	}
	s.data = next
	return nil
}
