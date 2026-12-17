//go:build darwin

package mesh

import (
	"encoding/binary"
	"net/netip"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Values from <netinet6/in6_var.h> on macOS (struct in6_ifreq is 288 bytes:
// a 16-byte name, then a union whose sockaddr_in6 / int flags member
// starts at offset 16).
const (
	siocgifaflagIN6 = 0xc1206949
	in6ifreqSize    = 288

	in6IffAnycast    = 0x1
	in6IffTentative  = 0x2
	in6IffDuplicated = 0x4
	in6IffDetached   = 0x8
	in6IffDeprecated = 0x10
	in6IffTemporary  = 0x80
	in6IffSecured    = 0x400
)

// ipv6AddrInfo reports whether the kernel marks ip on iface as temporary
// (RFC 8981), deprecated or otherwise unfit to advertise, and whether it is
// a stable privacy address (RFC 7217). known is false when the flags could
// not be read.
func ipv6AddrInfo(iface string, ip netip.Addr) (skip, stable, known bool) {
	if len(iface) >= unix.IFNAMSIZ || !ip.Is6() {
		return false, false, false
	}
	fd, err := unix.Socket(unix.AF_INET6, unix.SOCK_DGRAM, 0)
	if err != nil {
		return false, false, false
	}
	defer unix.Close(fd)
	var req [in6ifreqSize]byte
	copy(req[:], iface)
	sa := req[16:]
	sa[0] = 28 // sin6_len
	sa[1] = unix.AF_INET6
	a16 := ip.As16()
	copy(sa[8:24], a16[:])
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), uintptr(siocgifaflagIN6), uintptr(unsafe.Pointer(&req[0])))
	if errno != 0 {
		return false, false, false
	}
	flags := binary.NativeEndian.Uint32(req[16:20])
	bad := uint32(in6IffAnycast | in6IffTentative | in6IffDuplicated | in6IffDetached | in6IffDeprecated | in6IffTemporary)
	return flags&bad != 0, flags&in6IffSecured != 0, true
}
