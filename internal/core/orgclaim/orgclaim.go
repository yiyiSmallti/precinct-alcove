// Package orgclaim reads member claims: what Cloister signs to say which
// organisation and member a device belongs to (Charter ADR 0012 design 8,
// B7; Cloister API 1.12.0 POST /v1/access/member-claim). A claim is
// mc1.<payload>.<sig>: payload is base64url (no padding) of the JSON below,
// sig the Ed25519 signature over "precinct-member-claim/1." + payload by a
// key of the policy snapshot's member_claim_keys.
package orgclaim

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Domain is the prefix of a claim's signed bytes; it keeps them apart from
// an org_token's, which the same organisation key signs.
const Domain = "precinct-member-claim/1."

// Skew is how far apart two clocks may be: a claim is taken from Skew
// before it was issued until Skew after it expires.
const Skew = 2 * time.Minute

// MaxLife is the longest a claim may say it holds (Cloister's
// CLOISTER_MEMBER_CLAIM_TTL_S is at most 7 days).
const MaxLife = 7 * 24 * time.Hour

// Claim is what a member claim says (Cloister's member_claim_payload); Iat
// and Exp are Unix seconds.
type Claim struct {
	V             int    `json:"v"`
	Iss           string `json:"iss"`
	OrgID         string `json:"org_id"`
	OrgUserID     string `json:"org_user_id"`
	DeviceID      string `json:"device_id"`
	MeshDeviceID  string `json:"mesh_device_id"`
	MeshPublicKey string `json:"mesh_public_key"`
	Iat           int64  `json:"iat"`
	Exp           int64  `json:"exp"`
}

// Errors Verify reports.
var (
	ErrMalformed = errors.New("not a member claim")
	ErrSignature = errors.New("member claim not signed by the organisation")
	ErrExpired   = errors.New("member claim expired or not yet valid")
)

// Verify checks token's signature with one of keys and that now falls in
// its life, and returns what it says. It does not check whom it is for:
// the caller compares the organisation, the member and the mesh identity.
func Verify(token string, keys []ed25519.PublicKey, now time.Time) (Claim, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[0] != "mc1" || parts[1] == "" {
		return Claim{}, ErrMalformed
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sig) != ed25519.SignatureSize {
		return Claim{}, ErrMalformed
	}
	msg := []byte(Domain + parts[1])
	signed := false
	for _, k := range keys {
		if len(k) == ed25519.PublicKeySize && ed25519.Verify(k, msg, sig) {
			signed = true
			break
		}
	}
	if !signed {
		return Claim{}, ErrSignature
	}
	body, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return Claim{}, ErrMalformed
	}
	var c Claim
	if json.Unmarshal(body, &c) != nil || c.V != 1 || c.Iss != "cloister" || c.OrgID == "" || c.OrgUserID == "" || c.MeshDeviceID == "" {
		return Claim{}, ErrMalformed
	}
	iat, exp := time.Unix(c.Iat, 0), time.Unix(c.Exp, 0)
	if !exp.After(iat) || exp.Sub(iat) > MaxLife || now.Before(iat.Add(-Skew)) || !now.Before(exp.Add(Skew)) {
		return Claim{}, ErrExpired
	}
	return c, nil
}
