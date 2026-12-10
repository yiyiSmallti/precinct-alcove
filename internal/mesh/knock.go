package mesh

import (
	"net"
	"net/netip"
	"sync"
	"time"
)

// Connections from public source addresses must knock (crypto.KnockMAC)
// before the host says anything, and are rate limited; see
// docs/mesh-nat-traversal.md §3. Connections from the local network,
// Tailscale and the relay keep working without a knock.

var (
	tailscaleV4 = netip.MustParsePrefix("100.64.0.0/10")
	tailscaleV6 = netip.MustParsePrefix("fd7a:115c:a1e0::/48")
)

// publicSource reports whether a direct inbound connection came from a
// public address. Loopback, RFC 1918, link-local, IPv6 ULA (fc00::/7) and
// Tailscale (100.64.0.0/10, fd7a:115c:a1e0::/48) are not public; neither is
// anything that is not a TCP address (pipes, relay-spliced streams).
func publicSource(a net.Addr) (netip.Addr, bool) {
	tcp, ok := a.(*net.TCPAddr)
	if !ok || tcp == nil {
		return netip.Addr{}, false
	}
	ip, ok := netip.AddrFromSlice(tcp.IP)
	if !ok {
		return netip.Addr{}, false
	}
	ip = ip.Unmap()
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() ||
		tailscaleV4.Contains(ip) || tailscaleV6.Contains(ip) {
		return ip, false
	}
	return ip, true
}

// sourceKey groups public sources for rate limiting: one IPv4 address, or
// one IPv6 /64 (a single home or phone usually owns a whole /64).
func sourceKey(ip netip.Addr) netip.Prefix {
	if ip.Is4() {
		return netip.PrefixFrom(ip, 32)
	}
	p, _ := ip.Prefix(64)
	return p
}

const (
	knockMaxInflight   = 16               // concurrent handshakes from public sources
	knockWindow        = time.Minute      // per-source attempt window
	knockMaxAttempts   = 30               // attempts per source per window
	knockMaxFailures   = 5                // failures before a source is blocked
	knockBlockDuration = 10 * time.Minute // how long a failing source stays blocked
	knockMaxSources    = 4096             // tracked sources before old ones are pruned
)

type knockSource struct {
	windowStart  time.Time
	attempts     int
	failures     int
	blockedUntil time.Time
	lastSeen     time.Time
}

// knockGate bounds handshakes from public sources: at most knockMaxInflight
// at once, at most knockMaxAttempts per source per minute, and a source that
// failed knockMaxFailures times in a row is ignored for knockBlockDuration.
type knockGate struct {
	mu       sync.Mutex
	inflight int
	sources  map[netip.Prefix]*knockSource
	now      func() time.Time
}

// admit reserves a handshake slot for a public source. It returns false when
// the connection should be dropped without a reply; on true the caller must
// call done with the handshake's outcome.
func (g *knockGate) admit(ip netip.Addr) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.clock()
	if g.sources == nil {
		g.sources = map[netip.Prefix]*knockSource{}
	}
	key := sourceKey(ip)
	s := g.sources[key]
	if s == nil {
		if len(g.sources) >= knockMaxSources {
			g.pruneLocked(now)
			if len(g.sources) >= knockMaxSources {
				// Every tracked source is blocked: a flood from many
				// addresses. Refuse newcomers rather than grow without bound.
				return false
			}
		}
		s = &knockSource{windowStart: now}
		g.sources[key] = s
	}
	s.lastSeen = now
	if now.Before(s.blockedUntil) {
		return false
	}
	if now.Sub(s.windowStart) >= knockWindow {
		s.windowStart, s.attempts = now, 0
	}
	if s.attempts >= knockMaxAttempts || g.inflight >= knockMaxInflight {
		return false
	}
	s.attempts++
	g.inflight++
	return true
}

// done releases the slot admit reserved and records the outcome.
func (g *knockGate) done(ip netip.Addr, ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.inflight--
	s := g.sources[sourceKey(ip)]
	if s == nil {
		return
	}
	if ok {
		s.failures = 0
		return
	}
	s.failures++
	if s.failures >= knockMaxFailures {
		s.failures = 0
		s.blockedUntil = g.clock().Add(knockBlockDuration)
	}
}

func (g *knockGate) clock() time.Time {
	if g.now != nil {
		return g.now()
	}
	return time.Now()
}

// pruneLocked forgets sources that are neither blocked nor seen recently;
// if that frees nothing, it forgets all unblocked sources.
func (g *knockGate) pruneLocked(now time.Time) {
	for k, s := range g.sources {
		if now.After(s.blockedUntil) && now.Sub(s.lastSeen) > knockWindow {
			delete(g.sources, k)
		}
	}
	if len(g.sources) < knockMaxSources {
		return
	}
	for k, s := range g.sources {
		if now.After(s.blockedUntil) {
			delete(g.sources, k)
		}
	}
}
