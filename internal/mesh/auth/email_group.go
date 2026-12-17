package auth

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// EmailGroupSecret is the account group secret S the email auth service
// issues to a device of an email account (services/signal/PROTOCOL.md
// §8.1.1): the same S for every device of the account, signed by the
// issuer for this device like its attestation.
type EmailGroupSecret struct {
	Kid       string `json:"kid"`
	Secret    []byte `json:"secret"`
	IssuedAt  int64  `json:"issuedAt"`
	Signature string `json:"signature"`
}

// ErrEmailGroupUnavailable is returned when the auth service issues no
// group secrets (it answers 503): the account group is off for email
// accounts until it does.
var ErrEmailGroupUnavailable = errors.New("email auth service issues no group secrets")

// EmailGroupPayload is what the issuer signs for one group secret.
func EmailGroupPayload(issuer, accountKey, deviceID, devicePubKey string, g EmailGroupSecret) []byte {
	h := sha256.Sum256(g.Secret)
	return fmt.Appendf(nil, "alcove-email-group-v1|%s|%s|%s|%s|%s|%s|%d",
		strings.TrimRight(strings.TrimSpace(issuer), "/"), accountKey, deviceID, devicePubKey, g.Kid, hex.EncodeToString(h[:]), g.IssuedAt)
}

// VerifyEmailGroupSecrets keeps the entries of list that are signed by
// issuer for this device and account, in order (the current key first).
// An entry that fails is dropped, not fatal.
func VerifyEmailGroupSecrets(ctx context.Context, list []EmailGroupSecret, issuer, accountKey, deviceID string, pub ed25519.PublicKey, httpClient *http.Client) ([]EmailGroupSecret, error) {
	if len(list) == 0 {
		return nil, nil
	}
	iss := strings.TrimRight(strings.TrimSpace(issuer), "/")
	keys, err := resolveIssuerPubKeys(ctx, iss, httpClient)
	if err != nil {
		return nil, err
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	var out []EmailGroupSecret
	seen := map[string]bool{}
	for _, g := range list {
		if len(g.Secret) != 32 || g.Kid == "" || seen[g.Kid] {
			continue
		}
		sig, err := base64.StdEncoding.DecodeString(g.Signature)
		if err != nil || len(sig) != ed25519.SignatureSize {
			continue
		}
		payload := EmailGroupPayload(iss, accountKey, deviceID, pubB64, g)
		for _, k := range keys {
			if ed25519.Verify(k, payload, sig) {
				out = append(out, g)
				seen[g.Kid] = true
				break
			}
		}
	}
	return out, nil
}

// EmailGroupFetchPayload is what a device signs to fetch its group secrets.
func EmailGroupFetchPayload(issuer, deviceID string, ts int64) []byte {
	return fmt.Appendf(nil, "alcove-email-group-fetch-v1|%s|%s|%d", strings.TrimRight(strings.TrimSpace(issuer), "/"), deviceID, ts)
}

// FetchEmailGroupSecrets asks the email auth service that issued att for
// the account's group secrets, proving the device with priv, and returns
// the verified ones. ErrEmailGroupUnavailable when the service issues none.
func FetchEmailGroupSecrets(ctx context.Context, att *DeviceAttestation, priv ed25519.PrivateKey, httpClient *http.Client) ([]EmailGroupSecret, error) {
	if att == nil {
		return nil, errors.New("missing device attestation")
	}
	issuer := strings.TrimRight(strings.TrimSpace(att.Issuer), "/")
	ts := time.Now().Unix()
	body, _ := json.Marshal(map[string]any{
		"attestation": att,
		"ts":          ts,
		"signature":   base64.StdEncoding.EncodeToString(ed25519.Sign(priv, EmailGroupFetchPayload(issuer, att.DeviceID, ts))),
	})
	client := httpClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	path := "/v1/email/group-secret"
	if att.Federated {
		if issuer != ResolvedEmailAuthEndpoint("") {
			return nil, errors.New("unexpected account issuer")
		}
		path = "/v1/account/group-secret"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, issuer+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusServiceUnavailable:
		return nil, ErrEmailGroupUnavailable
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("fetch group secrets: HTTP %d", resp.StatusCode)
	}
	var out struct {
		AccountKey   string             `json:"accountKey"`
		GroupSecrets []EmailGroupSecret `json:"groupSecrets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out); err != nil {
		return nil, err
	}
	pub := priv.Public().(ed25519.PublicKey)
	got, err := VerifyEmailGroupSecrets(ctx, out.GroupSecrets, issuer, att.AccountKey, att.DeviceID, pub, httpClient)
	if err != nil {
		return nil, err
	}
	if len(got) == 0 {
		return nil, ErrEmailGroupUnavailable
	}
	return got, nil
}
