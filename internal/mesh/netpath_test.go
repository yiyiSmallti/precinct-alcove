package mesh

import (
	"context"
	"net"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"
)

// The punch tests run on loopback, which a socket bound to a physical
// interface cannot use, and on machines that may run a proxy in TUN mode
// (the developer's): they get the ordinary path unless a test says
// otherwise.
func TestMain(m *testing.M) {
	detectNetPath = func() netPath { return netPath{} }
	os.Exit(m.Run())
}

func TestIsFakeIPAndTunnelNames(t *testing.T) {
	for _, s := range []string{"198.18.0.1", "198.19.255.254", "28.0.0.5", "fdfe:dcba:9876::1", "::ffff:198.18.0.202"} {
		if !isFakeIP(netip.MustParseAddr(s)) {
			t.Errorf("%s should be fake", s)
		}
	}
	for _, s := range []string{"198.17.255.255", "198.20.0.1", "192.168.1.5", "100.64.0.1", "2001:db8::1", "29.0.0.1"} {
		if isFakeIP(netip.MustParseAddr(s)) {
			t.Errorf("%s should be real", s)
		}
	}
	for _, n := range []string{"utun1024", "utun4", "tun0", "Meta", "Mihomo", "wintun", "tailscale0", "wg0", "Clash", "sing-tun"} {
		if !isTunnelName(n) {
			t.Errorf("%s should be a tunnel", n)
		}
	}
	for _, n := range []string{"en0", "en1", "eth0", "wlan0", "ppp0", "Ethernet", "Wi-Fi", "WLAN"} {
		if isTunnelName(n) {
			t.Errorf("%s should not be a tunnel", n)
		}
	}
}

// TestChoosePathSkipsTunnels runs choosePath on this machine's real
// interfaces with a made-up source address: one of a tunnel, one of a
// physical interface.
func TestChoosePathSkipsTunnels(t *testing.T) {
	ifaces, err := net.Interfaces()
	if err != nil {
		t.Skip(err)
	}
	var phys *net.Interface
	var physAddr netip.Addr
	for i := range ifaces {
		it := ifaces[i]
		if it.Flags&net.FlagUp == 0 || it.Flags&net.FlagLoopback != 0 || isTunnelName(it.Name) || !usableV4(it) {
			continue
		}
		addrs, _ := it.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
				physAddr, _ = netip.AddrFromSlice(n.IP.To4())
				phys = &it
				break
			}
		}
		if phys != nil {
			break
		}
	}
	if phys == nil {
		t.Skip("no physical interface with IPv4")
	}

	// The ordinary case: the internet goes out by a physical interface.
	if p := choosePath(ifaces, physAddr, []int{phys.Index}); p.Tunnel != "" || p.PhysIndex != 0 {
		t.Fatalf("ordinary path = %+v, want nothing to bind", p)
	}

	// A proxy's TUN device took the internet: a made-up utun interface
	// that owns the source address.
	tun := net.Interface{Index: 9999, Name: "utun1024", Flags: net.FlagUp | net.FlagPointToPoint}
	withTun := append(append([]net.Interface(nil), ifaces...), tun)
	src := netip.MustParseAddr("198.18.0.1")
	// choosePath can't read the made-up interface's addresses; the fake
	// source address alone marks the tunnel.
	p := choosePath(withTun, src, []int{tun.Index, phys.Index})
	if p.Tunnel == "" {
		t.Fatalf("tunnel not noticed: %+v", p)
	}
	if p.PhysIndex != phys.Index || p.Phys != phys.Name {
		t.Fatalf("bound to %s (%d), want %s (%d): the tunnel's default route must be skipped", p.Phys, p.PhysIndex, phys.Name, phys.Index)
	}
	if !strings.Contains(p.note(true), phys.Name) || !strings.Contains(p.note(false), "关掉 TUN") {
		t.Fatalf("notes: %q / %q", p.note(true), p.note(false))
	}

	// No routing table (Windows): still a physical interface.
	if p := choosePath(withTun, src, nil); p.PhysIndex == 0 || isTunnelName(p.Phys) {
		t.Fatalf("fallback chose %+v", p)
	}
}

