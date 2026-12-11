package mesh

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/auth"
	"log"
	"strings"
	"time"
)

// The account group (services/signal/PROTOCOL.md §8): desktops signed in to
// the same account with the same trust passphrase list themselves under a
// group id derived from the account secret, with a card sealed so only the
// account's devices can read it (device id, name, public key). Another
// device of the account lists the group and punches or relays to a member
// as if it had scanned its pairing code; the member still decides in the
// handshake whether to trust it (same-account auto-trust, the account
// proof). The service is only a directory: it can hide or drop members,
// never make a stranger trusted.

const (
	groupCardMax     = 512
	groupListTimeout = 10 * time.Second
)

// groupKeys are what the account secret S derives (§8.2).
type groupKeys struct {
	gid      string // hex(SHA256(L("group") ‖ S))
	groupKey []byte // SHA256(L("group-auth") ‖ S), given to the service
	sealKey  []byte // SHA256(L("group-seal") ‖ S), never given to it
}

func deriveGroupKeys(secret []byte) groupKeys {
	return groupKeys{
		gid:      hex.EncodeToString(sha256Of(signalLabel("group"), secret)),
		groupKey: sha256Of(signalLabel("group-auth"), secret),
		sealKey:  sha256Of(signalLabel("group-seal"), secret),
	}
}

// listProof is HMAC(groupKey, L("list") ‖ nonce).
func (k groupKeys) listProof(nonce []byte) []byte {
	mac := hmac.New(sha256.New, k.groupKey)
	mac.Write(signalLabel("list"))
	mac.Write(nonce)
	return mac.Sum(nil)
}

// groupCard is a member's card, sealed.
type groupCard struct {
	V        int    `json:"v"`
	DeviceID string `json:"deviceId"`
	Name     string `json:"name"`
	Pub      []byte `json:"pub"`
	TS       int64  `json:"ts"`
}

func (k groupKeys) cardAAD(rid string) []byte {
	return append(append(signalLabel("card"), k.gid...), rid...)
}

// sealCard seals a card for the member rid; iv nil means random.
func (k groupKeys) sealCard(rid string, card groupCard, iv []byte) ([]byte, error) {
	plain, err := json.Marshal(card)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(k.sealKey)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if iv == nil {
		iv = make([]byte, gcm.NonceSize())
		_, _ = rand.Read(iv)
	}
	out := gcm.Seal(append([]byte(nil), iv...), iv, plain, k.cardAAD(rid))
	if len(out) > groupCardMax {
		return nil, errors.New("card too large")
	}
	return out, nil
}

var errBadCard = errors.New("card does not open or does not match its rid")

// openCard opens member rid's card and checks that rid is the one its
// public key derives: a card moved to another member's rid, sealed under
// another secret, or carrying a key that is not the member's is refused.
func (k groupKeys) openCard(rid string, sealed []byte) (groupCard, error) {
	var c groupCard
	if len(sealed) < 12+16 || len(sealed) > groupCardMax {
		return c, errBadCard
	}
	block, err := aes.NewCipher(k.sealKey)
	if err != nil {
		return c, errBadCard
	}
	gcm, _ := cipher.NewGCM(block)
	plain, err := gcm.Open(nil, sealed[:12], sealed[12:], k.cardAAD(rid))
	if err != nil || json.Unmarshal(plain, &c) != nil {
		return groupCard{}, errBadCard
	}
	if c.V != 1 || c.DeviceID == "" || len(c.Pub) != ed25519.PublicKeySize || deriveSignalKeys(c.Pub).rid != rid {
		return groupCard{}, errBadCard
	}
	return c, nil
}

// groupEndpoint is "<base>/v1/group?gid=<gid>".
func groupEndpoint(base, gid string) string {
	e := signalEndpoint(base, "group", "")
	return strings.TrimSuffix(e, "?rid=") + "?gid=" + gid
}

// AccountSecretSource is where the account group's secret S comes from
// (§8.1): an email account takes the secrets the email auth service issues
// (emailGroupSecret), any other account the one derived from the trust
// passphrase (passphraseSecret).
type AccountSecretSource interface {
	// AccountSecrets returns the S values for the account bound now, the
	// current one first (more than one only while the auth service rotates
	// its key), or nil.
	AccountSecrets() [][]byte
}

// passphraseSecret is S = auth.DeriveAccountSecret(AccountKey, trust
// passphrase), kept in memory since BindAccount.
type passphraseSecret struct{ m *Manager }

func (p passphraseSecret) AccountSecrets() [][]byte {
	if s := p.m.passphraseSecretNow(); s != nil {
		return [][]byte{s}
	}
	return nil
}

func (m *Manager) passphraseSecretNow() []byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.binding == nil || len(m.accountSecret) == 0 {
		return nil
	}
	return append([]byte(nil), m.accountSecret...)
}

// secretSource is where this account's S comes from.
func (m *Manager) secretSource() AccountSecretSource {
	if b := m.AccountBinding(); b != nil && b.Provider == auth.ProviderEmail {
		return emailGroupSecret{m}
	}
	return passphraseSecret{m}
}

