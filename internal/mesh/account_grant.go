package mesh

import (
	"crypto/ed25519"
	"crypto/subtle"
	"errors"
	"fmt"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/auth"
	meshcrypto "github.com/yiyiSmallti/precinct-alcove/internal/mesh/crypto"
)

// A phone has no account sign-in of its own. Once it is paired with a
// desktop, the user can hand it that desktop's account ("把我的账号给这部
// 手机"): the phone then fetches an AccountGrant over its E2EE session,
// keeps it, lists the account's other desktops in the group (§8) and
// connects to them without scanning their codes. Those desktops accept it
// through acceptVouched.

// MethodAccountGrant is the RPC a paired phone calls to fetch its grant.
const MethodAccountGrant = "mesh.accountGrant"

// AccountGrant is what a desktop hands a phone it was told to give the
// account: the account (no IdP token), the account secret S and a voucher
// for the phone's key.
type AccountGrant struct {
	Granted bool `json:"granted"`
	// Reason says why there is no grant (not granted, no account, no S).
	Reason     string `json:"reason,omitempty"`
	Provider   string `json:"provider,omitempty"`
	Issuer     string `json:"issuer,omitempty"`
	Subject    string `json:"subject,omitempty"`
	Display    string `json:"display,omitempty"`
	AccountKey string `json:"accountKey,omitempty"`
	// Secret is the handshake's account proof secret (the trust
	// passphrase's, or the account's current S without one).
	Secret []byte `json:"secret,omitempty"`
	// GroupSecrets are the account group's S values, current first, to
	// list the account's desktops with.
	GroupSecrets [][]byte             `json:"groupSecrets,omitempty"`
	Voucher      *auth.AccountVoucher `json:"voucher,omitempty"`
}

// GrantAccount records whether the user handed this desktop's account to
// the paired phone deviceID. Taking it back stops further grants; desktops
// that already accepted the phone keep it until it is removed there.
func (m *Manager) GrantAccount(deviceID string, on bool) error {
	p, ok, err := m.Peers.Get(deviceID)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("设备不在信任列表中")
	}
	if on && !p.ControllerOnly {
		return errors.New("只能把账号交给手机")
	}
	if err := m.Peers.SetAccountGranted(deviceID, on); err != nil {
		return err
	}
	m.mu.Lock()
	for _, s := range m.inbound[deviceID] {
		s.peer.AccountGranted = on
	}
	m.mu.Unlock()
	m.notifyPeersChanged()
	return nil
}

// accountGrantFor answers MethodAccountGrant for peer.
func (m *Manager) accountGrantFor(peer TrustedPeer) AccountGrant {
	if !peer.AccountGranted || !peer.ControllerOnly {
		return AccountGrant{Reason: "还没在电脑上把账号交给这部手机：在电脑的「已信任设备」里点这部手机旁的「把我的账号给这部手机」"}
	}
	b := m.AccountBinding()
	if b == nil {
		return AccountGrant{Reason: "这台电脑没有登录账号"}
	}
	if ok, why := m.GroupReady(); !ok && m.accountSecretNow() == nil {
		return AccountGrant{Reason: "这台电脑还不能在外网找到同一账号的电脑：" + why}
	}
	secret, groups := m.handshakeSecretNow(), m.groupSecretsNow()
	pub, err := peer.PubKey()
	if err != nil {
		return AccountGrant{Reason: "这部手机的密钥记录无效，请重新配对"}
	}
	v := auth.SignVoucher(b.AccountKey, peer.DeviceID, pub, m.Identity.ID, m.PrivateKey)
	return AccountGrant{
		Granted:      true,
		Provider:     b.Claim.Provider,
		Issuer:       b.Claim.Issuer,
		Subject:      b.Claim.Subject,
		Display:      b.Claim.Display,
		AccountKey:   b.AccountKey,
		Secret:       secret,
		GroupSecrets: groups,
		Voucher:      &v,
	}
}

// acceptVouched decides on a device that presents an account claim with a
// voucher (a phone handed the account). It must have proven the account
// secret in this handshake, signed its own claim, and carry a voucher from
// this desktop or from a desktop this one trusts with full control. The
// directory and the voucher alone never grant trust.
func (m *Manager) acceptVouched(remote meshcrypto.RemotePeer, claim auth.SignedAccountClaim, b *auth.AccountBinding) (TrustedPeer, error) {
	if !remote.AccountVerified {
		return TrustedPeer{}, errors.New("account claim requires zero-knowledge account proof")
	}
	if err := auth.VerifyClaim(claim, remote.DeviceID, remote.PublicKey); err != nil {
		return TrustedPeer{}, fmt.Errorf("account claim not verified: %w", err)
	}
	if claim.AccountKey != b.AccountKey {
		return TrustedPeer{}, errors.New("account claim not verified: account key mismatch")
	}
	vk, err := auth.VerifyVoucher(*claim.Voucher, b.AccountKey, remote.DeviceID, remote.PublicKey)
	if err != nil {
		return TrustedPeer{}, fmt.Errorf("account claim not verified: %w", err)
	}
	if err := m.voucherTrusted(claim.Voucher.VoucherID, vk); err != nil {
		return TrustedPeer{}, err
	}
	peer := makeTrustedPeer(
		m.PrivateKey.Public().(ed25519.PublicKey),
		remote.DeviceID,
		remote.DeviceName,
		remote.PublicKey,
		remote.DirectAddrs,
		m.RelayAddr(),
		claim.Provider,
		claim.Display,
	)
	peer.ControllerOnly = remote.Controller
	if err := m.Peers.Upsert(peer); err != nil {
		return TrustedPeer{}, err
	}
	m.notifyPeersChanged()
	return peer, nil
}

// errVoucherUntrusted is the rejection a phone sees when the desktop that
// vouched for it is not trusted here.
var errVoucherUntrusted = errors.New("voucher from an untrusted device")

// voucherTrusted accepts vouchers by this desktop and by desktops it trusts
// with full control (not phones, not read-only).
func (m *Manager) voucherTrusted(id string, key ed25519.PublicKey) error {
	if id == m.Identity.ID {
		if subtle.ConstantTimeCompare(key, m.PrivateKey.Public().(ed25519.PublicKey)) != 1 {
			return errVoucherUntrusted
		}
		return nil
	}
	p, ok, err := m.Peers.Get(id)
	if err != nil || !ok || p.ControllerOnly || p.Role != RoleFull || m.Peers.IsRevoked(id) {
		return errVoucherUntrusted
	}
	pk, err := p.PubKey()
	if err != nil || subtle.ConstantTimeCompare(pk, key) != 1 {
		return errVoucherUntrusted
	}
	return nil
}
