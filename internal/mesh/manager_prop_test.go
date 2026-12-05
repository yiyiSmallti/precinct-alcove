package mesh

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/identity"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/auth"
	meshcrypto "github.com/yiyiSmallti/precinct-alcove/internal/mesh/crypto"
)

func propKey(t interface{ Fatal(...any) }) ed25519.PrivateKey {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return priv
}

func propManager(t interface{ Fatal(...any) }, dir, id, listen string, priv ed25519.PrivateKey) *Manager {
	m, err := NewManager(Config{
		Identity:     &identity.Identity{ID: id, Device: id},
		PrivateKey:   priv,
		PeersPath:    filepath.Join(dir, "peers.json"),
		ListenAddr:   listen,
		AllowControl: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func tokenOf(t *rapid.T, code string) string {
	inv, err := DecodeInvite(code)
	if err != nil {
		t.Fatal(err)
	}
	return inv.Token
}

// TestProp_TrustSurvivesRevocationAndRestart: over any sequence of pairings,
// revocations, restarts and inbound attempts (same-account with or without
// a valid account proof, a different account, an impostor key, a replayed
// pairing token), the host lets a device in exactly when the model says so:
// a trusted device only with its recorded key; an untrusted one by a fresh
// pairing token, or by same-account trust only with a verified account proof
// and an identity-provider token for that same account, and only if it was
// never explicitly revoked — revocations surviving restarts until the device
// is re-paired by code.
//
// Covers a77aa00 (#73): "同账号自动信任……持久化撤销记录（mesh/peers-revoked.json）";
// "改用零知识 HMAC 账号互信" (an unverified account proof must not admit);
// d735f6e: "同账号信任向 IdP 核验" (a self-signed claim alone must not admit).
func TestProp_TrustSurvivesRevocationAndRestart(t *testing.T) {
	outer := t
	// A stand-in GitHub API: tok-42 belongs to account 42, tok-43 to 43,
	// anything else is rejected.
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Authorization") {
		case "Bearer tok-42":
			_, _ = w.Write([]byte(`{"id":42,"login":"u"}`))
		case "Bearer tok-43":
			_, _ = w.Write([]byte(`{"id":43,"login":"x"}`))
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer idp.Close()
	rapid.Check(t, func(t *rapid.T) {
		dir, err := os.MkdirTemp(outer.TempDir(), "trust")
		if err != nil {
			t.Fatal(err)
		}
		hostKey := propKey(t)
		binding := &auth.AccountBinding{AccountKey: auth.AccountKeyFor("github", idp.URL, "42"), AutoTrustSameAccount: true}
		open := func() *Manager {
			m := propManager(t, dir, "host", "", hostKey)
			m.binding = binding
			return m
		}
		host := open()

		devs := []string{"dev-x", "dev-y"}
		keys := map[string]ed25519.PrivateKey{"dev-x": propKey(t), "dev-y": propKey(t)}
		impostor := propKey(t)
		trustedKey := map[string]ed25519.PublicKey{}
		revoked := map[string]bool{}
		var tokens []string
		active := "" // the host's outstanding pairing token

		ops := rapid.IntRange(1, 14).Draw(t, "ops")
		for i := 0; i < ops; i++ {
			dev := rapid.SampledFrom(devs).Draw(t, "dev")
			op := rapid.SampledFrom([]string{"pair", "revoke", "restart", "account", "replay"}).Draw(t, "op")
			switch op {
			case "restart":
				host = open()
				active = ""
				continue
			case "revoke":
				if err := host.RevokePeer(dev); err != nil {
					t.Fatalf("revoke: %v", err)
				}
				delete(trustedKey, dev)
				revoked[dev] = true
				continue
			}

			priv := keys[dev]
			if rapid.Bool().Draw(t, "impostorKey") {
				priv = impostor
			}
			pub := priv.Public().(ed25519.PublicKey)
			remote := meshcrypto.RemotePeer{DeviceID: dev, DeviceName: dev, PublicKey: pub}
			_, wasTrusted := trustedKey[dev]
			var want bool
			if k, ok := trustedKey[dev]; ok {
				want = k.Equal(pub)
			}
			switch op {
			case "pair":
				code, _, err := host.GeneratePairingCode(time.Minute)
				if err != nil {
					t.Fatal(err)
				}
				remote.PairToken = tokenOf(t, code)
				tokens = append(tokens, remote.PairToken)
				active = remote.PairToken
				if _, trusted := trustedKey[dev]; !trusted {
					want = true
				}
			case "replay":
				if len(tokens) == 0 {
					continue
				}
				remote.PairToken = rapid.SampledFrom(tokens).Draw(t, "token")
				if _, trusted := trustedKey[dev]; !trusted {
					want = remote.PairToken == active
				}
			case "account":
				verified := rapid.Bool().Draw(t, "proofVerified")
				subject := rapid.SampledFrom([]string{"42", "43"}).Draw(t, "subject")
				token := rapid.SampledFrom([]string{"tok-42", "tok-43", "tok-bad", ""}).Draw(t, "idpToken")
				claim := auth.SignClaim("github", idp.URL, subject, "someone", dev, priv)
				claim.ProofToken = token
				remote.AuthClaim, _ = json.Marshal(claim)
				remote.AccountVerified = verified
				if _, trusted := trustedKey[dev]; !trusted {
					want = verified && subject == "42" && token == "tok-42" && !revoked[dev]
				}
			}
			_, err := host.authorizeInbound(context.Background(), remote)
			if (err == nil) != want {
				t.Fatalf("op %s on %s (impostor=%v, revoked=%v, trusted=%v): admitted=%v, want %v (%v)",
					op, dev, !pub.Equal(keys[dev].Public()), revoked[dev], trustedKey[dev] != nil, err == nil, want, err)
			}
			if err == nil {
				if _, trusted := trustedKey[dev]; !trusted {
					trustedKey[dev] = pub
				}
				if !wasTrusted && remote.PairToken != "" && remote.PairToken == active {
					active = "" // consumed
					revoked[dev] = false
				}
			}
		}
	})
}

// securePipe returns both ends of an E2EE session over an unbuffered pipe;
// an end nobody reads stalls the other end's writes.
func securePipe(t *rapid.T, hostKey ed25519.PrivateKey) (hostSide, ctrlSide *meshcrypto.SecureConn) {
	a, b := net.Pipe()
	type res struct {
		c   *meshcrypto.SecureConn
		err error
	}
	ch := make(chan res, 1)
	go func() {
		c, err := meshcrypto.HandshakeServer(b, meshcrypto.LocalPeer{DeviceID: "host", PrivateKey: hostKey}, nil)
		ch <- res{c, err}
	}()
	cc, err := meshcrypto.HandshakeClient(a, meshcrypto.LocalPeer{DeviceID: "ctrl", PrivateKey: propKey(t)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := <-ch
	if r.err != nil {
		t.Fatal(r.err)
	}
	return r.c, cc
}

type recordNotes struct {
	mu     sync.Mutex
	seen   []int
	closed chan struct{} // the controller's connection ended
}

func (r *recordNotes) Request(context.Context, string, json.RawMessage) (any, error) { return nil, nil }
func (r *recordNotes) Notify(_ string, p json.RawMessage) {
	n, _ := strconv.Atoi(string(p))
	r.mu.Lock()
	r.seen = append(r.seen, n)
	r.mu.Unlock()
}
func (r *recordNotes) snapshot() []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]int(nil), r.seen...)
}

// TestProp_BroadcastNeverWaitsForAStalledController: with any mix of healthy
// and stalled controllers attached, every BroadcastNotification returns
// promptly; a healthy controller receives the notifications in order with no
// gaps (a prefix of them if it was too slow and got dropped), and all of them
// when the burst fits its queue.
//
// Covers a77aa00 (#73): "BroadcastNotification 改为每会话有界异步队列与 5s
// 写超时，防止慢控制器阻塞本机事件".
func TestProp_BroadcastNeverWaitsForAStalledController(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		hostKey := propKey(t)
		m := propManager(t, "/nonexistent-prop", "host", "", hostKey)
		stalled := rapid.IntRange(0, 2).Draw(t, "stalled")
		healthy := rapid.IntRange(0, 2).Draw(t, "healthy")
		n := rapid.OneOf(rapid.IntRange(1, 128), rapid.IntRange(129, 300)).Draw(t, "notifications") // within / beyond one queue

		var sessions []*inboundSession
		var recorders []*recordNotes
		var closers []io.Closer
		var served sync.WaitGroup // host-side rpc loops; Serve ends the rpc writer
		var release sync.Once
		releaseAll := func() {
			release.Do(func() {
				for _, c := range closers {
					c.Close()
				}
				for _, s := range sessions {
					close(s.done)
				}
				served.Wait()
			})
		}
		defer releaseAll()
		for i := 0; i < stalled+healthy; i++ {
			hs, cs := securePipe(t, hostKey)
			closers = append(closers, hs, cs)
			s := &inboundSession{peer: TrustedPeer{DeviceID: fmt.Sprint("ctrl-", i)}, sc: hs, notifyCh: make(chan notifyItem, 128), done: make(chan struct{})}
			s.rpc = jsonrpc.New(hs, hs, nil)
			served.Add(1)
			go func() {
				defer served.Done()
				_ = s.rpc.Serve(context.Background())
			}()
			go s.runNotifier()
			if i >= stalled {
				rec := &recordNotes{closed: make(chan struct{})}
				recorders = append(recorders, rec)
				go func() {
					_ = jsonrpc.New(cs, cs, rec).Serve(context.Background())
					close(rec.closed)
				}()
			}
			sessions = append(sessions, s)
			m.inbound[s.peer.DeviceID] = append(m.inbound[s.peer.DeviceID], s)
		}

		done := make(chan struct{})
		go func() {
			for i := 0; i < n; i++ {
				m.BroadcastNotification("event", i)
			}
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			releaseAll()
			<-done
			t.Fatalf("%d broadcasts blocked with %d stalled controller(s)", n, stalled)
		}
		for _, rec := range recorders {
			var got []int
		wait:
			for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
				select {
				case <-rec.closed: // dropped as too slow: what it got must still be a clean prefix
					got = rec.snapshot()
					break wait
				default:
				}
				if got = rec.snapshot(); len(got) == n {
					break
				}
			}
			for i, v := range got {
				if v != i {
					t.Fatalf("healthy controller got %v at position %d (out of order or gap)", v, i)
				}
			}
			if n <= cap(sessions[0].notifyCh) && len(got) != n {
				t.Fatalf("healthy controller got %d of %d notifications", len(got), n)
			}
		}
	})
}

