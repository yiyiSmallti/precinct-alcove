package mesh

import (
	"net/netip"
	"slices"
)

// Limits on advertised IPv6 addresses (docs/mesh-nat-traversal.md §4.1).
const (
	maxIPv6PerIface = 2
	maxIPv6Total    = 4
)

var (
	globalUnicastV6 = netip.MustParsePrefix("2000::/3")
	uniqueLocalV6   = netip.MustParsePrefix("fc00::/7")
)

// ipv6Cand is one IPv6 address found on an interface, with what the kernel
// says about it (see ipv6AddrInfo).
type ipv6Cand struct {
	iface  string
	ip     netip.Addr
	skip   bool // temporary, deprecated, tentative, ...
	stable bool // RFC 7217 stable privacy address
	known  bool // skip/stable could be read
}

// pickIPv6 chooses which IPv6 addresses to advertise: global unicast
// (2000::/3) and ULA (fc00::/7) only, never link-local or loopback, never
// temporary or deprecated ones where the platform says so. Each interface
// contributes at most one address per /64 (stable before EUI-64 before the
// rest, then the smallest) and at most maxIPv6PerIface addresses, global
// before ULA; at most maxIPv6Total in all (INV-N3).
func pickIPv6(cands []ipv6Cand) []netip.Addr {
	type key struct {
		iface string
		net   netip.Prefix
	}
	best := map[key]ipv6Cand{}
	var order []key
	for _, c := range cands {
		ip := c.ip
		if !ip.Is6() || ip.Is4In6() || ip.Zone() != "" {
			continue
		}
		if !globalUnicastV6.Contains(ip) && !uniqueLocalV6.Contains(ip) {
			continue
		}
		if c.known && c.skip {
			continue
		}
		p, _ := ip.Prefix(64)
		k := key{c.iface, p}
		cur, ok := best[k]
		if !ok {
			order = append(order, k)
			best[k] = c
			continue
		}
		if betterIPv6(c, cur) {
			best[k] = c
		}
	}
	perIface := map[string][]netip.Addr{}
	var ifaces []string
	for _, k := range order {
		if _, ok := perIface[k.iface]; !ok {
			ifaces = append(ifaces, k.iface)
		}
		perIface[k.iface] = append(perIface[k.iface], best[k].ip)
	}
	var out []netip.Addr
	for _, name := range ifaces {
		list := perIface[name]
		slices.SortStableFunc(list, func(a, b netip.Addr) int {
			ga, gb := globalUnicastV6.Contains(a), globalUnicastV6.Contains(b)
			switch {
			case ga && !gb:
				return -1
			case gb && !ga:
				return 1
			}
			return a.Compare(b)
		})
		if len(list) > maxIPv6PerIface {
			list = list[:maxIPv6PerIface]
		}
		out = append(out, list...)
	}
	// Global addresses first across interfaces too, then cap the total.
	slices.SortStableFunc(out, func(a, b netip.Addr) int {
		ga, gb := globalUnicastV6.Contains(a), globalUnicastV6.Contains(b)
		switch {
		case ga && !gb:
			return -1
		case gb && !ga:
			return 1
		}
		return 0
	})
	if len(out) > maxIPv6Total {
		out = out[:maxIPv6Total]
	}
	return out
}

// betterIPv6 reports whether a should be advertised instead of b for the
// same interface and /64: a stable privacy address, then a non-EUI-64 one
// (EUI-64 embeds the MAC address), then the smaller address so the choice
// does not flap between calls.
func betterIPv6(a, b ipv6Cand) bool {
	if a.stable != b.stable {
		return a.stable
	}
	if ea, eb := isEUI64(a.ip), isEUI64(b.ip); ea != eb {
		return !ea
	}
	return a.ip.Less(b.ip)
}

// isEUI64 reports whether the interface identifier is a modified EUI-64
// (ff:fe in the middle), i.e. derived from a MAC address.
func isEUI64(ip netip.Addr) bool {
	b := ip.As16()
	return b[11] == 0xff && b[12] == 0xfe
}
