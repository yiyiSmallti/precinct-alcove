package hostlink

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
)

// releaseKey is updates.publicKey of mygo.json: a host package is signed with
// the key of the desktop's updates, so a mirror can serve packages but not
// change them.
const releaseKey = "FCP9MQiqlsoVRrTUToEOlzaXRcdxfUT46kISENaGaL0="

// signedDigest covers the package's SHA256SUMS line. With the name in it, an
// old package cannot be passed off as another version or platform.
func signedDigest(a Asset) []byte {
	sum := sha256.Sum256([]byte(strings.ToLower(a.Sum) + "  " + a.Name + "\n"))
	return sum[:]
}

// SignAsset is the contents of <package>.sig.
func SignAsset(key ed25519.PrivateKey, a Asset) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(key, signedDigest(a))) + "\n"
}

// ReleaseSigner reads the private key of the desktop's updates, which must
// belong to the public key this build trusts.
func ReleaseSigner(text string) (ed25519.PrivateKey, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(text))
	if err != nil || len(b) != ed25519.PrivateKeySize {
		return nil, errors.New("invalid update private key")
	}
	key := ed25519.PrivateKey(b)
	if base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)) != releaseKey {
		return nil, errors.New("the update private key does not match updates.publicKey of mygo.json")
	}
	return key, nil
}

func (r Releases) verify(a Asset, signature string) error {
	key := r.Key
	if key == nil {
		key, _ = base64.StdEncoding.DecodeString(releaseKey)
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(signature))
	if err != nil || len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, signedDigest(a), sig) {
		return errors.New(a.Name + " 的签名不对，已拒绝使用")
	}
	return nil
}
