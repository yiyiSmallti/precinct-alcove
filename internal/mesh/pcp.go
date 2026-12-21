package mesh

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"log"
	"net/netip"
	"time"
)

// RFC 6887 MAP. Each protocol owns its own nonce and external port.
// Only the physical interface's own address can be mapped (no THIRD_PARTY).
type pcpLease struct {
	nonce    [12]byte
	proto    byte
	port     uint16
	external netip.AddrPort
	expires  time.Time
}

func (l pcpLease) request(local netip.Addr, seconds uint32) []byte {
	b := make([]byte, 60)
	b[0], b[1] = 2, 1
	binary.BigEndian.PutUint32(b[4:8], seconds)
	ip := local.As16()
	copy(b[8:24], ip[:])
	copy(b[24:36], l.nonce[:])
	b[36] = l.proto
	binary.BigEndian.PutUint16(b[40:42], l.port)
	binary.BigEndian.PutUint16(b[42:44], l.port)
	if l.external.IsValid() {
		binary.BigEndian.PutUint16(b[42:44], l.external.Port())
		ip = l.external.Addr().As16()
		copy(b[44:60], ip[:])
	}
	return b
}

func (l *pcpLease) accept(b []byte, now time.Time) bool {
	if len(b) < 60 || len(b)%4 != 0 || b[0] != 2 || b[1] != 0x81 || b[3] != 0 ||
		!bytes.Equal(b[24:36], l.nonce[:]) || b[36] != l.proto || binary.BigEndian.Uint16(b[40:42]) != l.port {
		return false
	}
	lifetime := binary.BigEndian.Uint32(b[4:8])
	external := binary.BigEndian.Uint16(b[42:44])
	ip := netip.AddrFrom16([16]byte(b[44:60]))
	if lifetime == 0 || external == 0 || !ip.Is4In6() || !publicMapping(ip.Unmap()) {
		return false
	}
	l.external = netip.AddrPortFrom(ip.Unmap(), external)
	l.expires = now.Add(time.Duration(lifetime) * time.Second)
	return true
}

func publicMapping(ip netip.Addr) bool {
	if !ip.Is4() || !ip.IsGlobalUnicast() || !isPublicIPv4(ip) {
		return false
	}
	v := ip.As4()
	return v[0] != 0 && v[0] < 224 && !(v[0] == 100 && v[1] >= 64 && v[1] <= 127)
}

func (pm *portMapper) mapPCP(ctx context.Context, path netPath, gw, local netip.Addr, port uint16) bool {
	return pm.tryPCP(ctx, path, gw, local, port, natPMPExchange)
}

type gatewayExchange func(context.Context, netip.Addr, []byte, netPath) ([]byte, error)

func (pm *portMapper) tryPCP(ctx context.Context, path netPath, gw, local netip.Addr, port uint16, exchange gatewayExchange) bool {
	pm.mu.Lock()
	leases := pm.pcp
	if pm.gateway != gw || pm.localIP != local {
		leases = [2]pcpLease{}
	}
	pm.mu.Unlock()
	for i, proto := range []byte{17, 6} {
		l := &leases[i]
		if l.port != port {
			*l = pcpLease{port: port, proto: proto}
			if _, err := rand.Read(l.nonce[:]); err != nil {
				return false
			}
		}
		reply, err := exchange(ctx, gw, l.request(local, portMapLifetime), path)
		if err != nil || !l.accept(reply, time.Now()) {
			if !time.Now().Before(l.expires) {
				l.external = netip.AddrPort{}
			}
			// A PCP server may support TCP only (UNSUPP_PROTOCOL).
			unsupported := len(reply) >= 24 && reply[0] == 2 && reply[1] == 0x81 && reply[3] == 9
			if i == 0 && !unsupported && !l.external.IsValid() && !leases[1].expires.After(time.Now()) {
				return false
			}
		}
	}
	if !leases[0].external.IsValid() && !leases[1].external.IsValid() {
		return false
	}
	pm.mu.Lock()
	defer pm.mu.Unlock()
	if pm.proto != "pcp" {
		log.Printf("mesh portmap: PCP mapped UDP=%t TCP=%t", leases[0].external.IsValid(), leases[1].external.IsValid())
	}
	pm.gateway, pm.localIP, pm.pcp = gw, local, leases
	pm.external, pm.tcp, pm.proto = leases[0].external, leases[1].external, "pcp"
	return true
}

func (pm *portMapper) renewAfter() time.Duration {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	wait := time.Duration(portMapRenewEvery)
	if pm.proto == "pcp" {
		for _, l := range pm.pcp {
			if l.external.IsValid() {
				wait = min(wait, max(time.Second, time.Until(l.expires)/2))
			}
		}
	}
	return wait
}
