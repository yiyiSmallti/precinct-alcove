package mesh

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	meshcrypto "github.com/yiyiSmallti/precinct-alcove/internal/mesh/crypto"
)

// PROTOCOL.md §11: the relay proof.
func TestRelayProofVector(t *testing.T) {
	seed, _ := hex.DecodeString("0102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f20")
	pub := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	got := hex.EncodeToString(deriveSignalKeys(pub).relayProof(bytes.Repeat([]byte{0xaa}, 32)))
	if got != "1a7f0a6cc20c26ba697feb31bccad9cb77781a8d0b7e0a845a3d3d49f28b89ce" {
		t.Fatalf("relay proof %s", got)
	}
}

// failPunch makes every punch fail as on a symmetric NAT, for the test.
func failPunch(t *testing.T) {
	t.Helper()
	old := punchDialer
	punchDialer = func(*Manager, context.Context, string, ed25519.PublicKey, func()) (net.Conn, error) {
		return nil, &PunchError{Kind: PunchSymmetric, Err: errors.New("test")}
	}
	t.Cleanup(func() { punchDialer = old })
}

// When the punch fails, pairing and reconnecting go through the service's
// relay, end-to-end encrypted as ever; and a session the service ends for
// a limit says why.
func TestRelayFallback(t *testing.T) {
	failPunch(t)
	p := newPunchPair(t)
	code, _, err := p.host.GeneratePairingCode(time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	inv, _ := DecodeInvite(code)
	inv.Addrs = nil
	code, _ = EncodeInvite(inv)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rc, err := p.dialer.PairWithCode(ctx, code)
	if err != nil {
		t.Fatalf("pair over the relay: %v", err)
	}
	if rc.Transport != TransportAlcoveRelay {
		t.Fatalf("transport %s, want %s", rc.Transport, TransportAlcoveRelay)
	}
	var out map[string]any
	for range 5 {
		if err := rc.Call(ctx, MethodSnapshot, nil, &out); err != nil {
			t.Fatalf("call over the relay: %v", err)
		}
	}
	if !waitInbound(p.host, "dialer", 1) {
		t.Fatal("host has no inbound session")
	}
	sessions, frames, maxFrame := p.sig.RelayCounts()
	if sessions != 1 || maxFrame > 64<<10 {
		t.Fatalf("sessions %d, largest frame %d", sessions, maxFrame)
	}
	t.Logf("pairing and 5 calls took %d frames", frames)

	// The service ends the session (a limit): both ends close.
	p.sig.EndRelays("quota")
	if !waitInbound(p.host, "dialer", 0) {
		t.Fatal("the host kept a session the service ended")
	}

	// Reconnect: dead direct addresses, the punch fails, the relay again.
	peer, _, _ := p.dialer.Peers.Get("host")
	peer.DirectAddrs = []string{"127.0.0.1:1"}
	_ = p.dialer.Peers.Upsert(*peer)
	p.dialer.Disconnect("host")
	rc, err = p.dialer.Connect(ctx, "host")
	if err != nil {
		t.Fatalf("connect over the relay: %v", err)
	}
	if rc.Transport != TransportAlcoveRelay {
		t.Fatalf("transport %s", rc.Transport)
	}
	if offers, _ := p.sig.Counts(); offers != 0 {
		t.Fatalf("%d offers with the punch disabled", offers)
	}
}

// The relayed connection is from the internet: without the knock the
// host answers nothing; with it the same device gets in. Writes are
// batched into few frames.
func TestRelayRequiresKnockAndBatches(t *testing.T) {
	p := newPunchPair(t)
	trustPeer(t, p.host, "dialer", p.dialer.PrivateKey, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pub := invPub(p.host.PrivateKey)
	local := meshcrypto.LocalPeer{DeviceID: "dialer", DeviceName: "dialer-dev", PrivateKey: p.dialer.PrivateKey}

	c, err := p.dialer.relayDial(ctx, p.sig.URL, pub)
	if err != nil {
		t.Fatal(err)
	}
	rec := &recordingConn{Conn: c}
	if _, err := meshcrypto.HandshakeClient(rec, local, nil); err == nil {
		t.Fatal("handshake without a knock succeeded")
	}
	if rec.read > 0 {
		t.Fatalf("host answered %d bytes to a hello without a knock", rec.read)
	}
	c.Close()

	c, err = p.dialer.relayDial(ctx, p.sig.URL, pub)
	if err != nil {
		t.Fatal(err)
	}
	_, before, _ := p.sig.RelayCounts()
	local.KnockKey = pub
	sc, err := meshcrypto.HandshakeClient(c, local, nil)
	if err != nil {
		t.Fatalf("handshake with the knock: %v", err)
	}
	_, after, _ := p.sig.RelayCounts()
	// A handshake is a few messages each way, not one frame per write.
	if after-before > 8 {
		t.Errorf("handshake took %d frames", after-before)
	}
	_, before, _ = p.sig.RelayCounts()
	for range 200 {
		if _, err := c.Write([]byte{0}); err != nil { // raw bytes, below the session: batching only
			t.Fatal(err)
		}
	}
	time.Sleep(100 * time.Millisecond)
	_, after, _ = p.sig.RelayCounts()
	if after-before > 3 {
		t.Errorf("200 one-byte writes took %d frames", after-before)
	}
	sc.Close()
}

// A desktop that did not ask for relay sessions, and a session the service
// ends: clear reasons.
func TestRelayErrors(t *testing.T) {
	p := newPunchPair(t)
	pub := invPub(p.host.PrivateKey)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	c, err := p.dialer.relayDial(ctx, p.sig.URL, pub)
	if err != nil {
		t.Fatal(err)
	}
	p.sig.EndRelays("rate_limited")
	_, err = c.Read(make([]byte, 1))
	var rc *RelayClosedError
	if !errors.As(err, &rc) || rc.Code != "rate_limited" || !strings.Contains(err.Error(), "太快") {
		t.Fatalf("read after the service ended it: %v", err)
	}

	p.sig.NoRelay(deriveSignalKeys(pub).rid)
	_, err = p.dialer.relayDial(ctx, p.sig.URL, pub)
	if !errors.As(err, &rc) || rc.Code != "no_relay" {
		t.Fatalf("no_relay: %v", err)
	}
}

// The relay waits relayAfter from the desktop's answer for a punch still
// under way, and relayLimit in all; an offline desktop is not worth a relay.
func TestOutsideDialTiming(t *testing.T) {
	p := newPunchPair(t)
	pub := invPub(p.host.PrivateKey)
	old, oldAfter, oldLimit := punchDialer, relayAfter, relayLimit
	t.Cleanup(func() { punchDialer, relayAfter, relayLimit = old, oldAfter, oldLimit })

	// A punch that never finishes, its answer in after answerIn (never when
	// 0). Returns how long the dial took to end up on the relay.
	dial := func(answerIn time.Duration) time.Duration {
		t.Helper()
		punchDialer = func(_ *Manager, ctx context.Context, _ string, _ ed25519.PublicKey, onAnswer func()) (net.Conn, error) {
			if answerIn > 0 {
				time.Sleep(answerIn)
				onAnswer()
			}
			<-ctx.Done()
			return nil, ctx.Err()
		}
		start := time.Now()
		r := p.dialer.outsideDial(context.Background(), p.sig.URL, pub)
		if r.err != nil || r.transport != TransportAlcoveRelay {
			t.Fatalf("slow punch: %+v", r)
		}
		r.conn.Close()
		return time.Since(start)
	}
	// A slow answer does not eat into the punch's own time.
	relayAfter, relayLimit = 300*time.Millisecond, time.Minute
	if d := dial(400 * time.Millisecond); d < 700*time.Millisecond {
		t.Fatalf("relay after %v, less than relayAfter past the answer", d)
	}
	// No answer, or one just before the limit: the limit holds.
	relayAfter, relayLimit = time.Minute, 300*time.Millisecond
	for _, in := range []time.Duration{0, 200 * time.Millisecond} {
		if d := dial(in); d < relayLimit {
			t.Fatalf("relay after %v, before relayLimit", d)
		}
	}

	// The punch finds the desktop offline: no relay request at all.
	punchDialer = func(*Manager, context.Context, string, ed25519.PublicKey, func()) (net.Conn, error) {
		return nil, &PunchError{Kind: PunchOffline}
	}
	sessions, _, _ := p.sig.RelayCounts()
	r := p.dialer.outsideDial(context.Background(), p.sig.URL, pub)
	var pe *PunchError
	if !errors.As(r.err, &pe) || pe.Kind != PunchOffline {
		t.Fatalf("offline: %+v", r)
	}
	time.Sleep(200 * time.Millisecond)
	if now, _, _ := p.sig.RelayCounts(); now != sessions {
		t.Fatal("asked for a relay to an offline desktop")
	}
}