// groupSecretsNow are the account's S values, current first, or nil.
func (m *Manager) groupSecretsNow() [][]byte {
	if m.AccountBinding() == nil {
		return nil
	}
	return m.secretSource().AccountSecrets()
}

// accountSecretNow is the account's current S, or nil (no account, or no
// secret for it).
func (m *Manager) accountSecretNow() []byte {
	if all := m.groupSecretsNow(); len(all) > 0 {
		return all[0]
	}
	return nil
}

// handshakeSecretNow is the secret the handshake's account proof uses:
// the trust passphrase's when there is one (§8.1 keeps it there), else the
// account's current S, so an email account without a passphrase still has
// one.
func (m *Manager) handshakeSecretNow() []byte {
	if s := m.passphraseSecretNow(); s != nil {
		return s
	}
	return m.accountSecretNow()
}

// GroupSecretReady reports whether the account has the secret the group
// needs, so all that may be missing is the outside switch.
func (m *Manager) GroupSecretReady() bool { return m.accountSecretNow() != nil }

// GroupReady reports whether this device can use the account group: an
// account bound with a trust passphrase, and the outside switch on.
func (m *Manager) GroupReady() (ready bool, why string) {
	switch {
	case m.AccountBinding() == nil:
		return false, "登录账号后，同一账号的电脑能在外网互相找到"
	case m.accountSecretNow() == nil && m.AccountBinding().Provider == auth.ProviderEmail:
		return false, "邮箱认证服务暂时没有发组秘密，同一账号的电脑暂时不能在外网互相找到；配过对的设备照常能连"
	case m.accountSecretNow() == nil:
		return false, "设一个信任口令才能在外网找到你的其他设备：在「账号绑定」里解除绑定，重新绑定时填上信任口令（每台设备填同一个）"
	case !m.PunchEnabled():
		return false, "打开上面的「通过 Alcove 服务从外网连接」后，同一账号的电脑能在外网互相找到"
	}
	return true, ""
}

// sendGroup lists this desktop in its account's group on the registered
// signaling connection, if it has an account secret.
func (m *Manager) sendGroup(ws *wsConn, keys signalKeys) {
	secret := m.accountSecretNow()
	if secret == nil {
		m.setGroupState("")
		return
	}
	gk := deriveGroupKeys(secret)
	card, err := gk.sealCard(keys.rid, groupCard{
		V: 1, DeviceID: m.Identity.ID, Name: m.Identity.Device,
		Pub: m.PrivateKey.Public().(ed25519.PublicKey), TS: time.Now().Unix(),
	}, nil)
	if err != nil {
		log.Printf("mesh group: %v", err)
		return
	}
	if err := ws.send(sigMsg{T: "group", GID: gk.gid, GroupKey: gk.groupKey, Card: card}); err != nil {
		return
	}
	m.setGroupState("listing")
}

// groupReply takes the service's answer to sendGroup.
func (m *Manager) groupReply(msg sigMsg) {
	switch {
	case msg.OK != nil && *msg.OK:
		m.setGroupState("listed")
	case msg.Code == "conflict":
		log.Printf("mesh group: conflict: another device of the account uses a different trust passphrase")
		m.setGroupState("conflict")
	case msg.Code == "full":
		m.setGroupState("full")
	default:
		m.setGroupState("failed")
	}
}

func (m *Manager) setGroupState(st string) {
	m.mu.Lock()
	changed := m.punch.group != st
	m.punch.group = st
	m.mu.Unlock()
	if changed {
		m.notifyPeersChanged()
	}
}

// groupNote words the group state for the punch row ("" for nothing to
// say).
func groupNote(st string) string {
	switch st {
	case "listed":
		return "已在账号里登记：同一账号的设备能在外网找到这台电脑"
	case "conflict":
		return "没能在账号里登记：同一账号的另一台电脑用的信任口令不一样，请在每台设备上用同一个口令"
	case "full":
		return "没能在账号里登记：这个账号已经有 16 台电脑在线"
	case "failed":
		return "没能在账号里登记"
	}
	return ""
}

// GroupDevice is a desktop of this account the group lists online now.
type GroupDevice struct {
	DeviceID  string
	Name      string
	PublicKey string // base64
	// Trusted: already a trusted peer here (Connect it as usual).
	Trusted bool
}

// ListGroupDevices asks the signaling service which desktops of this
// account are online now. Cards that do not open or do not match their
// rid are skipped, and so is this device.
func (m *Manager) ListGroupDevices(ctx context.Context) ([]GroupDevice, error) {
	if ok, why := m.GroupReady(); !ok {
		return nil, errors.New(why)
	}
	// While the auth service rotates its key there are two groups: list
	// both, merged by rid, so desktops not moved over yet are found too.
	seen := map[string]bool{}
	var out []GroupDevice
	for i, secret := range m.groupSecretsNow() {
		got, err := m.listGroup(ctx, deriveGroupKeys(secret))
		if err != nil {
			if i == 0 {
				return nil, err
			}
			continue
		}
		for _, g := range got {
			if !seen[g.rid] {
				seen[g.rid] = true
				out = append(out, g.GroupDevice)
			}
		}
	}
	return out, nil
}

