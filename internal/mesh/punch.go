package mesh

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"github.com/quic-go/quic-go"
)

// UDP hole punching and the QUIC transport that runs over the punched
// path (docs/mesh-nat-traversal.md §6.3–6.5). One UDP socket carries the
// STUN request, the probes and QUIC, so the external port STUN reports is
// the one the other side's packets arrive on. QUIC's TLS is only the
// transport: each socket has a throwaway self-signed certificate that the
// dialer does not check. The connection is authenticated by alcove-e2ee/1
// on the first stream, exactly as over TCP, and from a punched path the
// client must knock (INV-N1).

// TransportPunched is a session over a UDP path punched with the help of
// the signaling service.
const TransportPunched = "punched"

// punchALPN names the protocol inside QUIC: one bidirectional stream
// carrying alcove-e2ee/1 frames.
const punchALPN = "alcove-punch/1"

const (
	// probeInterval and probeDuration bound what one punch sends: at most
	// probeDuration/probeInterval packets to each of at most
	// punchMaxTargets addresses (§6.3, INV-R5).
	probeInterval   = 200 * time.Millisecond
	probeDuration   = 5 * time.Second
	punchMaxTargets = signalMaxAddrs + 4 // the offer's own, plus addresses probes came from
	// punchMaxActive is how many offers the desktop punches for at once.
	punchMaxActive = 4
	// punchDialTimeout bounds a dialer's whole punch: signaling, STUN, QUIC.
	punchDialTimeout = 12 * time.Second
	stunTimeout      = 900 * time.Millisecond
	natCacheFor      = 30 * time.Second
)

// probeMagic starts every probe. Its first byte is 0, so QUIC never takes a
// probe for one of its packets (QUIC sets 0x40), and bytes 4–8 are not the
// STUN cookie.
var probeMagic = []byte{0x00, 'a', 'l', 'c', 'o', 'v', 'e', 'P'}

func probePacket(sid []byte) []byte {
	return append(append([]byte(nil), probeMagic...), sid...)
}

func parseProbe(b []byte) ([]byte, bool) {
	if len(b) != len(probeMagic)+signalSIDSize || !bytes.Equal(b[:len(probeMagic)], probeMagic) {
		return nil, false
	}
	return b[len(probeMagic):], true
}

// punchQUICConfig keeps a punched path alive (home routers often expire a
// UDP mapping after 30–60 s) and lets the dialer open exactly one stream.
func punchQUICConfig() *quic.Config {
	return &quic.Config{
		HandshakeIdleTimeout:  5 * time.Second,
		MaxIdleTimeout:        45 * time.Second,
		KeepAlivePeriod:       15 * time.Second,
		MaxIncomingStreams:    1,
		MaxIncomingUniStreams: -1,
	}
}

// punchSocket is one UDP socket with a QUIC transport on it.
type punchSocket struct {
	udp *net.UDPConn
	tr  *quic.Transport
	ln  *quic.Listener // nil on a dial-only socket

	mu      sync.Mutex
	stun    map[[stunTransactionSize]byte]chan netip.AddrPort
	probes  map[string]func(netip.AddrPort) // sid → called with a probe's source
	natAt   time.Time
	natMap  netip.AddrPort
	natKind string
	done    chan struct{}
	once    sync.Once
}

// openPunchSocket binds addr ("" or ":0" for any port) and, with listen,
// accepts QUIC connections on it.
func openPunchSocket(addr string, listen bool) (*punchSocket, error) {
	if addr == "" {
		addr = ":0"
	}
	ua, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return nil, err
	}
	udp, err := net.ListenUDP("udp", ua)
	if err != nil {
		return nil, err
	}
	p := &punchSocket{
		udp:    udp,
		tr:     &quic.Transport{Conn: udp},
		stun:   map[[stunTransactionSize]byte]chan netip.AddrPort{},
		probes: map[string]func(netip.AddrPort){},
		done:   make(chan struct{}),
	}
	if listen {
		cert, err := selfSignedCert()
		if err != nil {
			udp.Close()
			return nil, err
		}
		ln, err := p.tr.Listen(&tls.Config{
			Certificates: []tls.Certificate{cert},
			NextProtos:   []string{punchALPN},
			MinVersion:   tls.VersionTLS13,
		}, punchQUICConfig())
		if err != nil {
			udp.Close()
			return nil, err
		}
		p.ln = ln
	}
	go p.readLoop()
	return p, nil
}

