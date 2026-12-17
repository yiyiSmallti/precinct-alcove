package mesh

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/auth"
)

// fakeEmailIssuer is the email auth service of §8.1.1: it signs
// attestations and group secrets, serves its key and answers
// /v1/email/group-secret like services/email-auth-worker.
type fakeEmailIssuer struct {
	srv  *httptest.Server
	priv ed25519.PrivateKey

	mu          sync.Mutex
	keys        []fakeGroupKey // current first
	unavailable bool
	fetches     int
}

type fakeGroupKey struct {
	kid string
	key []byte
}

func newFakeEmailIssuer(t *testing.T, kids ...string) *fakeEmailIssuer {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(nil)
	f := &fakeEmailIssuer{priv: priv}
	f.setKeys(kids...)
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeEmailIssuer) setKeys(kids ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = nil
	for _, k := range kids {
		f.keys = append(f.keys, fakeGroupKey{k, bytes.Repeat([]byte(k), 32)})
	}
}

// secret is S = HMAC-SHA256(K, "alcove-email-group/1" 0 kid 0 accountKey).
func (f *fakeEmailIssuer) secret(kid, accountKey string) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, k := range f.keys {
		if k.kid == kid {
			mac := hmac.New(sha256.New, k.key)
			mac.Write([]byte("alcove-email-group/1\x00" + kid + "\x00" + accountKey))
			return mac.Sum(nil)
		}
	}
	return nil
}

func (f *fakeEmailIssuer) issue(accountKey, deviceID, pubB64 string) []auth.EmailGroupSecret {
	f.mu.Lock()
	kids := f.keys
	f.mu.Unlock()
	var out []auth.EmailGroupSecret
	for _, k := range kids {
		g := auth.EmailGroupSecret{Kid: k.kid, Secret: f.secret(k.kid, accountKey), IssuedAt: time.Now().Unix()}
		g.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(f.priv, auth.EmailGroupPayload(f.srv.URL, accountKey, deviceID, pubB64, g)))
		out = append(out, g)
	}
	return out
}

func (f *fakeEmailIssuer) attest(email, deviceID string, pub ed25519.PublicKey) *auth.DeviceAttestation {
	now := time.Now().Unix()
	a := &auth.DeviceAttestation{
		Issuer: f.srv.URL, Email: email, AccountKey: auth.AccountKeyFor(auth.ProviderEmail, f.srv.URL, email),
		DeviceID: deviceID, DevicePubKey: base64.StdEncoding.EncodeToString(pub), IssuedAt: now, ExpiresAt: now + 3600,
	}
	a.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(f.priv, auth.AttestationPayload(a)))
	return a
}