type listedDevice struct {
	GroupDevice
	rid string
}

// listGroup lists one group at the signaling service.
func (m *Manager) listGroup(ctx context.Context, gk groupKeys) ([]listedDevice, error) {
	ctx, cancel := context.WithTimeout(ctx, groupListTimeout+5*time.Second)
	defer cancel()
	ws, err := dialSignal(ctx, groupEndpoint(m.SignalURL(), gk.gid))
	if err != nil {
		return nil, &PunchError{Kind: PunchUnreachable, Err: err}
	}
	defer ws.close()
	hello, err := ws.recv(8 * time.Second)
	if err != nil || hello.T != "hello" || len(hello.Nonce) != 32 {
		return nil, &PunchError{Kind: PunchUnreachable, Err: err}
	}
	if err := ws.send(sigMsg{T: "list", Proof: gk.listProof(hello.Nonce)}); err != nil {
		return nil, &PunchError{Kind: PunchUnreachable, Err: err}
	}
	reply, err := ws.recv(groupListTimeout)
	if err != nil {
		return nil, &PunchError{Kind: PunchUnreachable, Err: err}
	}
	switch reply.T {
	case "members":
	case "error":
		if reply.Code == "unavailable" {
			return nil, nil // no group, nobody in it, or not ours: the same
		}
		return nil, fmt.Errorf("账号目录：%s", describeSignalError(&signalCodeError{code: reply.Code}))
	default:
		return nil, &PunchError{Kind: PunchUnreachable, Err: errors.New("unexpected " + reply.T)}
	}
	self := deriveSignalKeys(m.PrivateKey.Public().(ed25519.PublicKey)).rid
	var out []listedDevice
	for _, mem := range reply.Members {
		if mem.RID == self {
			continue
		}
		card, err := gk.openCard(mem.RID, mem.Card)
		if err != nil || card.DeviceID == m.Identity.ID {
			continue
		}
		d := GroupDevice{DeviceID: card.DeviceID, Name: card.Name, PublicKey: base64.StdEncoding.EncodeToString(card.Pub)}
		if m.Peers != nil {
			if p, ok, _ := m.Peers.Get(card.DeviceID); ok && p.PublicKey == d.PublicKey {
				d.Trusted = true
			}
		}
		out = append(out, listedDevice{d, mem.RID})
	}
	return out, nil
}

// ConnectGroupDevice connects to a desktop the account group listed: a
// trusted one as usual (through the signaling service when its addresses
// do not answer); another in the account mode of the handshake, where both
// sides prove the account (requireAccountProof) and the other desktop
// decides whether to trust this one. It is saved as trusted on success.
func (m *Manager) ConnectGroupDevice(ctx context.Context, d GroupDevice) (*RemoteClient, error) {
	b := m.AccountBinding()
	if b == nil {
		return nil, errors.New("尚未绑定身份账号")
	}
	pub, err := base64.StdEncoding.DecodeString(d.PublicKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return nil, errors.New("目标设备公钥无效")
	}
	signal := m.SignalURL()
	if p, ok, _ := m.Peers.Get(d.DeviceID); ok && p.PublicKey == d.PublicKey {
		if p.Signal != signal {
			p.Signal = signal
			_ = m.Peers.Upsert(*p)
		}
		return m.Connect(ctx, d.DeviceID)
	}
	if m.Peers.IsRevoked(d.DeviceID) {
		return nil, errors.New("这台设备的信任已被撤销，需要重新扫码配对")
	}
	rc, err := m.dialAndHandshake(ctx, d.DeviceID, nil, m.RelayAddr(), signal, "", ed25519.PublicKey(pub), true)
	if err != nil {
		return nil, err
	}
	peer := makeTrustedPeer(
		m.PrivateKey.Public().(ed25519.PublicKey),
		rc.DeviceID,
		rc.DeviceName,
		rc.sc.Peer().PublicKey,
		rc.sc.Peer().DirectAddrs,
		m.RelayAddr(),
		b.Provider,
		b.Display,
	)
	peer.Signal = signal
	_ = m.Peers.ClearRevoked(rc.DeviceID)
	if err := m.Peers.Upsert(peer); err != nil {
		_ = rc.Close()
		return nil, err
	}
	if err := m.storeOutbound(rc); err != nil {
		return nil, err
	}
	m.notifyPeersChanged()
	return rc, nil
}

// reregisterPunch restarts a running registration (the account changed:
// the group must follow; leaving one has no message of its own, a new
// registration drops the old membership).
func (m *Manager) reregisterPunch() {
	m.mu.Lock()
	run := m.punch.running
	m.mu.Unlock()
	if run != nil {
		go m.restartPunch(run)
	}
}
