package auth

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"
)

// AccountVoucher is a desktop's statement that another device (a phone the
// user handed the account to) belongs to the account: it binds that
// device's id and key to the account key, signed by the vouching desktop's
// own device key.
//
// A phone holds no identity provider token, so it cannot prove the account
// to the IdP the way a desktop does (VerifyClaimOwnership). Another desktop
// of the account accepts it instead when the phone proves the account
// secret in the handshake AND the voucher comes from a desktop that desktop
// already trusts with full control, which could drive it anyway: the
// voucher adds no access an attacker holding such a desktop would not
// already have. It carries no reusable credential.
type AccountVoucher struct {
	AccountKey   string    `json:"accountKey"`
	DeviceID     string    `json:"deviceId"`
	DevicePubKey string    `json:"devicePubKey"` // base64 Ed25519
	VoucherID    string    `json:"voucherId"`
	VoucherKey   string    `json:"voucherKey"` // base64 Ed25519
	IssuedAt     time.Time `json:"issuedAt"`
	Signature    string    `json:"signature"` // base64, by VoucherKey
}

func voucherPayload(v AccountVoucher) []byte {
	return fmt.Appendf([]byte("alcove-voucher-v1|"), "%s%d",
		lengthPrefixed(v.AccountKey, v.DeviceID, v.DevicePubKey, v.VoucherID, v.VoucherKey), v.IssuedAt.Unix())
}

// SignVoucher vouches, as the device holding priv, that device deviceID
// with key pub belongs to accountKey.
func SignVoucher(accountKey, deviceID string, pub ed25519.PublicKey, voucherID string, priv ed25519.PrivateKey) AccountVoucher {
	v := AccountVoucher{
		AccountKey:   accountKey,
		DeviceID:     deviceID,
		DevicePubKey: base64.StdEncoding.EncodeToString(pub),
		VoucherID:    voucherID,
		VoucherKey:   base64.StdEncoding.EncodeToString(priv.Public().(ed25519.PublicKey)),
		IssuedAt:     time.Now().UTC().Truncate(time.Second),
	}
	v.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, voucherPayload(v)))
	return v
}

// VerifyVoucher checks that v is signed by its voucher key and binds
// deviceID/pub to accountKey. Whether the voucher is trusted is the
// caller's decision.
func VerifyVoucher(v AccountVoucher, accountKey, deviceID string, pub ed25519.PublicKey) (voucherKey ed25519.PublicKey, err error) {
	if v.AccountKey != accountKey || accountKey == "" {
		return nil, errors.New("voucher is for another account")
	}
	if v.DeviceID != deviceID || strings.TrimSpace(deviceID) == "" {
		return nil, errors.New("voucher is for another device")
	}
	if p, err := base64.StdEncoding.DecodeString(v.DevicePubKey); err != nil || string(p) != string(pub) {
		return nil, errors.New("voucher is for another key")
	}
	k, err := base64.StdEncoding.DecodeString(v.VoucherKey)
	if err != nil || len(k) != ed25519.PublicKeySize {
		return nil, errors.New("malformed voucher key")
	}
	sig, err := base64.StdEncoding.DecodeString(v.Signature)
	if err != nil || len(sig) != ed25519.SignatureSize || !ed25519.Verify(k, voucherPayload(v), sig) {
		return nil, errors.New("invalid voucher signature")
	}
	return ed25519.PublicKey(k), nil
}
