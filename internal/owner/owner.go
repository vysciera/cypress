// Package owner keeps Cypress's only state: the owner's account, as a 0600
// JSON file written atomically. Applications live in Dendrophylax.
package owner

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"
)

var (
	ErrNone   = errors.New("no owner yet")
	ErrExists = errors.New("the owner already exists")
)

type Owner struct {
	Username        string    `json:"username"`
	PasswordHash    string    `json:"password_hash"`
	RecoveryKeyHash string    `json:"recovery_key_hash"`
	SessionVersion  int64     `json:"session_version"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type Store struct {
	mu   sync.Mutex
	path string
}

func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Store{path: filepath.Join(dir, "owner.json")}, nil
}

func (s *Store) Get() (Owner, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.read()
}

func (s *Store) read() (Owner, error) {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return Owner{}, ErrNone
	}
	if err != nil {
		return Owner{}, err
	}
	var o Owner
	if err := json.Unmarshal(data, &o); err != nil {
		return Owner{}, err
	}
	return o, nil
}

func (s *Store) Exists() bool {
	_, err := s.Get()
	return err == nil
}

// Create stores the first owner; there is only ever one.
func (s *Store) Create(username, passwordHash, recoveryHash string) (Owner, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.read(); err == nil {
		return Owner{}, ErrExists
	}
	now := time.Now().UTC()
	o := Owner{Username: username, PasswordHash: passwordHash, RecoveryKeyHash: recoveryHash, SessionVersion: 1, CreatedAt: now, UpdatedAt: now}
	return o, s.write(o)
}

// Update applies change and saves. With revoke, every existing session ends.
func (s *Store) Update(change func(*Owner), revoke bool) (Owner, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, err := s.read()
	if err != nil {
		return Owner{}, err
	}
	change(&o)
	if revoke {
		o.SessionVersion++
	}
	o.UpdatedAt = time.Now().UTC()
	return o, s.write(o)
}

func (s *Store) write(o Owner) error {
	data, err := json.MarshalIndent(o, "", "  ")
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(s.path), ".owner-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if err := temp.Chmod(0o600); err != nil {
		temp.Close()
		return err
	}
	if _, err := temp.Write(data); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(temp.Name(), s.path)
}

// SessionKey loads dir/session.key, creating 32 random bytes on first use.
func SessionKey(dir string, random func([]byte) error) ([]byte, error) {
	path := filepath.Join(dir, "session.key")
	if data, err := os.ReadFile(path); err == nil && len(data) >= 32 {
		return data, nil
	}
	key := make([]byte, 32)
	if err := random(key); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, key, 0o600); err != nil {
		return nil, err
	}
	return key, nil
}