// TestProp_HandshakeHonoursContext: a peer that accepts the TCP connection
// but never speaks cannot hold an outbound Connect past the caller's
// context, nor an inbound handshake past the manager's shutdown, whenever
// the cancellation comes.
//
// Covers a77aa00 (#73): "E2EE 握手绑定 ctx 取消/超时".
func TestProp_HandshakeHonoursContext(t *testing.T) {
	outer := t
	rapid.Check(t, func(t *rapid.T) {
		dir, err := os.MkdirTemp(outer.TempDir(), "hs")
		if err != nil {
			t.Fatal(err)
		}
		after := time.Duration(rapid.IntRange(0, 30).Draw(t, "cancelAfterMs")) * time.Millisecond
		if rapid.Bool().Draw(t, "outbound") {
			silent, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer silent.Close()
			var held []net.Conn
			var hmu sync.Mutex
			go func() {
				for {
					c, err := silent.Accept()
					if err != nil {
						return
					}
					hmu.Lock()
					held = append(held, c)
					hmu.Unlock()
				}
			}()
			defer func() {
				hmu.Lock()
				for _, c := range held {
					c.Close()
				}
				hmu.Unlock()
			}()
			m := propManager(t, dir, "ctrl", "", propKey(t))
			peerKey := propKey(t)
			if err := m.Peers.Upsert(makeTrustedPeer(m.PrivateKey.Public().(ed25519.PublicKey), "silent", "silent",
				peerKey.Public().(ed25519.PublicKey), []string{silent.Addr().String()}, "", "pairing-code", "")); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), after)
			defer cancel()
			res := make(chan error, 1)
			go func() { _, err := m.Connect(ctx, "silent"); res <- err }()
			select {
			case err := <-res:
				if err == nil {
					t.Fatal("Connect succeeded against a silent peer")
				}
			case <-time.After(after + 2*time.Second):
				hmu.Lock()
				for _, c := range held {
					c.Close()
				}
				hmu.Unlock()
				<-res
				t.Fatalf("Connect still in the handshake 2s after its context ended (%v)", after)
			}
			return
		}

		m := propManager(t, dir, "host", "127.0.0.1:0", propKey(t))
		if err := m.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		c, err := net.Dial("tcp", m.DirectAddrs()[0])
		if err != nil {
			m.Close()
			t.Fatal(err)
		}
		defer c.Close()
		time.Sleep(after)
		m.Close()
		c.SetReadDeadline(time.Now().Add(2 * time.Second))
		// The host's hello never comes (the caller sent none); after shutdown
		// the host must drop the half-open handshake.
		if _, err := io.ReadAll(c); errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("inbound handshake still open 2s after the manager shut down (%v)", after)
		}
	})
}

