package mesh

import (
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

// SetPairing chooses what pairing codes say about where this device is:
// iface is the one network interface they name ("" for all), address one
// more place others reach it at, as host or host:port. The address is kept
// out of the codes and refused when it cannot be one.
func (m *Manager) SetPairing(iface, address string) error {
	address, err := PairAddress(address)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pairIface, m.pairAddr = iface, address
	return err
}

// PairAddress is address as pairing codes give it.
func PairAddress(address string) (string, error) {
	address = strings.TrimSpace(address)
	if address == "" {
		return "", nil
	}
	bad := errors.New("地址写法不对，例如 home.example.com 或 203.0.113.5:7443")
	host, port := address, ""
	if ip := net.ParseIP(strings.Trim(address, "[]")); ip != nil {
		host = ip.String()
	} else if h, p, err := net.SplitHostPort(address); err == nil {
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
			return "", bad
		}
		host, port = h, p
	}
	if host == "" || len(host) > 253 || net.ParseIP(host) == nil && strings.ContainsAny(host, " /\\@:?#[]%") {
		return "", bad
	}
	if port == "" {
		return host, nil
	}
	return net.JoinHostPort(host, port), nil
}

// pairingAddrs are the addresses a pairing code gives: those of the chosen
// interface, or all of them while it has none.
func (m *Manager) pairingAddrs() []string {
	m.mu.Lock()
	only := m.pairIface
	m.mu.Unlock()
	if only != "" {
		if iface, err := net.InterfaceByName(only); err == nil && len(usableAddrs(*iface)) > 0 {
			return m.directAddrs(only)
		}
	}
	return m.DirectAddrs()
}

// PairingInterface is a network interface with an address others can use.
type PairingInterface struct{ Name, Addr string }

// PairingInterfaces are the interfaces a pairing code can name.
func PairingInterfaces() (out []PairingInterface) {
	ifaces, _ := net.Interfaces()
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 || isTunnelName(iface.Name) {
			continue
		}
		if addrs := usableAddrs(iface); len(addrs) > 0 {
			out = append(out, PairingInterface{iface.Name, addrs[0]})
		}
	}
	return out
}

// usableAddrs are iface's usable addresses, IPv4 first.
func usableAddrs(iface net.Interface) (out []string) {
	var v6 []string
	addrs, _ := iface.Addrs()
	for _, a := range addrs {
		n, ok := a.(*net.IPNet)
		if !ok || n.IP == nil || n.IP.IsLoopback() || n.IP.IsLinkLocalUnicast() {
			continue
		}
		ip, ipOK := netip.AddrFromSlice(n.IP)
		if !ipOK || isFakeIP(ip) {
			continue
		}
		if n.IP.To4() != nil {
			out = append(out, n.IP.String())
		} else {
			v6 = append(v6, n.IP.String())
		}
	}
	return append(out, v6...)
}
