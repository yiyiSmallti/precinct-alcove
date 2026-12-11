package mesh

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/auth"
	meshcrypto "github.com/yiyiSmallti/precinct-alcove/internal/mesh/crypto"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/signaltest"
)

// PROTOCOL.md §12: the account group's derivations, the list proof and a
// sealed card.
func TestGroupVectors(t *testing.T) {
	gk := deriveGroupKeys(bytes.Repeat([]byte{0x42}, 32))
	check := func(name, got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("%s = %s, want %s", name, got, want)
		}
	}
	check("gid", gk.gid, "fa842a9b657ac16e3783caea0a799378591c87148329120da2611a6c4717fc52")
	check("groupKey", hex.EncodeToString(gk.groupKey), "46a5c777599b58c57e5cf4baab05349384adc187a85cc6ac660668d9daece472")
	check("groupSealKey", hex.EncodeToString(gk.sealKey), "4985842dc1b1ede5b9cc47fc77093155338ca2a92da553a1fe213db20ec8535e")
	check("list proof", hex.EncodeToString(gk.listProof(bytes.Repeat([]byte{0xaa}, 32))), "7d70750c866e862336fc3d04a1c3da3eda60175fc1a0ca74c51044439476cb6e")

	seed, _ := hex.DecodeString("0102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f20")
	pub := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	rid := deriveSignalKeys(pub).rid
	card := groupCard{V: 1, DeviceID: "3f2a9c1e5b7d40a8b6e1c2d3f4a5b6c7", Name: "Studio Mac", Pub: pub, TS: 1765324800}
	sealed, err := gk.sealCard(rid, card, bytes.Repeat([]byte{0x0c}, 12))
	if err != nil {
		t.Fatal(err)
	}
	const want = "DAwMDAwMDAwMDAwModbl8oy+n0LjlBVKZ3+Habr8zgQiaBIL4lDFFQWLU0/fTjDrB05lFBr7MhE4lRzuv/JbyECpqMX+zurpMWu0V/UWGpJ8se+6YrrTtlsOSUIXwjsnTKrPBSiGw5tMnGcMpYLx1OyB07p8Moga7xYCkMpznQNu98juwhLVwPtReVlx4O0fs0i/kotNPC2vk4TF3ZGPVv9QHuS3RkYU9wk="
	check("card", base64.StdEncoding.EncodeToString(sealed), want)
	got, err := gk.openCard(rid, sealed)
	if err != nil || got.Name != "Studio Mac" || got.DeviceID != card.DeviceID {
		t.Fatalf("open: %+v %v", got, err)
	}
	if !strings.HasSuffix(groupEndpoint("https://s.example.com/", gk.gid), "/v1/group?gid="+gk.gid) ||
		!strings.HasPrefix(groupEndpoint("https://s.example.com/", gk.gid), "wss://s.example.com/") {
		t.Fatalf("endpoint %s", groupEndpoint("https://s.example.com/", gk.gid))
	}
}

// A card is refused when it is moved to another member's rid, sealed under
// another account's secret, or names a key whose rid is not the member's.
func TestGroupCardForgeries(t *testing.T) {
	gk := deriveGroupKeys(bytes.Repeat([]byte{0x42}, 32))
	other := deriveGroupKeys(bytes.Repeat([]byte{0x43}, 32))
	pubA := invPub(invKey(t))
	pubB := invPub(invKey(t))
	ridA, ridB := deriveSignalKeys(pubA).rid, deriveSignalKeys(pubB).rid
	cardA := groupCard{V: 1, DeviceID: "a", Name: "A", Pub: pubA, TS: time.Now().Unix()}

	good, _ := gk.sealCard(ridA, cardA, nil)
	if _, err := gk.openCard(ridA, good); err != nil {
		t.Fatalf("good card: %v", err)
	}
	if _, err := gk.openCard(ridB, good); err == nil {
		t.Fatal("card moved to another rid opened")
	}
	foreign, _ := other.sealCard(ridA, cardA, nil)
	if _, err := gk.openCard(ridA, foreign); err == nil {
		t.Fatal("card sealed under another secret opened")
	}
	// Sealed right, for rid B, but carrying A's key: the rid check refuses.
	lying, _ := gk.sealCard(ridB, cardA, nil)
	if _, err := gk.openCard(ridB, lying); err == nil {
		t.Fatal("card whose key is not its rid's opened")
	}
}

// groupWorld is an account's desktops with the outside switch on: a host
// listed in the group, and devices of the same (or another) account.
type groupWorld struct {
	sig  *signaltest.Server
	stun *signaltest.STUN
	idp  *httptest.Server
}