// TestProp_RelaySeesOnlyTheAccountDigest: whatever account is bound, the
// registration a device sends to the blind relay carries the one-way
// AccountKey digest and no identifying claim (provider subject, issuer,
// display name, signature).
//
// Covers a77aa00 (#73): "中继注册仅上报单向 AccountKey 摘要，不外泄 AuthClaim".
func TestProp_RelaySeesOnlyTheAccountDigest(t *testing.T) {
	outer := t
	rapid.Check(t, func(t *rapid.T) {
		dir, err := os.MkdirTemp(outer.TempDir(), "rl")
		if err != nil {
			t.Fatal(err)
		}
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		priv := propKey(t)
		m := propManager(t, dir, "dev", "", priv)
		// "-" appears in neither base64 nor hex, so a hit is a real disclosure.
		subject := rapid.StringMatching(`sub-[0-9]{3,9}`).Draw(t, "subject")
		display := rapid.StringMatching(`[a-z]{3,8}@example\.org`).Draw(t, "display")
		issuer := rapid.SampledFrom([]string{"https://github.com", "https://accounts.google.com", "https://sso.example.org"}).Draw(t, "issuer")
		claim := auth.SignClaim("oidc", issuer, subject, display, "dev", priv)
		m.binding = &auth.AccountBinding{Provider: "oidc", Issuer: issuer, Subject: subject, Display: display, AccountKey: claim.AccountKey, Claim: claim}
		m.relayAddr = ln.Addr().String()
		if err := m.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		defer m.Close()
		ln.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second))
		c, err := ln.Accept()
		if err != nil {
			t.Fatalf("no registration: %v", err)
		}
		defer c.Close()
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		line, err := bufio.NewReader(c).ReadString('\n')
		if err != nil {
			t.Fatalf("read registration: %v", err)
		}
		var reg map[string]json.RawMessage
		if err := json.Unmarshal([]byte(line), &reg); err != nil {
			t.Fatal(err)
		}
		if string(reg["accountKey"]) != strconv.Quote(claim.AccountKey) {
			t.Fatalf("registration accountKey %s, want %q", reg["accountKey"], claim.AccountKey)
		}
		if _, ok := reg["authClaim"]; ok {
			t.Fatalf("registration carries authClaim: %s", line)
		}
		for _, secret := range []string{subject, display, claim.Signature} {
			if strings.Contains(line, secret) {
				t.Fatalf("registration discloses %q: %s", secret, line)
			}
		}
	})
}

