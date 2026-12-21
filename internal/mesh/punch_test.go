package mesh

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	meshcrypto "github.com/yiyiSmallti/precinct-alcove/internal/mesh/crypto"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/signaltest"
)

func loopback(port uint16) netip.AddrPort {
	return netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), port)
}

// Two punch sockets on loopback: each probes the other, a probe's source
// is learned as a target, QUIC comes up over the same sockets, and closing
// one end's stream wakes the other's blocked read (INV-C6).
func TestPunchSocketsProbeAndQUIC(t *testing.T) {
	a, err := openPunchSocket("127.0.0.1:0", true)
	if err != nil {
		t.Fatal(err)
	}
	defer a.close()
	b, err := openPunchSocket("127.0.0.1:0", false)
	if err != nil {
		t.Fatal(err)
	}
	defer b.close()
	sid := make([]byte, 16)
	_, _ = rand.Read(sid)

	// a knows nothing of b yet; b's probes teach it.
	ta := newPunchTargets(nil)
	stopA := a.watchProbes(sid, ta)
	defer stopA()
	tb := newPunchTargets([]netip.AddrPort{loopback(a.port())})
	stopB := b.watchProbes(sid, tb)
	defer stopB()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go b.sendProbes(ctx, sid, tb)
	deadline := time.Now().Add(2 * time.Second)
	for len(ta.list()) == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if got := ta.list(); len(got) != 1 || got[0] != loopback(b.port()) {
		t.Fatalf("a learned %v from probes, want %v", got, loopback(b.port()))
	}

	accepted := make(chan net.Conn, 1)
	go func() {
		c, err := a.ln.Accept(ctx)
		if err != nil {
			return
		}
		s, err := c.AcceptStream(ctx)
		if err != nil {
			return
		}
		accepted <- &quicStreamConn{Stream: s, conn: c}
	}()
	client, err := b.dialQUIC(ctx, tb)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	var server net.Conn
	select {
	case server = <-accepted:
	case <-ctx.Done():
		t.Fatal("no stream accepted")
	}
	buf := make([]byte, 5)
	if _, err := io.ReadFull(server, buf); err != nil || string(buf) != "hello" {
		t.Fatalf("read %q %v", buf, err)
	}
	if got := udpAddrPort(server.RemoteAddr()); got != loopback(b.port()) {
		t.Errorf("server sees %v, want the dialer's punch socket %v", got, loopback(b.port()))
	}
	readErr := make(chan error, 1)
	go func() {
		_, err := server.Read(buf)
		readErr <- err
	}()
	time.Sleep(50 * time.Millisecond)
	client.Close()
	select {
	case err := <-readErr:
		if err == nil {
			t.Error("read after close returned no error")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("closing the dialer's stream did not wake the server's read")
	}
}

// punchPair is a desktop with hole punching on (registered at a fake
// signaling service, a fake STUN server) and a dialer.
type punchPair struct {
	host, dialer *Manager
	sig          *signaltest.Server
	stun         *signaltest.STUN
}

func newPunchPair(t *testing.T) *punchPair {
	t.Helper()
	sig := signaltest.Start()
	t.Cleanup(sig.Close)
	stun, err := signaltest.StartSTUN()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stun.Close)
	host, _ := newInvManager(t, "host")
	host.listenAddr = "127.0.0.1:0"
	host.punch.stun = stun.Addr
	host.ConfigurePunch(true, sig.URL)
	if err := host.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(host.Close)
	dialer, _ := newInvManager(t, "dialer")
	dialer.punch.stun = stun.Addr
	t.Cleanup(dialer.Close)
	p := &punchPair{host: host, dialer: dialer, sig: sig, stun: stun}
	p.waitRegistered(t)
	return p
}

