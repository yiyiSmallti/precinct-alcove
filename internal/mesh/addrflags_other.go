//go:build !darwin

package mesh

import "net/netip"

// ipv6AddrInfo cannot read address flags on this platform; pickIPv6 falls
// back to one address per /64.
func ipv6AddrInfo(string, netip.Addr) (skip, stable, known bool) {
	return false, false, false
}
