package mesh

import (
	"slices"

	"golang.org/x/net/route"
	"golang.org/x/sys/unix"
)

// defaultRouteIndexes lists the interfaces with an IPv4 default route, the
// unscoped (primary) ones first. A proxy's TUN mode adds split routes
// (1/8, 2/7, … 128/1) and leaves the real default route in place.
func defaultRouteIndexes() []int {
	rib, err := route.FetchRIB(unix.AF_INET, route.RIBTypeRoute, 0)
	if err != nil {
		return nil
	}
	msgs, err := route.ParseRIB(route.RIBTypeRoute, rib)
	if err != nil {
		return nil
	}
	var primary, scoped []int
	for _, m := range msgs {
		rm, ok := m.(*route.RouteMessage)
		if !ok || rm.Index == 0 || len(rm.Addrs) <= unix.RTAX_NETMASK || rm.Flags&unix.RTF_UP == 0 {
			continue
		}
		dst, ok := rm.Addrs[unix.RTAX_DST].(*route.Inet4Addr)
		if !ok || dst.IP != [4]byte{} {
			continue
		}
		if mask, ok := rm.Addrs[unix.RTAX_NETMASK].(*route.Inet4Addr); ok && mask.IP != [4]byte{} {
			continue
		}
		if rm.Flags&unix.RTF_IFSCOPE != 0 {
			scoped = append(scoped, rm.Index)
		} else {
			primary = append(primary, rm.Index)
		}
	}
	return slices.Compact(append(primary, scoped...))
}

// bindToInterface scopes a socket to one interface (IP_BOUND_IF): its
// packets leave by it whatever the routing table says, and only packets
// that came in by it reach the socket.
func bindToInterface(fd uintptr, network string, index int, _ string) error {
	if network == "udp4" || network == "tcp4" {
		return unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_BOUND_IF, index)
	}
	if network == "udp6" || network == "tcp6" {
		return unix.SetsockoptInt(int(fd), unix.IPPROTO_IPV6, unix.IPV6_BOUND_IF, index)
	}
	// Dual-stack ("udp", "tcp"): bind both IPv6 and IPv4 so IPv4 packets do
	// not leak into a proxy TUN interface on macOS.
	err6 := unix.SetsockoptInt(int(fd), unix.IPPROTO_IPV6, unix.IPV6_BOUND_IF, index)
	err4 := unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_BOUND_IF, index)
	if err6 != nil && err4 != nil {
		return err6
	}
	return nil
}