func (p *punchPair) waitRegistered(t *testing.T) {
	t.Helper()
	rid := deriveSignalKeys(invPub(p.host.PrivateKey)).rid
	deadline := time.Now().Add(5 * time.Second)
	for !(p.sig.Registered(rid) && p.host.PunchStatus().State == "registered") {
		if time.Now().After(deadline) {
			t.Fatalf("host never registered: %+v", p.host.PunchStatus())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A pairing code that carries no address at all: the only way in is the
// punch. The pairing succeeds over QUIC, the code's one-time token works
// there, and the next Connect (to a record whose addresses are dead) punches
// again.
func TestPunchPairAndConnect(t *testing.T) {
	p := newPunchPair(t)
	code, _, err := p.host.GeneratePairingCode(time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	inv, err := DecodeInvite(code)
	if err != nil {
		t.Fatal(err)
	}
	if inv.Signal != p.sig.URL {
		t.Fatalf("pairing code signal = %q, want %q", inv.Signal, p.sig.URL)
	}
	inv.Addrs = nil
	code, _ = EncodeInvite(inv)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	rc, err := p.dialer.PairWithCode(ctx, code)
	if err != nil {
		t.Fatalf("pair over punch: %v", err)
	}
	if rc.Transport != TransportPunched {
		t.Fatalf("transport %s, want %s", rc.Transport, TransportPunched)
	}
	var out map[string]bool
	if err := rc.Call(ctx, MethodSnapshot, nil, &out); err != nil {
		t.Fatalf("call over punch: %v", err)
	}
	peer, ok, _ := p.dialer.Peers.Get("host")
	if !ok || peer.Signal != p.sig.URL {
		t.Fatalf("dialer's record: %+v", peer)
	}
	if !waitInbound(p.host, "dialer", 1) {
		t.Fatal("host has no inbound session")
	}
	p.dialer.Disconnect("host")
	if !waitInbound(p.host, "dialer", 0) {
		t.Fatal("closing the punched session did not end the host's")
	}

	// Dead direct addresses: Connect punches.
	peer.DirectAddrs = []string{"127.0.0.1:1"}
	if err := p.dialer.Peers.Upsert(*peer); err != nil {
		t.Fatal(err)
	}
	rc, err = p.dialer.Connect(ctx, "host")
	if err != nil {
		t.Fatalf("connect over punch: %v", err)
	}
	if rc.Transport != TransportPunched {
		t.Fatalf("transport %s, want punched", rc.Transport)
	}
	offers, answers := p.sig.Counts()
	if offers != 2 || answers != 2 {
		t.Errorf("service passed %d offers and %d answers, want 2 and 2", offers, answers)
	}
}

// On the same network a direct address answers before the punch starts:
// the signaling service never hears of the connection.
func TestDirectFirstLeavesSignalAlone(t *testing.T) {
	p := newPunchPair(t)
	code, _, err := p.host.GeneratePairingCode(time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rc, err := p.dialer.PairWithCode(ctx, code)
	if err != nil {
		t.Fatal(err)
	}
	if rc.Transport != TransportDirect {
		t.Fatalf("transport %s, want direct", rc.Transport)
	}
	time.Sleep(punchStartDelay + 300*time.Millisecond)
	if offers, _ := p.sig.Counts(); offers != 0 {
		t.Errorf("a direct connection sent %d offers", offers)
	}
}

// A punched connection must knock, whatever its source: a client that
// does not know the host's key gets no byte back.
func TestPunchedConnectionRequiresKnock(t *testing.T) {
	p := newPunchPair(t)
	trustPeer(t, p.host, "dialer", p.dialer.PrivateKey, nil)
	port := p.host.PunchStatus().Port
	sock, err := openPunchSocket("127.0.0.1:0", false)
	if err != nil {
		t.Fatal(err)
	}
	defer sock.close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	dial := func() net.Conn {
		c, err := sock.dialQUIC(ctx, newPunchTargets([]netip.AddrPort{loopback(uint16(port))}))
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	local := meshcrypto.LocalPeer{DeviceID: "dialer", DeviceName: "dialer-dev", PrivateKey: p.dialer.PrivateKey}

	// No knock: the hello goes out, nothing comes back.
	c := dial()
	rec := &recordingConn{Conn: c}
	if _, err := meshcrypto.HandshakeClient(rec, local, nil); err == nil {
		t.Fatal("handshake without a knock succeeded")
	}
	if rec.read > 0 {
		t.Fatalf("host answered %d bytes to a hello without a knock", rec.read)
	}
	c.Close()

	// With the knock the same device gets in.
	c = dial()
	local.KnockKey = invPub(p.host.PrivateKey)
	sc, err := meshcrypto.HandshakeClient(c, local, nil)
	if err != nil {
		t.Fatalf("handshake with the knock: %v", err)
	}
	sc.Close()
}

type recordingConn struct {
	net.Conn
	read int
}

func (r *recordingConn) Read(b []byte) (int, error) {
	n, err := r.Conn.Read(b)
	r.read += n
	return n, err
}

// An offer the desktop cannot open (sealed under another key, stale, or
// replayed) makes it send nothing anywhere (INV-R5).
func TestBadOffersSendNothing(t *testing.T) {
	p := newPunchPair(t)
	target, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	tport := uint16(target.LocalAddr().(*net.UDPAddr).Port)
	keys := deriveSignalKeys(invPub(p.host.PrivateKey))
	offer := func(k signalKeys, ts time.Time, sid []byte) {
		sealed, err := k.seal(sealOffer, sid, candidateList{V: 1, TS: ts.Unix(), Addrs: []string{loopback(tport).String()}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !p.sig.Offer(keys.rid, sid, sealed) {
			t.Fatal("host not registered")
		}
	}
	received := func(within time.Duration) int {
		n := 0
		buf := make([]byte, 64)
		end := time.Now().Add(within)
		for {
			_ = target.SetReadDeadline(end)
			if _, _, err := target.ReadFromUDP(buf); err != nil {
				return n
			}
			n++
		}
	}
	sid := func() []byte { b := make([]byte, 16); _, _ = rand.Read(b); return b }

	offer(deriveSignalKeys(invPub(invKey(t))), time.Now(), sid())
	offer(keys, time.Now().Add(-5*time.Minute), sid())
	if n := received(time.Second); n != 0 {
		t.Fatalf("forged or stale offers made the host send %d packets", n)
	}

	// A good offer is probed, within bounds; its replay is not.
	s := sid()
	offer(keys, time.Now(), s)
	n := received(probeDuration + time.Second)
	if n == 0 {
		t.Fatal("a good offer was not probed")
	}
	if max := int(probeDuration/probeInterval) + 2; n > max {
		t.Errorf("one offer sent %d probes to one address, more than %d", n, max)
	}
	offer(keys, time.Now(), s)
	if n := received(time.Second); n != 0 {
		t.Fatalf("a replayed offer was probed again (%d packets)", n)
	}
}

// Failures are told apart: the service down, the desktop not registered.
func TestPunchDialFailures(t *testing.T) {
	m, _ := newInvManager(t, "dialer")
	defer m.Close()
	stun, err := signaltest.StartSTUN()
	if err != nil {
		t.Fatal(err)
	}
	defer stun.Close()
	m.punch.stun = stun.Addr
	pub := invPub(invKey(t))
	ctx := context.Background()

	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	dead := "ws://" + ln.Addr().String()
	ln.Close()
	_, err = m.punchDial(ctx, dead, pub, func() {})
	var pe *PunchError
	if !errors.As(err, &pe) || pe.Kind != PunchUnreachable {
		t.Fatalf("dead service: %v", err)
	}
	if !strings.Contains(pe.Error(), "协调服务") {
		t.Errorf("message %q", pe.Error())
	}

	sig := signaltest.Start()
	defer sig.Close()
	_, err = m.punchDial(ctx, sig.URL, pub, func() {})
	if !errors.As(err, &pe) || pe.Kind != PunchOffline {
		t.Fatalf("unregistered desktop: %v", err)
	}
}

// The switch: off by default, on only while remote control is allowed,
// off again when turned off; the pairing code says so.
func TestPunchFollowsSettings(t *testing.T) {
	sig := signaltest.Start()
	defer sig.Close()
	m, _ := newInvManager(t, "host")
	m.listenAddr = "127.0.0.1:0"
	if err := m.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	rid := deriveSignalKeys(invPub(m.PrivateKey)).rid
	if st := m.PunchStatus(); st.Enabled || st.State != "off" || m.OutsideReachable() {
		t.Fatalf("default: %+v", st)
	}
	code, _, _ := m.GeneratePairingCode(time.Minute)
	if inv, _ := DecodeInvite(code); inv.Signal != "" {
		t.Fatal("a pairing code names the service while punching is off")
	}
	wait := func(want bool) {
		t.Helper()
		end := time.Now().Add(5 * time.Second)
		for sig.Registered(rid) != want {
			if time.Now().After(end) {
				t.Fatalf("registered = %v, want %v (%+v)", !want, want, m.PunchStatus())
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	m.ConfigurePunch(true, sig.URL)
	wait(true)
	if !m.OutsideReachable() {
		t.Error("not reachable from outside with punching on")
	}
	m.Configure(context.Background(), false, "")
	wait(false)
	if st := m.PunchStatus(); st.State != "off" || st.Detail == "" {
		t.Errorf("remote control off: %+v", st)
	}
	m.Configure(context.Background(), true, "")
	wait(true)
	// The service drops the connection: the desktop registers again.
	sig.Kick()
	wait(false)
	wait(true)
	m.ConfigurePunch(false, sig.URL)
	wait(false)
	if st := m.PunchStatus(); st.State != "off" || st.Port != 0 {
		t.Errorf("switched off: %+v", st)
	}
}

// A transient STUN failure must not be cached for natCacheFor, or retries
// would keep advertising no public address.
func TestNatProbeDoesNotCacheFailure(t *testing.T) {
	s, err := openPunchSocket("127.0.0.1:0", false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	// A dead UDP port: first probe times out (natBlocked).
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dead := pc.LocalAddr().String()
	pc.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	mapped, _ := s.natProbe(ctx, dead)
	cancel()
	if mapped.IsValid() {
		t.Fatalf("dead STUN returned %v", mapped)
	}
	// Now query a live STUN server immediately: it must not return the cached failure.
	stun, err := signaltest.StartSTUN()
	if err != nil {
		t.Fatal(err)
	}
	defer stun.Close()
	mapped, _ = s.natProbe(context.Background(), stun.Addr)
	if !mapped.IsValid() {
		t.Fatalf("live STUN after failure was not probed (cached failure)")
	}
}

func TestSymmetricSprayPorts(t *testing.T) {
	ports := symmetricSprayPorts(20000, 8, 40, 100)
	if len(ports) != 8+40+100 {
		t.Fatalf("got %d ports, want %d", len(ports), 8+40+100)
	}
	seen := map[uint16]bool{}
	for _, p := range ports {
		if p < 1024 {
			t.Fatalf("privileged port %d", p)
		}
		if p == 20000 {
			t.Fatalf("basePort 20000 should be omitted")
		}
		if seen[p] {
			t.Fatalf("duplicate port %d", p)
		}
		seen[p] = true
	}
	// Sequential ahead ports must come first.
	for i := 0; i < 40; i++ {
		if want := uint16(20001 + i); ports[i] != want {
			t.Fatalf("ports[%d] = %d, want %d", i, ports[i], want)
		}
	}
}

func TestWatchProbesEchoesImmediately(t *testing.T) {
	srv, err := openPunchSocket("127.0.0.1:0", false)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.close()

	sid := make([]byte, signalSIDSize)
	for i := range sid {
		sid[i] = byte(i + 1)
	}
	targets := newPunchTargets(nil)
	stop := srv.watchProbes(sid, targets)
	defer stop()

	cli, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	pkt := probePacket(sid)
	if _, err := cli.WriteToUDP(pkt, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(srv.port())}); err != nil {
		t.Fatal(err)
	}
	_ = cli.SetReadDeadline(time.Now().Add(time.Second))
	buf := make([]byte, 64)
	n, _, err := cli.ReadFromUDP(buf)
	if err != nil {
		t.Fatalf("did not receive probe echo: %v", err)
	}
	if string(buf[:n]) != string(pkt) {
		t.Fatalf("echo mismatch: got %x, want %x", buf[:n], pkt)
	}
}

func TestFinishPunchOnlyForAuthenticatedEndpoint(t *testing.T) {
	m := &Manager{}
	a, b := loopback(50001), loopback(50002)
	target := newPunchTargets([]netip.AddrPort{loopback(50000)})
	ctx, done := m.trackAnswer(context.Background(), target)
	defer done()
	other, stop := m.trackAnswer(context.Background(), newPunchTargets([]netip.AddrPort{b}))
	defer stop()
	target.add(a) // NAT-rewritten source learned from a probe
	m.finishPunchTo(a)
	if ctx.Err() == nil || other.Err() != nil {
		t.Fatal("stopped the wrong probes")
	}
}
