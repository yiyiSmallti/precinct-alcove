package sidecar

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// Settings stores plugin settings, one JSON file per namespace under Dir.
// Namespace access rules live in the API (mayUse); this is only storage.
type Settings struct {
	Dir string
	// Defaults resolves effective values by namespace at read time.
	Defaults map[string]func(json.RawMessage) json.RawMessage
	// Written, when set, is told each namespace written, after the write.
	Written func(ns string)
	mu      sync.Mutex
}

// MaxSettingsSize bounds one namespace's value.
const MaxSettingsSize = 1 << 20

func (s *Settings) path(ns string) string {
	// Namespaces contain "@" and "/" and can be long; a digest keeps file
	// names flat, safe and bounded. The file itself records the namespace.
	sum := sha256.Sum256([]byte(ns))
	return filepath.Join(s.Dir, hex.EncodeToString(sum[:])+".json")
}

// Read returns the effective value, or JSON null for an unset namespace without a default.
func (s *Settings) Read(ns string) (json.RawMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := os.ReadFile(s.path(ns))
	var rec struct {
		NS    string          `json:"ns"`
		Value json.RawMessage `json:"value"`
	}
	switch {
	case err == nil:
		if err := json.Unmarshal(b, &rec); err != nil {
			return nil, fmt.Errorf("settings %s: %w", ns, err)
		}
	case errors.Is(err, os.ErrNotExist):
		rec.Value = json.RawMessage("null")
	default:
		return nil, err
	}
	if resolve := s.Defaults[ns]; resolve != nil {
		return resolve(rec.Value), nil
	}
	return rec.Value, nil
}

// Write replaces the value atomically.
func (s *Settings) Write(ns string, v json.RawMessage) error {
	if !json.Valid(v) {
		return errors.New("settings value is not JSON")
	}
	if len(v) > MaxSettingsSize {
		return fmt.Errorf("settings value over %d bytes", MaxSettingsSize)
	}
	if err := s.write(ns, v); err != nil {
		return err
	}
	if s.Written != nil {
		s.Written(ns)
	}
	return nil
}

func (s *Settings) write(ns string, v json.RawMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	b, _ := json.Marshal(map[string]any{"ns": ns, "value": v})
	tmp, err := os.CreateTemp(s.Dir, ".settings-*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(b)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), s.path(ns))
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}
