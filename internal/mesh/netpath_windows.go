package mesh

import (
	"encoding/binary"

	"golang.org/x/sys/windows"
)

// IP_UNICAST_IF and IPV6_UNICAST_IF (ws2ipdef.h).
const (
	ipUnicastIF   = 31
	ipv6UnicastIF = 31
)

// defaultRouteIndexes is not read on Windows: choosePath falls back to the
// first real-looking interface.
func defaultRouteIndexes() []int { return nil }

// bindToInterface sends a socket's packets out of one interface
// (IP_UNICAST_IF, whose IPv4 value is in network byte order). A dual-stack
// socket gets both.
func bindToInterface(fd uintptr, network string, index int, _ string) error {
	h := windows.Handle(fd)
	var be [4]byte
	binary.BigEndian.PutUint32(be[:], uint32(index))
	v4 := int(binary.NativeEndian.Uint32(be[:]))
	if network == "udp4" || network == "tcp4" {
		return windows.SetsockoptInt(h, windows.IPPROTO_IP, ipUnicastIF, v4)
	}
	if err := windows.SetsockoptInt(h, windows.IPPROTO_IPV6, ipv6UnicastIF, index); err != nil {
		return err
	}
	_ = windows.SetsockoptInt(h, windows.IPPROTO_IP, ipUnicastIF, v4)
	return nil
}