func (f *fakeEmailIssuer) serve(rw http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/.well-known/alcove-auth.json":
		_ = json.NewEncoder(rw).Encode(map[string]string{"publicKey": base64.StdEncoding.EncodeToString(f.priv.Public().(ed25519.PublicKey))})
	case "/v1/email/group-secret":
		f.mu.Lock()
		f.fetches++
		off := f.unavailable || len(f.keys) == 0
		f.mu.Unlock()
		if off {
			http.Error(rw, `{"error":"group secrets not configured"}`, http.StatusServiceUnavailable)
			return
		}
		var body struct {
			Attestation auth.DeviceAttestation `json:"attestation"`
			TS          int64                  `json:"ts"`
			Signature   string                 `json:"signature"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		a := body.Attestation
		pub, _ := base64.StdEncoding.DecodeString(a.DevicePubKey)
		sig, _ := base64.StdEncoding.DecodeString(body.Signature)
		attSig, _ := base64.StdEncoding.DecodeString(a.Signature)
		if len(pub) != 32 || !ed25519.Verify(f.priv.Public().(ed25519.PublicKey), auth.AttestationPayload(&a), attSig) ||
			!ed25519.Verify(pub, auth.EmailGroupFetchPayload(f.srv.URL, a.DeviceID, body.TS), sig) {
			http.Error(rw, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(rw).Encode(map[string]any{"issuer": f.srv.URL, "accountKey": a.AccountKey, "groupSecrets": f.issue(a.AccountKey, a.DeviceID, a.DevicePubKey)})
	case "/v1/email/verify":
		var body struct{ Email, Code, DeviceID, DevicePubKey string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		pub, _ := base64.StdEncoding.DecodeString(body.DevicePubKey)
		att := f.attest(body.Email, body.DeviceID, pub)
		_ = json.NewEncoder(rw).Encode(map[string]any{"issuer": f.srv.URL, "email": body.Email, "accountKey": att.AccountKey,
			"attestation": att, "groupSecrets": f.issue(att.AccountKey, body.DeviceID, body.DevicePubKey)})
	default:
		http.NotFound(rw, r)
	}
}

// emailDevice is a desktop bound to email address addr at issuer f, with
// the group secrets f issues now (none when withSecrets is false).
func (w *groupWorld) emailDevice(t *testing.T, f *fakeEmailIssuer, id, addr string, withSecrets bool) *Manager {
	t.Helper()
	m, _ := newInvManager(t, id)
	pub := m.PrivateKey.Public().(ed25519.PublicKey)
	key := auth.AccountKeyFor(auth.ProviderEmail, f.srv.URL, addr)
	claim := auth.SignClaim(auth.ProviderEmail, f.srv.URL, addr, addr, m.Identity.ID, m.PrivateKey)
	claim.Attestation = f.attest(addr, m.Identity.ID, pub)
	m.binding = &auth.AccountBinding{Provider: auth.ProviderEmail, Issuer: f.srv.URL, Subject: addr, Display: addr,
		AccountKey: key, AutoTrustSameAccount: true, Claim: claim}
	if withSecrets {
		m.setEmailGroup(key, f.issue(key, m.Identity.ID, base64.StdEncoding.EncodeToString(pub)))
	}
	m.punch.stun = w.stun.Addr
	m.ConfigurePunch(true, w.sig.URL)
	m.listenAddr = "127.0.0.1:0"
	if err := m.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return m
}

func TestEmailGroupPayloads(t *testing.T) {
	g := auth.EmailGroupSecret{Kid: "k1", Secret: make([]byte, 32), IssuedAt: 1765353600}
	got := string(auth.EmailGroupPayload("https://auth.example.com/", "acct", "dev", "cHVi", g))
	want := "alcove-email-group-v1|https://auth.example.com|acct|dev|cHVi|k1|66687aadf862bd776c8fc18b8e9f8e20089714856ee233b3902a591d0d5f2925|1765353600"
	if got != want {
		t.Fatalf("group payload\n got %s\nwant %s", got, want)
	}
	if got := string(auth.EmailGroupFetchPayload("https://auth.example.com/", "dev", 7)); got != "alcove-email-group-fetch-v1|https://auth.example.com|dev|7" {
		t.Fatalf("fetch payload %s", got)
	}
}

// Email accounts list themselves under the auth service's S, not the
// passphrase's; secrets the issuer did not sign for this device are
// dropped; a rotation keeps both groups findable; a service without group
// secrets turns the group off quietly.
func TestEmailGroupSecrets(t *testing.T) {
	w := newGroupWorld(t)
	f := newFakeEmailIssuer(t, "k1")
	const addr = "someone@example.com"

	// Fetch: verified, bound to this device.
	a := w.emailDevice(t, f, "aaaa", addr, false)
	a.accountSecret = auth.DeriveAccountSecret(a.binding.AccountKey, "a passphrase")
	if err := a.refreshEmailGroup(context.Background()); err != nil {
		t.Fatal(err)
	}
	key := a.binding.AccountKey
	if s := a.accountSecretNow(); !bytes.Equal(s, f.secret("k1", key)) {
		t.Fatal("email account does not use the issued secret for its group")
	}
	// The passphrase stays the handshake's.
	if !bytes.Equal(a.handshakeSecretNow(), a.accountSecret) {
		t.Fatal("handshake secret is not the passphrase's")
	}
	waitGroupListed(t, a)

	// A secret signed for another device, or not by the issuer, is dropped.
	other := f.issue(key, "someone-else", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	pubA := a.PrivateKey.Public().(ed25519.PublicKey)
	if got, _ := auth.VerifyEmailGroupSecrets(context.Background(), other, f.srv.URL, key, "aaaa", pubA, nil); len(got) != 0 {
		t.Fatal("accepted a group secret issued to another device")
	}
	forged := f.issue(key, "aaaa", base64.StdEncoding.EncodeToString(pubA))
	forged[0].Secret = bytes.Repeat([]byte{9}, 32)
	if got, _ := auth.VerifyEmailGroupSecrets(context.Background(), forged, f.srv.URL, key, "aaaa", pubA, nil); len(got) != 0 {
		t.Fatal("accepted a secret the issuer did not sign")
	}

	// B logs in with the same email and no passphrase: same group.
	b := w.emailDevice(t, f, "bbbb", addr, true)
	waitGroupListed(t, b)
	if got := listIDs(t, a); got != "bbbb" {
		t.Fatalf("A lists %q", got)
	}

	// Rotation: the service issues k2 then k1. A refreshes and moves to
	// k2; B has not refreshed and is still in k1's group. A lists both.
	f.setKeys("k2", "k1")
	if err := a.refreshEmailGroup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.accountSecretNow(), f.secret("k2", key)) || len(a.groupSecretsNow()) != 2 {
		t.Fatal("A did not move to k2")
	}
	// A re-registers under k2 only; B stays in k1.
	k1, k2 := deriveGroupKeys(f.secret("k1", key)).gid, deriveGroupKeys(f.secret("k2", key)).gid
	waitMembers(t, w, k2, 1)
	waitMembers(t, w, k1, 1)
	if got := listIDs(t, a); got != "bbbb" {
		t.Fatalf("A lists %q during the rotation", got)
	}
	// B (k1 only) does not find A, which moved on; after its refresh it does.
	if got := listIDs(t, b); got != "" {
		t.Fatalf("B lists %q before its refresh", got)
	}
	if err := b.refreshEmailGroup(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitMembers(t, w, k2, 2)
	if got := listIDs(t, b); got != "aaaa" {
		t.Fatalf("B lists %q after its refresh", got)
	}

	// The service stops issuing (503): the group is off, quietly.
	f.mu.Lock()
	f.unavailable = true
	f.mu.Unlock()
	if err := a.refreshEmailGroup(context.Background()); err != nil {
		t.Fatalf("503 is not an error: %v", err)
	}
	if ok, why := a.GroupReady(); ok || !strings.Contains(why, "邮箱认证服务") {
		t.Fatalf("after 503: %v %q", ok, why)
	}

	// Kept across restarts in the secret store.
	store := memSecretStore{}
	b.Secrets = store
	b.setEmailGroup(b.binding.AccountKey, b.emailGroup.Secrets)
	m2, _ := newInvManager(t, "cccc")
	m2.Secrets = store
	m2.loadEmailGroup()
	m2.binding = b.binding
	if !bytes.Equal(m2.accountSecretNow(), b.accountSecretNow()) {
		t.Fatal("group secrets not kept in the secret store")
	}
}

// An email account without a passphrase can hand a phone the account: the
// phone proves the group S in the handshake and lists with it.
func TestEmailGroupPhoneGrant(t *testing.T) {
	w := newGroupWorld(t)
	f := newFakeEmailIssuer(t, "k1")
	a := w.emailDevice(t, f, "aaaa", "someone@example.com", true)
	b := w.emailDevice(t, f, "bbbb", "someone@example.com", true)
	phonePub, phonePriv, _ := ed25519.GenerateKey(nil)
	aPub := a.PrivateKey.Public().(ed25519.PublicKey)
	phone := makeTrustedPeer(aPub, "ph0ne", "phone", phonePub, nil, "", "pairing-code", "")
	phone.ControllerOnly = true
	_ = a.Peers.Upsert(phone)
	_ = a.GrantAccount("ph0ne", true)
	p, _, _ := a.Peers.Get("ph0ne")
	g := a.accountGrantFor(*p)
	if !g.Granted || !bytes.Equal(g.Secret, f.secret("k1", a.binding.AccountKey)) || len(g.GroupSecrets) != 1 {
		t.Fatalf("grant = %+v", g)
	}
	_ = b.Peers.Upsert(makeTrustedPeer(b.PrivateKey.Public().(ed25519.PublicKey), "aaaa", "A", aPub, nil, "", auth.ProviderEmail, "someone@example.com"))
	if err := phoneDial(t, b, "ph0ne", phonePriv, g, g.Secret); err != nil {
		t.Fatalf("vouched phone on an email account: %v", err)
	}
}

// listIDs lists m's group and returns the device ids, comma-joined.
func listIDs(t *testing.T, m *Manager) string {
	t.Helper()
	got, err := m.ListGroupDevices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, d := range got {
		ids = append(ids, d.DeviceID)
	}
	return strings.Join(ids, ",")
}

type memSecretStore map[string][]byte

func (s memSecretStore) Set(k string, v []byte) error { s[k] = append([]byte(nil), v...); return nil }
func (s memSecretStore) Get(k string) ([]byte, error) {
	if v, ok := s[k]; ok {
		return v, nil
	}
	return nil, errors.New("not found")
}
func (s memSecretStore) Delete(k string) error { delete(s, k); return nil }

// Logging in by email brings the group secrets along.
func TestEmailGroupFromLogin(t *testing.T) {
	f := newFakeEmailIssuer(t, "k2", "k1")
	pub, _, _ := ed25519.GenerateKey(nil)
	v, err := auth.VerifyEmailCode(context.Background(), auth.LoginRequest{
		Provider: auth.ProviderEmail, Issuer: f.srv.URL, Email: "someone@example.com", EmailCode: "123456",
		DeviceID: "dev", DevicePubKey: base64.StdEncoding.EncodeToString(pub),
	})
	if err != nil {
		t.Fatal(err)
	}
	key := auth.AccountKeyFor(auth.ProviderEmail, f.srv.URL, "someone@example.com")
	if len(v.GroupSecrets) != 2 || v.GroupSecrets[0].Kid != "k2" || !bytes.Equal(v.GroupSecrets[0].Secret, f.secret("k2", key)) {
		t.Fatalf("group secrets from login: %+v", v.GroupSecrets)
	}
}

// waitMembers waits until group gid has n members at the signaling service.
func waitMembers(t *testing.T, w *groupWorld, gid string, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(w.sig.GroupMembers(gid)) != n {
		if time.Now().After(deadline) {
			t.Fatalf("group %.8s has %d members, want %d", gid, len(w.sig.GroupMembers(gid)), n)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
