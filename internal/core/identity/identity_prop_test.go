package identity

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"pgregory.net/rapid"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

var errNotFound = errors.New("secret not found")

// flakyKeychain is an OS credential store that sometimes cannot be read
// (locked, the user dismissed the prompt) or written.
type flakyKeychain struct {
	t     *rapid.T
	items map[string][]byte
}

func (k *flakyKeychain) Get(key string) ([]byte, error) {
	if rapid.Bool().Draw(k.t, "keychainLocked") {
		return nil, errors.New("keychain: user interaction is not allowed")
	}
	v, ok := k.items[key]
	if !ok {
		return nil, errNotFound
	}
	return bytes.Clone(v), nil
}

func (k *flakyKeychain) Set(key string, v []byte) error {
	if rapid.Bool().Draw(k.t, "keychainWriteFails") {
		return errors.New("keychain: write denied")
	}
	k.items[key] = bytes.Clone(v)
	return nil
}

func (k *flakyKeychain) Delete(key string) error { delete(k.items, key); return nil }

// TestProp_DeviceKeyNeverSilentlyReplaced: across any number of starts in
// which the keychain is sometimes unreadable, unwritable or absent, and
// identity.json sometimes comes back without the recorded public key (with
// the keychain then present, though perhaps locked), every start that
// returns a key returns the same one, and once a key exists no start
// replaces it; a start that cannot read the existing key fails instead.
//
// Covers a77aa00 (#73): "identity.EnsureKey 区分钥匙串读取错误与缺失，已有公钥时
// 拒绝静默覆盖设备密钥".
func TestProp_DeviceKeyNeverSilentlyReplaced(t *testing.T) {
	outer := t
	rapid.Check(t, func(t *rapid.T) {
		dir, err := os.MkdirTemp(outer.TempDir(), "id")
		if err != nil {
			t.Fatal(err)
		}
		idPath := filepath.Join(dir, "identity.json")
		fallback := filepath.Join(dir, "device.key")
		kc := &flakyKeychain{t: t, items: map[string][]byte{}}

		var first ed25519.PrivateKey
		starts := rapid.IntRange(1, 8).Draw(t, "starts")
		for i := 0; i < starts; i++ {
			id, err := LoadOrCreate(idPath)
			if err != nil {
				t.Fatal(err)
			}
			if id.PublicKey != "" && rapid.Bool().Draw(t, "identityWithoutPublicKey") {
				// identity.json restored from a backup or rewritten by a build
				// that predates the field: the key itself is still stored.
				id.PublicKey = ""
				if err := fsutil.WriteJSON(idPath, id, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var store SecretStore = kc
			// Without the recorded key and without a keychain nothing can tell
			// "never created" from "stored where we cannot look", so while a
			// key exists but the record is missing the keychain is there
			// (maybe locked).
			if !(id.PublicKey == "" && first != nil) && rapid.Bool().Draw(t, "noKeychain") {
				store = nil
			}
			key, err := id.EnsureKey(idPath, fallback, store)
			if err != nil {
				continue // refusing while unsure is allowed; replacing is not
			}
			if first == nil {
				first = key
			} else if !first.Equal(key) {
				t.Fatalf("start %d: device key replaced (pub %x -> %x)", i, first.Public(), key.Public())
			}
		}
	})
}