func (p *punchSocket) port() uint16 {
	return uint16(p.udp.LocalAddr().(*net.UDPAddr).Port)
}

func (p *punchSocket) close() {
	p.once.Do(func() {
		close(p.done)
		_ = p.tr.Close()
		_ = p.udp.Close()
	})
}

// readLoop takes the packets QUIC does not want: STUN answers and probes.
func (p *punchSocket) readLoop() {
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-p.done; cancel() }()
	buf := make([]byte, 1500)
	for {
		n, from, err := p.tr.ReadNonQUICPacket(ctx, buf)
		if err != nil {
			select {
			case <-p.done:
				return
			default:
			}
			if errors.Is(err, context.Canceled) {
				return
			}
			continue
		}
		src := udpAddrPort(from)
		pkt := buf[:n]
		if sid, ok := parseProbe(pkt); ok {
			p.mu.Lock()
			hook := p.probes[string(sid)]
			p.mu.Unlock()
			if hook != nil {
				hook(src)
			}
			continue
		}
		if isSTUN(pkt) {
			txid, mapped, err := parseSTUNResponse(pkt)
			if err != nil {
				continue
			}
			p.mu.Lock()
			ch := p.stun[txid]
			delete(p.stun, txid)
			p.mu.Unlock()
			if ch != nil {
				ch <- mapped
			}
		}
	}
}

func udpAddrPort(a net.Addr) netip.AddrPort {
	if u, ok := a.(*net.UDPAddr); ok {
		ap := u.AddrPort()
		return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
	}
	ap, _ := netip.ParseAddrPort(a.String())
	return ap
}

// stunQuery asks one STUN server for this socket's external address,
// sending the request twice within stunTimeout.
func (p *punchSocket) stunQuery(ctx context.Context, server netip.AddrPort) (netip.AddrPort, error) {
	req, txid := stunRequest()
	ch := make(chan netip.AddrPort, 1)
	p.mu.Lock()
	p.stun[txid] = ch
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.stun, txid)
		p.mu.Unlock()
	}()
	dst := net.UDPAddrFromAddrPort(server)
	t := time.NewTimer(stunTimeout)
	defer t.Stop()
	resend := time.NewTicker(stunTimeout / 3)
	defer resend.Stop()
	_, _ = p.tr.WriteTo(req, dst)
	for {
		select {
		case m := <-ch:
			return m, nil
		case <-resend.C:
			_, _ = p.tr.WriteTo(req, dst)
		case <-t.C:
			return netip.AddrPort{}, errors.New("STUN timeout")
		case <-ctx.Done():
			return netip.AddrPort{}, ctx.Err()
		case <-p.done:
			return netip.AddrPort{}, net.ErrClosed
		}
	}
}

// natProbe asks the STUN server, from this socket, for its external IPv4
// address, and tells the NAT kind by asking two of the server's addresses
// (PROTOCOL.md §7): the same external port is a cone NAT, different ports
// a symmetric one, no answer at all means UDP does not get out. The result
// is kept for natCacheFor.
func (p *punchSocket) natProbe(ctx context.Context, server string) (netip.AddrPort, string) {
	p.mu.Lock()
	if time.Since(p.natAt) < natCacheFor {
		m, k := p.natMap, p.natKind
		p.mu.Unlock()
		return m, k
	}
	p.mu.Unlock()

	servers := resolveSTUN(ctx, server)
	if len(servers) == 0 {
		return netip.AddrPort{}, natUnknown
	}
	if len(servers) > 2 {
		servers = servers[:2]
	}
	results := make([]netip.AddrPort, len(servers))
	var wg sync.WaitGroup
	for i, s := range servers {
		wg.Go(func() { results[i], _ = p.stunQuery(ctx, s) })
	}
	wg.Wait()
	var got []netip.AddrPort
	for _, r := range results {
		if r.IsValid() {
			got = append(got, r)
		}
	}
	kind := natUnknown
	var mapped netip.AddrPort
	switch {
	case len(got) == 0:
		if ctx.Err() == nil {
			kind = natBlocked
		}
	default:
		mapped = got[0]
		switch {
		case isLocalAddr(mapped.Addr()):
			kind = natOpen
		case len(got) == 2 && got[0].Port() != got[1].Port():
			kind = natSymmetric
		case len(got) == 2:
			kind = natCone
		}
	}
	if ctx.Err() == nil {
		p.mu.Lock()
		p.natAt, p.natMap, p.natKind = time.Now(), mapped, kind
		p.mu.Unlock()
	}
	return mapped, kind
}

