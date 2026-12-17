package mesh

import (
	"context"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	meshcrypto "github.com/yiyiSmallti/precinct-alcove/internal/mesh/crypto"
)

func TestPublicSource(t *testing.T) {
	cases := map[string]bool{
		"127.0.0.1":           false,
		"::1":                 false,
		"10.1.2.3":            false,
		"172.16.0.9":          false,
		"192.168.1.20":        false,
		"169.254.3.4":         false,
		"fe80::1":             false,
		"fd12:3456::1":        false, // ULA
		"100.101.102.103":     false, // Tailscale
		"fd7a:115c:a1e0::abc": false, // Tailscale
		"::ffff:192.168.1.20": false, // dual-stack listener, mapped private
		"8.8.8.8":             true,
		"::ffff:8.8.8.8":      true,
		"2408:8000::1":        true,
		"2001:db8::1":         true,
	}
	for s, want := range cases {
		addr := &net.TCPAddr{IP: net.ParseIP(s), Port: 1234}
		if _, got := publicSource(addr); got != want {
			t.Errorf("publicSource(%s) = %v, want %v", s, got, want)
		}
	}
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	if _, pub := publicSource(a.RemoteAddr()); pub {
		t.Error("pipe treated as public")
	}
}

func TestKnockGateLimits(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	g := &knockGate{now: func() time.Time { return now }}
	ip := netip.MustParseAddr("2408:8000::1")
	sameNet := netip.MustParseAddr("2408:8000::ffff")

	// Failures from one /64 block it, including other addresses in it.
	for i := 0; i < knockMaxFailures; i++ {
		if !g.admit(ip) {
			t.Fatalf("attempt %d refused before the failure limit", i)
		}
		g.done(ip, false)
	}
	if g.admit(sameNet) {
		t.Fatal("source in a blocked /64 admitted")
	}
	other := netip.MustParseAddr("8.8.4.4")
	if !g.admit(other) {
		t.Fatal("unrelated source refused")
	}
	g.done(other, true)
	now = now.Add(knockBlockDuration + time.Second)
	if !g.admit(ip) {
		t.Fatal("source still blocked after the block expired")
	}
	g.done(ip, true)

	// Attempts per window.
	now = now.Add(knockWindow)
	src := netip.MustParseAddr("1.2.3.4")
	for i := 0; i < knockMaxAttempts; i++ {
		if !g.admit(src) {
			t.Fatalf("attempt %d refused within the per-source limit", i)
		}
		g.done(src, true)
	}
	if g.admit(src) {
		t.Fatal("attempt over the per-source limit admitted")
	}

	// Concurrency cap across sources.
	g2 := &knockGate{now: func() time.Time { return now }}
	for i := 0; i < knockMaxInflight; i++ {
		if !g2.admit(netip.AddrFrom4([4]byte{9, 9, 9, byte(i)})) {
			t.Fatalf("handshake %d refused below the concurrency cap", i)
		}
	}
	if g2.admit(netip.MustParseAddr("9.9.10.1")) {
		t.Fatal("handshake over the concurrency cap admitted")
	}
	g2.done(netip.AddrFrom4([4]byte{9, 9, 9, 0}), true)
	if !g2.admit(netip.MustParseAddr("9.9.10.1")) {
		t.Fatal("slot not released")
	}
}

// publicConn makes a pipe look like a TCP connection from a public address.
type publicConn struct {
	net.Conn
	mu    sync.Mutex
	wrote int
}

func (c *publicConn) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: net.ParseIP("2408:8000::1"), Port: 50000}
}

func (c *publicConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	c.wrote += len(p)
	c.mu.Unlock()
	return c.Conn.Write(p)
}

func (c *publicConn) written() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.wrote
}

// inboundFrom runs one client handshake against host.handleInbound over a
// pipe; public makes the host see a public source address. It returns the
// client's error and how many bytes the host wrote.
func inboundFrom(t *testing.T, host *Manager, id string, lp meshcrypto.LocalPeer, public bool) (error, int) {
	t.Helper()
	a, b := net.Pipe()
	var srv net.Conn = b
	pc := &publicConn{Conn: b}
	if public {
		srv = pc
	}
	go host.handleInbound(context.Background(), srv, TransportDirect)
	lp.DeviceID = id
	sc, err := meshcrypto.HandshakeClient(a, lp, nil)
	if err == nil {
		t.Cleanup(func() { _ = sc.Close() })
	} else {
		_ = a.Close()
	}
	return err, pc.written()
}

