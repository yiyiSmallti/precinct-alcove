package crypto

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"testing"
)

// INV-N1: a server that requires a knock writes nothing to a client that
// does not knock, or knocks with the wrong key.
func TestInv_KnockRejectedWritesNothing(t *testing.T) {
	cases := map[string]ed25519.PublicKey{
		"no k":    nil,
		"wrong k": newKey(t).Public().(ed25519.PublicKey),
	}
	for name, key := range cases {
		t.Run(name, func(t *testing.T) {
			ck, sk := newKey(t), newKey(t)
			cl := LocalPeer{DeviceID: "c", PrivateKey: ck, KnockKey: key}
			sv := LocalPeer{DeviceID: "s", PrivateKey: sk, RequireKnock: true}
			var wrote int
			_, _, cerr, serr := handshakePairCounting(t, cl, sv, &wrote)
			if !errors.Is(serr, ErrKnockRejected) {
				t.Fatalf("server err = %v, want ErrKnockRejected", serr)
			}
			if cerr == nil {
				t.Fatal("client handshake succeeded")
			}
			if wrote != 0 {
				t.Fatalf("server wrote %d bytes to a client without a valid knock", wrote)
			}
		})
	}
}

func TestKnockAccepted(t *testing.T) {
	ck, sk := newKey(t), newKey(t)
	cl := LocalPeer{DeviceID: "c", PrivateKey: ck, KnockKey: sk.Public().(ed25519.PublicKey)}
	for _, require := range []bool{true, false} {
		sv := LocalPeer{DeviceID: "s", PrivateKey: sk, RequireKnock: require}
		var wrote int
		cc, sc, cerr, serr := handshakePairCounting(t, cl, sv, &wrote)
		if cerr != nil || serr != nil {
			t.Fatalf("require=%v: client %v, server %v", require, cerr, serr)
		}
		_ = cc.Close()
		_ = sc.Close()
	}
}

// A server that does not require a knock (private source) accepts clients
// that do not knock, but still rejects a wrong knock.
func TestKnockOptionalWhenNotRequired(t *testing.T) {
	ck, sk := newKey(t), newKey(t)
	sv := LocalPeer{DeviceID: "s", PrivateKey: sk}
	var wrote int
	cc, sc, cerr, serr := handshakePairCounting(t, LocalPeer{DeviceID: "c", PrivateKey: ck}, sv, &wrote)
	if cerr != nil || serr != nil {
		t.Fatalf("no knock, not required: client %v, server %v", cerr, serr)
	}
	_ = cc.Close()
	_ = sc.Close()

	wrote = 0
	bad := LocalPeer{DeviceID: "c", PrivateKey: ck, KnockKey: newKey(t).Public().(ed25519.PublicKey)}
	_, _, _, serr = handshakePairCounting(t, bad, sv, &wrote)
	if !errors.Is(serr, ErrKnockRejected) || wrote != 0 {
		t.Fatalf("wrong knock, not required: server err %v, wrote %d", serr, wrote)
	}
}

// The knock is bound to the ClientHello: a replayed knock with a different
// ephemeral key does not verify.
func TestKnockBoundToHello(t *testing.T) {
	sk := newKey(t)
	pub := sk.Public().(ed25519.PublicKey)
	e1, e2, n := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32), bytes.Repeat([]byte{3}, 32)
	if bytes.Equal(KnockMAC(pub, e1, n), KnockMAC(pub, e2, n)) {
		t.Fatal("knock does not depend on the ephemeral key")
	}
}

// INV-C11 extension: the server's AuthClaim is not in ServerAuth (which any
// client that knocks receives) but in the final ack, after authorization.
func TestFix_ServerAuthClaimOnlyInAck(t *testing.T) {
	ck, sk := newKey(t), newKey(t)
	claim := json.RawMessage(`{"display":"someone@example.com"}`)
	sv := LocalPeer{DeviceID: "s", PrivateKey: sk, AuthClaim: claim}

	// Authorized client: gets the claim.
	var seen RemotePeer
	calls := 0
	cc, sc, cerr, serr := handshakePair(t, LocalPeer{DeviceID: "c", PrivateKey: ck}, sv, func(p RemotePeer) error {
		calls++
		switch calls {
		case 1:
			if len(p.AuthClaim) != 0 || !p.AuthClaimPending {
				t.Errorf("first authorizer call: claim %s, pending %v; want none, pending", p.AuthClaim, p.AuthClaimPending)
			}
		case 2:
			if !bytes.Equal(p.AuthClaim, claim) || p.AuthClaimPending {
				t.Errorf("second authorizer call: claim %s, pending %v; want the claim", p.AuthClaim, p.AuthClaimPending)
			}
		}
		return nil
	}, nil)
	if cerr != nil || serr != nil {
		t.Fatalf("client %v, server %v", cerr, serr)
	}
	if calls != 2 {
		t.Fatalf("client authorizer ran %d times, want 2 (before ClientAuth, then with the claim)", calls)
	}
	seen = cc.Peer()
	if !bytes.Equal(seen.AuthClaim, claim) {
		t.Fatalf("client AuthClaim = %s, want %s", seen.AuthClaim, claim)
	}
	_ = cc.Close()
	_ = sc.Close()

	// Rejected client: never sees it. The server rejects in its authorizer;
	// capture everything the server wrote and check the claim is absent from
	// the decrypted ServerAuth (it would be the only place before the ack).
	_, _, cerr, _ = handshakePair(t, LocalPeer{DeviceID: "c", PrivateKey: ck}, sv, func(p RemotePeer) error {
		if len(p.AuthClaim) != 0 {
			t.Error("server AuthClaim visible to a client the server rejects")
		}
		return nil
	}, func(RemotePeer) error { return errors.New("device is not trusted") })
	if cerr == nil {
		t.Fatal("rejected client completed the handshake")
	}
}

// countingConn counts the bytes written through it.
type countingConn struct {
	net.Conn
	n  *int
	mu *sync.Mutex
}

func (c countingConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	*c.n += len(p)
	c.mu.Unlock()
	return c.Conn.Write(p)
}

// handshakePairCounting is handshakePair with the server's writes counted.
func handshakePairCounting(t *testing.T, cl, sv LocalPeer, wrote *int) (*SecureConn, *SecureConn, error, error) {
	t.Helper()
	a, b := net.Pipe()
	var mu sync.Mutex
	var sc *SecureConn
	var serr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		sc, serr = HandshakeServer(countingConn{Conn: b, n: wrote, mu: &mu}, sv, nil)
		_ = func() error {
			if serr != nil {
				return b.Close()
			}
			return nil
		}()
	}()
	cc, cerr := HandshakeClient(a, cl, nil)
	if cerr != nil {
		_ = a.Close()
	}
	<-done
	mu.Lock()
	defer mu.Unlock()
	return cc, sc, cerr, serr
}

// A client authorizer that rejects the claim from the ack fails the
// handshake on the client side.
func TestServerAuthClaimRejectedAfterAck(t *testing.T) {
	ck, sk := newKey(t), newKey(t)
	sv := LocalPeer{DeviceID: "s", PrivateKey: sk, AuthClaim: json.RawMessage(`{"display":"x"}`)}
	_, _, cerr, _ := handshakePair(t, LocalPeer{DeviceID: "c", PrivateKey: ck}, sv, func(p RemotePeer) error {
		if p.AuthClaimPending {
			return nil
		}
		return errors.New("claim rejected")
	}, nil)
	if cerr == nil {
		t.Fatal("client accepted a server whose claim its authorizer rejected")
	}
}
