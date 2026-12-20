package credentials

import "sync"

// MemorySecrets keeps secrets in this process only. A test binary uses it in
// place of the login Keychain: every `go test` build is a new program to
// macOS, so touching the Keychain asks for the login password each run.
type MemorySecrets struct {
	mu sync.Mutex
	m  map[string][]byte
}

func (s *MemorySecrets) Set(key string, value []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string][]byte{}
	}
	s.m[key] = append([]byte(nil), value...)
	return nil
}

func (s *MemorySecrets) Get(key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[key]
	if !ok {
		return nil, ErrNotFound
	}
	return append([]byte(nil), v...), nil
}

func (s *MemorySecrets) Delete(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.m[key]; !ok {
		return ErrNotFound
	}
	delete(s.m, key)
	return nil
}