// INV-N1 end to end: a trusted device reaching the host from a public
// address must knock; without it (or with a wrong one) the host writes
// nothing. From a private address the knock stays optional.
func TestInv_KnockInbound(t *testing.T) {
	host, _ := newInvManager(t, "host")
	pk := invKey(t)
	trustPeer(t, host, "phone", pk, nil)
	hostPub := invPub(host.PrivateKey)

	if err, n := inboundFrom(t, host, "phone", meshcrypto.LocalPeer{PrivateKey: pk}, true); err == nil || n != 0 {
		t.Fatalf("public, no knock: err %v, host wrote %d bytes", err, n)
	}
	if err, n := inboundFrom(t, host, "phone", meshcrypto.LocalPeer{PrivateKey: pk, KnockKey: invPub(invKey(t))}, true); err == nil || n != 0 {
		t.Fatalf("public, wrong knock: err %v, host wrote %d bytes", err, n)
	}
	if err, _ := inboundFrom(t, host, "phone", meshcrypto.LocalPeer{PrivateKey: pk, KnockKey: hostPub}, true); err != nil {
		t.Fatalf("public, valid knock: %v", err)
	}
	if err, _ := inboundFrom(t, host, "phone", meshcrypto.LocalPeer{PrivateKey: pk}, false); err != nil {
		t.Fatalf("private, no knock: %v", err)
	}
}

// After an outbound Connect the stored addresses are the ones the peer just
// advertised in the handshake, not the stale ones used to reach it.
func TestFix_ConnectRefreshesPeerAddrs(t *testing.T) {
	local, _ := newInvManager(t, "local")
	rk := invKey(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	fresh := []string{"[2408:8000::1]:29443", ln.Addr().String()}
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		sc, err := meshcrypto.HandshakeServer(c, meshcrypto.LocalPeer{DeviceID: "desk", PrivateKey: rk, DirectAddrs: fresh}, nil)
		if err == nil {
			t.Cleanup(func() { _ = sc.Close() })
		}
	}()
	trustPeer(t, local, "desk", rk, []string{"127.0.0.1:1", ln.Addr().String()})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := local.Connect(ctx, "desk"); err != nil {
		t.Fatal(err)
	}
	p, ok, err := local.Peers.Get("desk")
	if err != nil || !ok {
		t.Fatalf("peer gone: %v", err)
	}
	if len(p.DirectAddrs) != 2 || p.DirectAddrs[0] != fresh[0] || p.DirectAddrs[1] != fresh[1] {
		t.Fatalf("stored addrs = %v, want %v", p.DirectAddrs, fresh)
	}
}

func TestPickIPv6(t *testing.T) {
	a := netip.MustParseAddr
	got := pickIPv6([]ipv6Cand{
		{iface: "en0", ip: a("fe80::1")},                                    // link-local
		{iface: "en0", ip: a("2408:8000:1:2::99"), known: true, skip: true}, // temporary
		{iface: "en0", ip: a("2408:8000:1:2::50")},
		{iface: "en0", ip: a("2408:8000:1:2::10"), known: true, stable: true},
		{iface: "en0", ip: a("2408:8000:1:2:0211:22ff:fe33:4455")}, // EUI-64
		{iface: "en0", ip: a("fd00:1::5")},                         // ULA
		{iface: "en0", ip: a("2408:8000:1:3::5")},
		{iface: "en1", ip: a("2001:db8:9::1")},
		{iface: "en1", ip: a("2001:db8:a::1")},
		{iface: "en1", ip: a("2001:db8:b::1")},
		{iface: "en2", ip: a("2001:db8:c::1")},
		{iface: "en0", ip: a("::ffff:1.2.3.4")},
	})
	want := []string{"2408:8000:1:2::10", "2408:8000:1:3::5", "2001:db8:9::1", "2001:db8:a::1"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i].String() != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}

	// Without flags: one per /64, non-EUI-64 preferred, then the smallest.
	got = pickIPv6([]ipv6Cand{
		{iface: "en0", ip: a("2408:8000:1:2:0211:22ff:fe33:4455")},
		{iface: "en0", ip: a("2408:8000:1:2::9")},
		{iface: "en0", ip: a("2408:8000:1:2::7")},
	})
	if len(got) != 1 || got[0].String() != "2408:8000:1:2::7" {
		t.Fatalf("fallback pick = %v", got)
	}
}

// INV-N3 on this machine: whatever the interfaces are, DirectAddrs never
// advertises link-local or loopback IPv6 and stays within the IPv6 cap.
func TestInv_DirectAddrsIPv6(t *testing.T) {
	m, _ := newInvManager(t, "host")
	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	m.mu.Lock()
	m.ln = ln
	m.mu.Unlock()
	n6 := 0
	for _, s := range m.DirectAddrs() {
		ap, err := netip.ParseAddrPort(s)
		if err != nil {
			t.Fatalf("bad addr %q: %v", s, err)
		}
		ip := ap.Addr()
		if ip.Is6() {
			n6++
			if ip.IsLinkLocalUnicast() || ip.IsLoopback() || ip.Zone() != "" {
				t.Fatalf("advertised %s", s)
			}
		}
	}
	if n6 > maxIPv6Total {
		t.Fatalf("%d IPv6 addresses advertised", n6)
	}
	t.Logf("DirectAddrs: %v", m.DirectAddrs())
}