func newGroupWorld(t *testing.T) *groupWorld {
	t.Helper()
	w := &groupWorld{sig: signaltest.Start()}
	t.Cleanup(w.sig.Close)
	var err error
	if w.stun, err = signaltest.StartSTUN(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.stun.Close)
	w.idp = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/user" {
			http.NotFound(rw, r)
			return
		}
		switch r.Header.Get("Authorization") {
		case "Bearer tok-host", "Bearer tok-lap":
			_, _ = rw.Write([]byte(`{"id":583231,"login":"u"}`))
		default:
			rw.WriteHeader(http.StatusUnauthorized)
		}
	}))
	t.Cleanup(w.idp.Close)
	return w
}

// device makes a manager signed in to the test account with passphrase
// pass ("" for none), the outside switch on; started ones listen on
// loopback and register.
func (w *groupWorld) device(t *testing.T, id, tok, pass string, start bool) *Manager {
	t.Helper()
	m, _ := newInvManager(t, id)
	key := auth.AccountKeyFor("github", w.idp.URL, "583231")
	m.binding = &auth.AccountBinding{Provider: "github", Issuer: w.idp.URL, Subject: "583231", Display: "u",
		AccountKey: key, AutoTrustSameAccount: true,
		Claim: auth.SignClaim("github", w.idp.URL, "583231", "u", m.Identity.ID, m.PrivateKey)}
	m.accountSecret = auth.DeriveAccountSecret(key, pass)
	m.accountProof = accountProof{Token: tok}
	m.punch.stun = w.stun.Addr
	m.ConfigurePunch(true, w.sig.URL)
	if start {
		m.listenAddr = "127.0.0.1:0"
		if err := m.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(m.Close)
	return m
}

func waitGroupListed(t *testing.T, m *Manager) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(m.PunchStatus().Group, "已在账号里登记") {
		if time.Now().After(deadline) {
			t.Fatalf("never listed in the group: %+v", m.PunchStatus())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A device of the account finds the host in the group, without a pairing
// code or an address, and connects through the punch in the account mode
// of the handshake; both end up trusting each other.
func TestGroupDiscoverAndConnect(t *testing.T) {
	w := newGroupWorld(t)
	host := w.device(t, "host", "tok-host", "dragon42", true)
	waitGroupListed(t, host)
	lap := w.device(t, "lap", "tok-lap", "dragon42", false)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	list, err := lap.ListGroupDevices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].DeviceID != "host" || list[0].Trusted {
		t.Fatalf("listing %+v", list)
	}
	// The host does not list itself.
	if own, _ := host.ListGroupDevices(ctx); len(own) != 0 {
		t.Fatalf("host lists %+v", own)
	}

	rc, err := lap.ConnectGroupDevice(ctx, list[0])
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if rc.Transport != TransportPunched {
		t.Fatalf("transport %s, want punched (no address was known)", rc.Transport)
	}
	if p, ok, _ := lap.Peers.Get("host"); !ok || p.Signal != w.sig.URL {
		t.Fatalf("lap's record of host: %+v", p)
	}
	if _, ok, _ := host.Peers.Get("lap"); !ok {
		t.Fatal("host did not trust lap")
	}
	if list, _ := lap.ListGroupDevices(ctx); len(list) != 1 || !list[0].Trusted {
		t.Fatalf("after connecting: %+v", list)
	}

	// Leaving: the host turns the switch off and drops out of the group.
	host.ConfigurePunch(false, "")
	deadline := time.Now().Add(5 * time.Second)
	for len(w.sig.GroupMembers(deriveGroupKeys(host.accountSecretNow()).gid)) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("host still listed with the switch off")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The directory never grants trust: a device that knows the host's card
// but not the account (another passphrase) fails the account proof, and
// the host trusts nothing. Cards the service forges are skipped.
func TestGroupDirectoryGrantsNoTrust(t *testing.T) {
	w := newGroupWorld(t)
	host := w.device(t, "host", "tok-host", "dragon42", true)
	waitGroupListed(t, host)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Another passphrase is another group: nothing listed.
	eve := w.device(t, "eve", "tok-lap", "dragon43", false)
	if list, err := eve.ListGroupDevices(ctx); err != nil || len(list) != 0 {
		t.Fatalf("other passphrase lists %+v %v", list, err)
	}
	// Even handed the host's card, the handshake's account proof fails.
	d := GroupDevice{DeviceID: "host", Name: "host", PublicKey: base64.StdEncoding.EncodeToString(invPub(host.PrivateKey))}
	if _, err := eve.ConnectGroupDevice(ctx, d); err == nil {
		t.Fatal("connected without the account's passphrase")
	}
	if _, ok, _ := host.Peers.Get("eve"); ok {
		t.Fatal("host trusted a device that failed the account proof")
	}

	// A lying service adds forged members: skipped.
	gk := deriveGroupKeys(host.accountSecretNow())
	fake := invPub(invKey(t))
	fakeRID := deriveSignalKeys(fake).rid
	other := deriveGroupKeys(bytes.Repeat([]byte{7}, 32))
	forged, _ := other.sealCard(fakeRID, groupCard{V: 1, DeviceID: "ghost", Name: "ghost", Pub: fake, TS: 1}, nil)
	w.sig.PutMember(gk.gid, fakeRID, forged)
	hostRID := deriveSignalKeys(invPub(host.PrivateKey)).rid
	moved, _ := gk.sealCard(hostRID, groupCard{V: 1, DeviceID: "ghost2", Name: "ghost2", Pub: fake, TS: 1}, nil)
	w.sig.PutMember(gk.gid, deriveSignalKeys(invPub(invKey(t))).rid, moved)
	lap := w.device(t, "lap", "tok-lap", "dragon42", false)
	list, err := lap.ListGroupDevices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].DeviceID != "host" {
		t.Fatalf("forged members listed: %+v", list)
	}
}

// What the group needs, said plainly: an account, a trust passphrase, the
// switch.
func TestGroupReadyReasons(t *testing.T) {
	m, _ := newInvManager(t, "solo")
	if ok, why := m.GroupReady(); ok || !strings.Contains(why, "登录账号") {
		t.Fatalf("no account: %v %q", ok, why)
	}
	// GitHub/Google: S comes from the trust passphrase.
	gkey := auth.AccountKeyFor("github", "https://github.com", "1")
	m.binding = &auth.AccountBinding{Provider: "github", AccountKey: gkey}
	if ok, why := m.GroupReady(); ok || !strings.Contains(why, "信任口令") {
		t.Fatalf("no passphrase: %v %q", ok, why)
	}
	// Email: S comes from the auth service, a passphrase does not stand in.
	key := auth.AccountKeyFor("email", "https://auth.example.com", "x")
	m.binding = &auth.AccountBinding{Provider: "email", AccountKey: key}
	m.accountSecret = auth.DeriveAccountSecret(key, "p")
	if ok, why := m.GroupReady(); ok || !strings.Contains(why, "邮箱认证服务") {
		t.Fatalf("email without a group secret: %v %q", ok, why)
	}
	m.setEmailGroup(key, []auth.EmailGroupSecret{{Kid: "k1", Secret: bytes.Repeat([]byte{1}, 32)}})
	if ok, why := m.GroupReady(); ok || !strings.Contains(why, "通过 Alcove 服务从外网连接") {
		t.Fatalf("switch off: %v %q", ok, why)
	}
	m.ConfigurePunch(true, "")
	if ok, _ := m.GroupReady(); !ok {
		t.Fatal("ready")
	}
}

// phoneDial runs a phone's handshake (claim + voucher + account proof)
// against desktop m, as AlcoveKit does.
func phoneDial(t *testing.T, m *Manager, id string, priv ed25519.PrivateKey, g AccountGrant, secret []byte) error {
	t.Helper()
	m.mu.Lock()
	addr := m.ln.Addr().String()
	m.mu.Unlock()
	raw, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	claim := auth.SignClaim(g.Provider, g.Issuer, g.Subject, g.Display, id, priv)
	claim.Voucher = g.Voucher
	claimRaw, _ := json.Marshal(claim)
	sc, err := meshcrypto.HandshakeClient(raw, meshcrypto.LocalPeer{
		DeviceID: id, DeviceName: "phone", PrivateKey: priv,
		AuthClaim: claimRaw, AccountSecret: secret, KnockKey: m.PrivateKey.Public().(ed25519.PublicKey),
	}, func(p meshcrypto.RemotePeer) error {
		if !p.AccountProofPending && !p.AccountVerified {
			return errors.New("desktop did not prove the account")
		}
		return nil
	})
	if sc != nil {
		sc.Close()
	}
	return err
}

// A phone handed the account by desktop A connects to desktop B of the
// same account: only with the secret, a voucher for its own key, and a
// voucher from a desktop B trusts with full control.
func TestAccountGrantVouchedPhone(t *testing.T) {
	w := newGroupWorld(t)
	a := w.device(t, "aaaa", "tok-host", "pass", false)
	b := w.device(t, "bbbb", "tok-lap", "pass", true)
	phonePub, phonePriv, _ := ed25519.GenerateKey(nil)
	const phoneID = "ph0ne"
	aPub := a.PrivateKey.Public().(ed25519.PublicKey)

	phone := makeTrustedPeer(aPub, phoneID, "phone", phonePub, nil, "", "pairing-code", "")
	phone.ControllerOnly = true
	if err := a.Peers.Upsert(phone); err != nil {
		t.Fatal(err)
	}
	stored := func() TrustedPeer { p, _, _ := a.Peers.Get(phoneID); return *p }
	if g := a.accountGrantFor(stored()); g.Granted || g.Reason == "" {
		t.Fatalf("grant before the user handed the account: %+v", g)
	}
	// Only phones can be handed the account.
	desk := makeTrustedPeer(aPub, "dddd", "desk", phonePub, nil, "", "pairing-code", "")
	_ = a.Peers.Upsert(desk)
	if err := a.GrantAccount("dddd", true); err == nil {
		t.Fatal("handed the account to a desktop peer")
	}
	if err := a.GrantAccount(phoneID, true); err != nil {
		t.Fatal(err)
	}
	g := a.accountGrantFor(stored())
	if !g.Granted || g.AccountKey != a.binding.AccountKey || !bytes.Equal(g.Secret, a.accountSecret) || g.Voucher == nil {
		t.Fatalf("grant = %+v", g)
	}
	// No IdP token travels to the phone.
	if raw, _ := json.Marshal(g); bytes.Contains(raw, []byte("tok-host")) {
		t.Fatalf("grant carries the IdP token: %s", raw)
	}

	// B does not trust A yet: the voucher is worthless there.
	if err := phoneDial(t, b, phoneID, phonePriv, g, g.Secret); err == nil || !strings.Contains(err.Error(), "untrusted") {
		t.Fatalf("untrusted voucher: %v", err)
	}
	// B trusts A read-only: still not enough.
	aOnB := makeTrustedPeer(b.PrivateKey.Public().(ed25519.PublicKey), "aaaa", "A", aPub, nil, "", "github", "u")
	aOnB.Role = RoleReadOnly
	_ = b.Peers.Upsert(aOnB)
	if err := phoneDial(t, b, phoneID, phonePriv, g, g.Secret); err == nil {
		t.Fatal("voucher from a read-only peer accepted")
	}
	aOnB.Role = RoleFull
	_ = b.Peers.Upsert(aOnB)
	// Wrong secret: no account proof, rejected.
	if err := phoneDial(t, b, phoneID, phonePriv, g, bytes.Repeat([]byte{7}, 32)); err == nil {
		t.Fatal("phone without the account secret accepted")
	}
	// Another device presenting the phone's voucher with its own key.
	_, otherPriv, _ := ed25519.GenerateKey(nil)
	if err := phoneDial(t, b, phoneID, otherPriv, g, g.Secret); err == nil {
		t.Fatal("voucher accepted for another key")
	}
	// A voucher signed by someone pretending to be A.
	_, fakePriv, _ := ed25519.GenerateKey(nil)
	forged := g
	v := auth.SignVoucher(g.AccountKey, phoneID, phonePub, "aaaa", fakePriv)
	forged.Voucher = &v
	if err := phoneDial(t, b, phoneID, phonePriv, forged, g.Secret); err == nil {
		t.Fatal("forged voucher accepted")
	}
	if _, ok, _ := b.Peers.Get(phoneID); ok {
		t.Fatal("a rejected phone was trusted")
	}

	if err := phoneDial(t, b, phoneID, phonePriv, g, g.Secret); err != nil {
		t.Fatalf("vouched phone: %v", err)
	}
	p, ok, _ := b.Peers.Get(phoneID)
	if !ok || p.AuthProvider != "github" || p.Role != RoleFull {
		t.Fatalf("phone on B = %+v %v", p, ok)
	}

	// Revoked on B: the voucher does not bring it back.
	_ = b.RevokePeer(phoneID)
	if err := phoneDial(t, b, phoneID, phonePriv, g, g.Secret); err == nil {
		t.Fatal("revoked phone came back with its voucher")
	}

	// Taking the grant back stops further grants.
	_ = a.GrantAccount(phoneID, false)
	if g := a.accountGrantFor(stored()); g.Granted {
		t.Fatal("grant after it was taken back")
	}
}