// TestCandidatesSkipFakeAndBound: a fake STUN answer is never offered, and
// a socket bound to an interface offers only that interface's addresses
// and no loopback.
func TestCandidatesSkipFakeAndBound(t *testing.T) {
	s, err := openPunchSocket("127.0.0.1:0", false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	fake := netip.MustParseAddrPort("198.18.0.7:40000")
	for _, c := range s.candidates(fake) {
		ap := netip.MustParseAddrPort(c)
		if isFakeIP(ap.Addr()) {
			t.Fatalf("fake address offered: %v", c)
		}
	}
	got := s.candidates(netip.MustParseAddrPort("203.0.113.9:40000"))
	if got[0] != "203.0.113.9:40000" || got[len(got)-1] != netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), s.port()).String() {
		t.Fatalf("unbound candidates = %v", got)
	}

	// Pretend it is bound to an interface that does not exist: nothing
	// local is left but the mapped address.
	s.bound, s.path = true, netPath{Tunnel: "utun1024", Phys: "none", PhysIndex: 99999}
	got = s.candidates(netip.MustParseAddrPort("203.0.113.9:40000"))
	if len(got) != 1 || got[0] != "203.0.113.9:40000" {
		t.Fatalf("bound candidates = %v, want only the mapped address", got)
	}

	for _, a := range []string{"198.18.0.9:1", "28.1.2.3:4", "[fdfe:dcba:9876::5]:6"} {
		if punchTargetOK(netip.MustParseAddrPort(a)) {
			t.Fatalf("target %s accepted", a)
		}
	}
}

// TestResolveSTUNRefusesFake: a literal fake address is no STUN server.
func TestResolveSTUNRefusesFake(t *testing.T) {
	if got := resolveSTUN(context.Background(), "198.18.0.202:3478", netPath{}, false); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
	if got := resolveSTUN(context.Background(), "203.0.113.1:3478", netPath{}, false); len(got) != 1 {
		t.Fatalf("got %v", got)
	}
}

// TestLiveNetPath checks the real thing on a machine with a proxy in TUN
// mode (ALCOVE_LIVE_NET=1): the socket binds to the physical interface,
// stun.cloudflare.com resolves to a real address, and STUN over the bound
// socket reports a different (the home) public address than over an
// unbound one (the proxy's).
func TestLiveNetPath(t *testing.T) {
	if os.Getenv("ALCOVE_LIVE_NET") == "" {
		t.Skip("set ALCOVE_LIVE_NET=1 to run against the real network")
	}
	path := probeNetPath()
	t.Logf("path: %+v", path)

	detectNetPath = probeNetPath
	defer func() { detectNetPath = func() netPath { return netPath{} } }()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	bound, err := openPunchSocket(":0", true)
	if err != nil {
		t.Fatal(err)
	}
	defer bound.close()
	t.Logf("bound socket: bound=%v note=%q", bound.bound, bound.path.note(bound.bound))
	servers := resolveSTUN(ctx, DefaultSTUNServer, bound.path, bound.bound)
	t.Logf("%s resolves to %v", DefaultSTUNServer, servers)
	for _, s := range servers {
		if isFakeIP(s.Addr()) {
			t.Fatalf("fake STUN address %v", s)
		}
	}
	m1, k1 := bound.natProbe(ctx, DefaultSTUNServer)
	t.Logf("bound socket: mapped %v, NAT %q, candidates %v", m1, k1, bound.candidates(m1))

	detectNetPath = func() netPath { return netPath{} }
	plain, err := openPunchSocket(":0", false)
	if err != nil {
		t.Fatal(err)
	}
	defer plain.close()
	if len(servers) > 0 {
		m2, err := plain.stunQuery(ctx, servers[0])
		t.Logf("unbound socket: mapped %v (%v)", m2, err)
		if path.Tunnel != "" && m1.IsValid() && m2.IsValid() && m1.Addr() == m2.Addr() {
			t.Errorf("bound and unbound sockets map to the same address %v: the tunnel was not bypassed", m1.Addr())
		}
	}
	if path.Tunnel != "" && !m1.IsValid() {
		t.Errorf("STUN over the bound socket got no answer")
	}
	if path.Tunnel == "" || !m1.IsValid() || len(servers) == 0 {
		return
	}

	// A punch from a foreign network: the unbound socket's packets leave
	// by the proxy (its exit plays a phone on 4G) and must get through the
	// home NAT to the bound socket, as the phone's would.
	m2, err := plain.stunQuery(ctx, servers[0])
	if err != nil {
		t.Fatal(err)
	}
	sid := make([]byte, signalSIDSize)
	toPlain, toBound := newPunchTargets([]netip.AddrPort{m2}), newPunchTargets([]netip.AddrPort{m1})
	defer bound.watchProbes(sid, toPlain)()
	defer plain.watchProbes(sid, toBound)()
	go bound.sendProbes(ctx, sid, toPlain)
	go plain.sendProbes(ctx, sid, toBound)
	accepted := make(chan error, 1)
	go func() {
		c, err := bound.ln.Accept(ctx)
		if err == nil {
			t.Logf("bound socket accepted QUIC from %v", c.RemoteAddr())
			c.CloseWithError(0, "")
		}
		accepted <- err
	}()
	c, err := plain.dialQUIC(ctx, toBound)
	if err != nil {
		t.Fatalf("punch from the proxy's exit to the home address failed: %v", err)
	}
	t.Logf("punched QUIC to %v", c.RemoteAddr())
	c.Close()
	if err := <-accepted; err != nil {
		t.Fatal(err)
	}
}