// TestProp_FixedPortFallsBack: however many devices on one machine are set
// to the same fixed direct port, each starts and gets a reachable listener —
// the first on the fixed port itself, the rest on an ephemeral one.
//
// Covers a77aa00 (#73): "默认直连端口使用 :29443（占用时回退 :0）".
func TestProp_FixedPortFallsBack(t *testing.T) {
	outer := t
	rapid.Check(t, func(t *rapid.T) {
		probe, err := net.Listen("tcp", ":0")
		if err != nil {
			t.Fatal(err)
		}
		port := probe.Addr().(*net.TCPAddr).Port
		probe.Close()
		fixed := ":" + strconv.Itoa(port)
		n := rapid.IntRange(1, 4).Draw(t, "devices")
		var ms []*Manager
		defer func() {
			for _, m := range ms {
				m.Close()
			}
		}()
		for i := 0; i < n; i++ {
			dir, err := os.MkdirTemp(outer.TempDir(), "port")
			if err != nil {
				t.Fatal(err)
			}
			m := propManager(t, dir, fmt.Sprint("dev", i), fixed, propKey(t))
			if err := m.Start(context.Background()); err != nil {
				t.Fatalf("device %d of %d on %s: %v", i+1, n, fixed, err)
			}
			ms = append(ms, m)
			got := m.ln.Addr().(*net.TCPAddr).Port
			if i == 0 && got != port {
				t.Fatalf("first device listens on %d, want the free fixed port %d", got, port)
			}
			c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(got)), time.Second)
			if err != nil {
				t.Fatalf("device %d unreachable on %d: %v", i, got, err)
			}
			c.Close()
		}
	})
}