// resolveSTUN resolves host:port to at most two IPv4 addresses (the probe
// is for the IPv4 NAT; IPv6 needs none).
func resolveSTUN(ctx context.Context, server string) []netip.AddrPort {
	host, portStr, err := net.SplitHostPort(server)
	if err != nil {
		return nil
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return nil
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return []netip.AddrPort{netip.AddrPortFrom(ip.Unmap(), uint16(port))}
	}
	rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupNetIP(rctx, "ip4", host)
	if err != nil {
		return nil
	}
	var out []netip.AddrPort
	for _, ip := range ips {
		out = append(out, netip.AddrPortFrom(ip.Unmap(), uint16(port)))
	}
	return out
}

// isLocalAddr reports whether ip is one of this machine's addresses.
func isLocalAddr(ip netip.Addr) bool {
	v4, v6 := interfaceAddrs()
	for _, a := range append(v4, v6...) {
		if a == ip {
			return true
		}
	}
	return false
}

// interfaceAddrs lists this machine's private and public IPv4 addresses and
// the IPv6 addresses DirectAddrs would advertise (pickIPv6), skipping
// loopback and link-local.
func interfaceAddrs() (v4, v6 []netip.Addr) {
	var cands []ipv6Cand
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, nil
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok || ipNet.IP == nil || ipNet.IP.IsLoopback() || ipNet.IP.IsLinkLocalUnicast() {
				continue
			}
			if ip4 := ipNet.IP.To4(); ip4 != nil {
				ip, _ := netip.AddrFromSlice(ip4)
				v4 = append(v4, ip)
				continue
			}
			if ip, ok := netip.AddrFromSlice(ipNet.IP); ok && ip.Is6() {
				c := ipv6Cand{iface: iface.Name, ip: ip}
				c.skip, c.stable, c.known = ipv6AddrInfo(iface.Name, ip)
				cands = append(cands, c)
			}
		}
	}
	return v4, pickIPv6(cands)
}

// candidates lists where the other side can send to this socket, best
// first: the STUN-mapped IPv4 address, global IPv6, the IPv4 the
// signaling service saw (with the mapped port) if it differs, LAN IPv4,
// then loopback. At most signalMaxAddrs.
func (p *punchSocket) candidates(mapped netip.AddrPort) []string {
	port := p.port()
	var out []string
	seen := map[netip.AddrPort]bool{}
	add := func(ap netip.AddrPort) {
		if !ap.IsValid() || seen[ap] || len(out) >= signalMaxAddrs {
			return
		}
		seen[ap] = true
		out = append(out, ap.String())
	}
	if mapped.IsValid() && mapped.Addr().Is4() {
		add(mapped)
	}
	v4, v6 := interfaceAddrs()
	for _, ip := range v6 {
		if !ip.IsPrivate() { // global first; ULA after LAN IPv4
			add(netip.AddrPortFrom(ip, port))
		}
	}
	for _, ip := range v4 {
		add(netip.AddrPortFrom(ip, port))
	}
	for _, ip := range v6 {
		add(netip.AddrPortFrom(ip, port))
	}
	add(netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), port))
	return out
}

// punchTargets is the set of addresses one punch sends probes to: the
// other side's candidates, plus any address a probe of this punch came
// from (a NAT may map us to a port it never told STUN about).
type punchTargets struct {
	mu    sync.Mutex
	addrs []netip.AddrPort
	fresh chan netip.AddrPort
}

func newPunchTargets(addrs []netip.AddrPort) *punchTargets {
	t := &punchTargets{fresh: make(chan netip.AddrPort, punchMaxTargets)}
	for _, a := range addrs {
		t.add(a)
	}
	return t
}

// add records a, reporting whether it was new (and room was left).
func (t *punchTargets) add(a netip.AddrPort) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !punchTargetOK(a) || len(t.addrs) >= punchMaxTargets {
		return false
	}
	for _, x := range t.addrs {
		if x == a {
			return false
		}
	}
	t.addrs = append(t.addrs, a)
	select {
	case t.fresh <- a:
	default:
	}
	return true
}

func (t *punchTargets) list() []netip.AddrPort {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]netip.AddrPort(nil), t.addrs...)
}

