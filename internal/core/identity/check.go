package identity

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
)

// CheckKey reports whether EnsureKey would take the identity at identityPath
// with these secrets. It changes nothing; an identity without a key, or none
// at all, is fine.
func CheckKey(identityPath, fallbackPath string, secrets SecretStore) error {
	b, err := os.ReadFile(identityPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var id Identity
	if err = json.Unmarshal(b, &id); err != nil {
		return fmt.Errorf("identity file %s is damaged: %w", identityPath, err)
	}
	_, err = loadPrivateKey(fallbackPath, secrets)
	if errors.Is(err, os.ErrNotExist) && id.PublicKey == "" {
		return nil
	}
	return err
}
