package mesh

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// Proxy apps in "TUN mode" (Clash/mihomo, sing-box, Surge, …) put a tunnel
// interface in front of the default route and often answer DNS with fake
// IPs (198.18.0.0/15). A hole punched through them belongs to the proxy:
// STUN reports the proxy's exit address, and nothing the phone sends there
// reaches this computer. So when a tunnel carries traffic to the internet,
// the punch socket binds to the physical interface that has the real
// default route, STUN's name is resolved over that interface, and no
// tunnel or fake address is ever offered as a candidate. The signaling
// WebSocket keeps going through the proxy: it only carries sealed
// addresses.

// netPath is where this computer's traffic to the internet goes.
type netPath struct {
	// Tunnel names the tunnel interface that carries it now ("" in the
	// ordinary case, when the default route is a physical interface).
	Tunnel string
	// Phys and PhysIndex name the physical interface with the real default
	// route, set only when Tunnel is: the one the punch socket binds to.
	Phys      string
	PhysIndex int
}

func (p netPath) same(q netPath) bool {
	return p.Tunnel == q.Tunnel && p.PhysIndex == q.PhysIndex
}

// note is the punch status line for a tunnel, in the user's words ("" for
// none).
func (p netPath) note(bound bool) string {
	switch {
	case p.Tunnel == "":
		return ""
	case bound:
		return "检测到代理软件的 TUN 模式（" + p.Tunnel + "），打洞已绕开它，直接走 " + p.Phys
	default:
		return "检测到代理软件的 TUN 模式（" + p.Tunnel + "），但没找到能绕开它的网卡，打洞多半会失败；可以在代理软件里关掉 TUN 模式，或者让 Alcove 直连"
	}
}

// fakeIPRanges are what proxies' fake-IP DNS hands out: 198.18.0.0/15 (the
// default of Clash, mihomo, Surge and sing-box), 28.0.0.0/8 (a common
// custom range) and sing-box's default IPv6 range.
var fakeIPRanges = []netip.Prefix{
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("28.0.0.0/8"),
	netip.MustParsePrefix("fdfe:dcba:9876::/48"),
}

// isFakeIP reports whether ip is in a proxy's fake-IP range: never a real
// address of this computer or of a STUN server.
func isFakeIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	for _, p := range fakeIPRanges {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// tunnelPrefixes are interface names of VPNs and proxies' TUN devices.
// PPP is not among them: a PPPoE link is often the real way out.
var tunnelPrefixes = []string{
	"utun", "tun", "tap", "wg", "ipsec", "tailscale", "zt", "wintun", "wireguard",
	"clash", "meta", "mihomo", "sing", "nekoray", "v2ray", "xray", "surge",
}

// isTunnelName reports whether an interface name is a VPN's or a proxy's.
func isTunnelName(name string) bool {
	n := strings.ToLower(name)
	for _, p := range tunnelPrefixes {
		if strings.HasPrefix(n, p) {
			return true
		}
	}
	return false
}

// virtualNames are physical-looking interfaces that rarely lead out:
// virtual machines' and containers' bridges. Chosen last.
var virtualNames = []string{"vethernet", "vmware", "virtualbox", "vboxnet", "vmnet", "hyper-v", "docker", "br-", "veth", "bridge", "awdl", "llw", "anpi", "ap1"}

func isVirtualName(name string) bool {
	n := strings.ToLower(name)
	for _, p := range virtualNames {
		if strings.Contains(n, p) {
			return true
		}
	}
	return false
}

// usableV4 reports whether an interface has an IPv4 address the punch can
// use: not loopback, link-local or fake.
func usableV4(iface net.Interface) bool {
	addrs, _ := iface.Addrs()
	for _, a := range addrs {
		ipNet, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip, ok := netip.AddrFromSlice(ipNet.IP.To4())
		if ok && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() && !isFakeIP(ip) {
			return true
		}
	}
	return false
}

// detectNetPath finds where traffic to the internet goes; tests replace it.
var detectNetPath = probeNetPath

func probeNetPath() netPath {
	ifaces, err := net.Interfaces()
	if err != nil {
		return netPath{}
	}
	// The source address the system picks for the internet tells which
	// interface it goes out of (a connected UDP socket sends nothing).
	c, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(1, 1, 1, 1), Port: 53})
	if err != nil {
		return netPath{}
	}
	src := udpAddrPort(c.LocalAddr()).Addr()
	c.Close()
	return choosePath(ifaces, src, defaultRouteIndexes())
}

// choosePath decides from the interfaces, the source address the system
// picks for the internet, and the interfaces with a default route (best
// first, from the routing table where the OS tells it).
func choosePath(ifaces []net.Interface, src netip.Addr, defaults []int) netPath {
	var out netPath
	for _, iface := range ifaces {
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			if ipNet, ok := a.(*net.IPNet); ok {
				if ip, ok := netip.AddrFromSlice(ipNet.IP); ok && ip.Unmap() == src && isTunnelName(iface.Name) {
					out.Tunnel = iface.Name
				}
			}
		}
	}
	if out.Tunnel == "" && isFakeIP(src) {
		out.Tunnel = "TUN"
	}
	if out.Tunnel == "" {
		return out
	}
	ok := func(i net.Interface) bool {
		return i.Flags&net.FlagUp != 0 && i.Flags&net.FlagLoopback == 0 && !isTunnelName(i.Name) && usableV4(i)
	}
	byIndex := map[int]net.Interface{}
	for _, i := range ifaces {
		byIndex[i.Index] = i
	}
	for _, idx := range defaults {
		if i, found := byIndex[idx]; found && ok(i) {
			out.Phys, out.PhysIndex = i.Name, i.Index
			return out
		}
	}
	// No routing table to read (Windows): the first real-looking
	// interface, virtual machines' last.
	cands := slices.DeleteFunc(slices.Clone(ifaces), func(i net.Interface) bool {
		return !ok(i) || i.Flags&net.FlagBroadcast == 0
	})
	slices.SortStableFunc(cands, func(a, b net.Interface) int {
		va, vb := isVirtualName(a.Name), isVirtualName(b.Name)
		switch {
		case va == vb:
			return 0
		case va:
			return 1
		}
		return -1
	})
	if len(cands) > 0 {
		out.Phys, out.PhysIndex = cands[0].Name, cands[0].Index
	}
	return out
}

// bindControl returns a socket Control function that binds to the path's
// physical interface, or nil when there is nothing to bind.
func (p netPath) bindControl() func(network, address string, c syscall.RawConn) error {
	if p.Tunnel == "" || p.PhysIndex == 0 {
		return nil
	}
	return func(network, _ string, c syscall.RawConn) error {
		var serr error
		if err := c.Control(func(fd uintptr) { serr = bindToInterface(fd, network, p.PhysIndex, p.Phys) }); err != nil {
			return err
		}
		return serr
	}
}

// publicDNS are resolvers asked directly, over the physical interface,
// when the system's resolver is the proxy's.
var publicDNS = []string{"1.1.1.1:53", "223.5.5.5:53", "8.8.8.8:53"}

// directResolver resolves names over the path's physical interface with
// public DNS servers, bypassing a proxy's fake-IP DNS.
func (p netPath) directResolver() *net.Resolver {
	var n atomic.Uint32
	d := net.Dialer{Control: p.bindControl(), Timeout: 1500 * time.Millisecond}
	return &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			server := publicDNS[int(n.Add(1)-1)%len(publicDNS)]
			return d.DialContext(ctx, "udp4", server)
		},
	}
}