// watchProbes routes probes carrying sid to targets until the returned
// function is called.
func (p *punchSocket) watchProbes(sid []byte, targets *punchTargets) func() {
	key := string(sid)
	p.mu.Lock()
	p.probes[key] = func(src netip.AddrPort) { targets.add(src) }
	p.mu.Unlock()
	return func() {
		p.mu.Lock()
		delete(p.probes, key)
		p.mu.Unlock()
	}
}

// sendProbes sends a probe to every target each probeInterval for
// probeDuration, or until ctx ends. A probe opens this side's NAT mapping
// and firewall state toward the target, so the other side's packets get in.
func (p *punchSocket) sendProbes(ctx context.Context, sid []byte, targets *punchTargets) {
	pkt := probePacket(sid)
	stop := time.NewTimer(probeDuration)
	defer stop.Stop()
	tick := time.NewTicker(probeInterval)
	defer tick.Stop()
	for {
		for _, a := range targets.list() {
			_, _ = p.tr.WriteTo(pkt, net.UDPAddrFromAddrPort(a))
		}
		select {
		case <-tick.C:
		case <-stop.C:
			return
		case <-ctx.Done():
			return
		case <-p.done:
			return
		}
	}
}

// quicStreamConn is the one stream of a punched QUIC connection as a
// net.Conn. Close closes the whole connection, so a peer blocked reading
// or writing wakes up (INV-C6).
type quicStreamConn struct {
	*quic.Stream
	conn    *quic.Conn
	once    sync.Once
	onClose func()
}

func (c *quicStreamConn) Close() error {
	c.once.Do(func() {
		_ = c.conn.CloseWithError(0, "")
		if c.onClose != nil {
			c.onClose()
		}
	})
	return nil
}

func (c *quicStreamConn) LocalAddr() net.Addr  { return c.conn.LocalAddr() }
func (c *quicStreamConn) RemoteAddr() net.Addr { return c.conn.RemoteAddr() }

// dialQUIC races QUIC connections to targets, started 100 ms apart, plus
// any address a probe arrives from meanwhile, and returns the first
// connection's stream. The others are closed.
func (p *punchSocket) dialQUIC(ctx context.Context, targets *punchTargets) (*quicStreamConn, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		c   *quic.Conn
		err error
	}
	results := make(chan result)
	tlsConf := &tls.Config{
		InsecureSkipVerify: true, // see the comment at the top of the file
		NextProtos:         []string{punchALPN},
		MinVersion:         tls.VersionTLS13,
	}
	started := 0
	dial := func(a netip.AddrPort) {
		started++
		go func() {
			c, err := p.tr.Dial(ctx, net.UDPAddrFromAddrPort(a), tlsConf, punchQUICConfig())
			select {
			case results <- result{c, err}:
			case <-ctx.Done():
				if c != nil {
					_ = c.CloseWithError(0, "")
				}
			}
		}()
	}
	pending := targets.list()
	// Drain what is already in fresh: those are in pending.
	for drained := false; !drained; {
		select {
		case <-targets.fresh:
		default:
			drained = true
		}
	}
	stagger := time.NewTicker(100 * time.Millisecond)
	defer stagger.Stop()
	if len(pending) > 0 {
		dial(pending[0])
		pending = pending[1:]
	}
	var lastErr error
	finished := 0
	for {
		select {
		case r := <-results:
			finished++
			if r.err == nil {
				s, err := r.c.OpenStreamSync(ctx)
				if err != nil {
					_ = r.c.CloseWithError(0, "")
					lastErr = err
					break
				}
				return &quicStreamConn{Stream: s, conn: r.c}, nil
			}
			lastErr = r.err
		case a := <-targets.fresh:
			pending = append(pending, a)
		case <-stagger.C:
			if len(pending) > 0 {
				dial(pending[0])
				pending = pending[1:]
			}
		case <-ctx.Done():
			if lastErr == nil {
				lastErr = ctx.Err()
			}
			return nil, lastErr
		}
		if finished == started && len(pending) == 0 && lastErr != nil {
			// Every attempt failed and no address is left. A probe may
			// still bring one; wait for it while ctx lasts.
			select {
			case a := <-targets.fresh:
				pending = append(pending, a)
			case <-ctx.Done():
				return nil, lastErr
			}
		}
	}
}

// selfSignedCert makes a throwaway ECDSA P-256 certificate (the phone's
// TLS stack accepts P-256 everywhere; the dialer does not verify it).
func selfSignedCert() (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "alcove-punch"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(7 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"alcove-punch"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}
