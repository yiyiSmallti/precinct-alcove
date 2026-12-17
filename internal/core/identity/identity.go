// Package identity creates the local identity on first start (PRD 3.2).
package identity

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// SecretStore matches credentials.SecretStore without importing credentials.
type SecretStore interface {
	Set(key string, value []byte) error
	Get(key string) ([]byte, error)
	Delete(key string) error
}

const deviceKeySecretName = "alcove/device-ed25519-key"

// Identity is this installation's local identity. Its Ed25519 key pair
// authenticates this device in multi-device E2EE handshakes.
type Identity struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"createdAt"`
	Device    string    `json:"device"`
	PublicKey string    `json:"publicKey,omitempty"` // base64-encoded 32-byte Ed25519 public key
}

// deviceName is what people call this computer: on a Mac the name in
// System Settings (「yi 的 Mac mini」), elsewhere the host name.
func deviceName() string {
	if runtime.GOOS == "darwin" {
		if out, err := exec.Command("/usr/sbin/scutil", "--get", "ComputerName").Output(); err == nil {
			if name := strings.TrimSpace(string(out)); name != "" {
				return name
			}
		}
	}
	host, _ := os.Hostname()
	if host = strings.TrimSuffix(host, ".local"); host == "" {
		return "Alcove Device"
	}
	return host
}

// LoadOrCreate reads the identity at path, creating it on first start.
func LoadOrCreate(path string) (*Identity, error) {
	b, err := os.ReadFile(path)
	if err == nil {
		var id Identity
		if err := json.Unmarshal(b, &id); err != nil || id.ID == "" {
			return nil, fmt.Errorf("identity file %s is damaged: %v", path, err)
		}
		// Identities made before deviceName kept the raw host name
		// ("yis-Mac-mini.local"); show the computer's own name instead.
		if host, _ := os.Hostname(); id.Device == host {
			id.Device = deviceName()
		}
		return &id, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	id := &Identity{ID: hex.EncodeToString(raw), CreatedAt: time.Now().UTC(), Device: deviceName()}
	if err := fsutil.WriteJSON(path, id, 0o600); err != nil {
		return nil, err
	}
	return id, nil
}

// EnsureKey loads or creates this device's persistent Ed25519 private key.
// It prefers the OS credential store (secrets) and falls back to fallbackPath
// with 0600 permissions when secrets is nil or unavailable.
// If identity already records a PublicKey, a transient read error never
// generates a replacement key (which would silently break existing pairings).
func (id *Identity) EnsureKey(identityPath, fallbackPath string, secrets SecretStore) (ed25519.PrivateKey, error) {
	priv, err := loadPrivateKey(fallbackPath, secrets)
	if err == nil {
		pubB64 := base64.StdEncoding.EncodeToString(priv.Public().(ed25519.PublicKey))
		if id.PublicKey != pubB64 {
			id.PublicKey = pubB64
			if identityPath != "" {
				_ = fsutil.WriteJSON(identityPath, id, 0o600)
			}
		}
		return priv, nil
	}
	if id.PublicKey != "" || !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("load existing device key (refusing to overwrite): %w", err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate device key: %w", err)
	}
	if err := savePrivateKey(priv, fallbackPath, secrets); err != nil {
		return nil, err
	}
	id.PublicKey = base64.StdEncoding.EncodeToString(pub)
	if identityPath != "" {
		if err := fsutil.WriteJSON(identityPath, id, 0o600); err != nil {
			return nil, err
		}
	}
	return priv, nil
}

func loadPrivateKey(fallbackPath string, secrets SecretStore) (ed25519.PrivateKey, error) {
	var secretErr error
	if secrets != nil {
		raw, err := secrets.Get(deviceKeySecretName)
		if err == nil {
			if len(raw) == ed25519.PrivateKeySize {
				return ed25519.PrivateKey(raw), nil
			}
			return nil, errors.New("stored device key has invalid length")
		}
		if !isSecretNotFound(err) {
			secretErr = err
		}
	}
	if fallbackPath != "" {
		raw, err := os.ReadFile(fallbackPath)
		if err == nil {
			dec, derr := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
			if derr == nil && len(dec) == ed25519.PrivateKeySize {
				return ed25519.PrivateKey(dec), nil
			}
			return nil, errors.New("fallback device key file is damaged")
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	if secretErr != nil {
		return nil, secretErr
	}
	return nil, os.ErrNotExist
}

func isSecretNotFound(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "not found") || strings.Contains(msg, "no such")
}

func savePrivateKey(priv ed25519.PrivateKey, fallbackPath string, secrets SecretStore) error {
	if secrets != nil {
		if err := secrets.Set(deviceKeySecretName, []byte(priv)); err == nil {
			return nil
		}
	}
	if fallbackPath == "" {
		return errors.New("no secret store or fallback path for device key")
	}
	if err := os.MkdirAll(filepath.Dir(fallbackPath), 0o700); err != nil {
		return err
	}
	encoded := base64.StdEncoding.EncodeToString(priv) + "\n"
	return os.WriteFile(fallbackPath, []byte(encoded), 0o600)
}

// Fingerprint returns a human-readable 16-hex-char fingerprint (XXXX-XXXX-XXXX-XXXX)
// derived from the SHA-256 hash of an Ed25519 public key.
func Fingerprint(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	h := strings.ToUpper(hex.EncodeToString(sum[:8]))
	return h[0:4] + "-" + h[4:8] + "-" + h[8:12] + "-" + h[12:16]
}

// SafetyNumber derives a symmetric human-verifiable code from two device public
// keys so both sides see the exact same string regardless of who initiated.
func SafetyNumber(a, b ed25519.PublicKey) string {
	first, second := a, b
	if bytes.Compare(a, b) > 0 {
		first, second = b, a
	}
	h := sha256.New()
	h.Write([]byte("alcove-safety-v1:"))
	h.Write(first)
	h.Write(second)
	sum := h.Sum(nil)
	code := strings.ToUpper(hex.EncodeToString(sum[:10]))
	return code[0:5] + "-" + code[5:10] + "-" + code[10:15] + "-" + code[15:20]
}
