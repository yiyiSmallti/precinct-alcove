package credentials

import (
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
)

// FileSecrets keeps secrets as files readable by the user alone, one per
// key, in Dir: for Alcove without a window (alcove --host) on a computer
// with no credential store to unlock, as SSH keeps its keys. A window's
// Alcove keeps them in the system store instead, so the two do not share a
// data directory.
type FileSecrets struct{ Dir string }

func (f FileSecrets) path(key string) string {
	return filepath.Join(f.Dir, hex.EncodeToString([]byte(key)))
}

func (f FileSecrets) Set(key string, value []byte) error {
	if err := os.MkdirAll(f.Dir, 0o700); err != nil {
		return err
	}
	tmp := f.path(key) + ".tmp"
	if err := os.WriteFile(tmp, value, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, f.path(key))
}

func (f FileSecrets) Get(key string) ([]byte, error) {
	b, err := os.ReadFile(f.path(key))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	return b, err
}

func (f FileSecrets) Delete(key string) error {
	err := os.Remove(f.path(key))
	if errors.Is(err, os.ErrNotExist) {
		return ErrNotFound
	}
	return err
}
