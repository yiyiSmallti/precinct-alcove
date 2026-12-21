package mesh

import (
	"context"
	"encoding/binary"
	"net/netip"
	"testing"
	"time"
)

func TestPCPMappingLifecycle(t *testing.T) {
	local := netip.MustParseAddr("192.168.20.7")
	gw := netip.MustParseAddr("192.168.20.254")
	ip := netip.MustParseAddr("203.0.113.11")
	var pm portMapper
	nonces := map[byte][12]byte{}
	renew := false
	exchange := func(_ context.Context, server netip.Addr, req []byte, _ netPath) ([]byte, error) {
		if server != gw || len(req) != 60 || req[0] != 2 || req[1] != 1 || [16]byte(req[8:24]) != local.As16() || binary.BigEndian.Uint32(req[4:8]) != portMapLifetime || binary.BigEndian.Uint16(req[40:42]) != 29443 {
			t.Fatal("invalid MAP")
		}
		proto := req[36]
		nonce := [12]byte(req[24:36])
		port := 40000 + uint16(proto)
		if renew {
			if nonces[proto] != nonce || binary.BigEndian.Uint16(req[42:44]) != port || [16]byte(req[44:60]) != ip.As16() {
				t.Fatal("renewal did not preserve assignment")
			}
		} else {
			nonces[proto] = nonce
		}
		resp := append([]byte(nil), req...)
		resp[1] = 0x81
		clear(resp[8:24])
		binary.BigEndian.PutUint32(resp[4:8], 120)
		binary.BigEndian.PutUint16(resp[42:44], port)
		a := ip.As16()
		copy(resp[44:], a[:])
		return resp, nil
	}
	for range 2 {
		if !pm.tryPCP(context.Background(), netPath{}, gw, local, 29443, exchange) || pm.externalAddr().Port() != 40017 || pm.tcpAddr().Port() != 40006 || nonces[17] == nonces[6] {
			t.Fatal("bad UDP/TCP mapping")
		}
		if wait := pm.renewAfter(); wait < 55*time.Second || wait > time.Minute {
			t.Fatal(wait)
		}
		renew = true
	}
	for _, l := range pm.pcp {
		del := l.request(local, 0)
		if binary.BigEndian.Uint32(del[4:8]) != 0 || [12]byte(del[24:36]) != l.nonce || binary.BigEndian.Uint16(del[42:44]) != l.external.Port() {
			t.Fatal("wrong deletion")
		}
		ok, _ := exchange(context.Background(), gw, l.request(local, portMapLifetime), netPath{})
		for _, i := range []int{0, 1, 3, 24, 36, 40, 44} {
			bad := append([]byte(nil), ok...)
			bad[i] ^= 1
			if l.accept(bad, time.Now()) {
				t.Fatalf("accepted bad MAP at %d", i)
			}
		}
		for _, addr := range []string{"192.168.1.9", "100.64.0.1", "198.18.0.1", "127.0.0.1", "::1"} {
			a := netip.MustParseAddr(addr).As16()
			copy(ok[44:], a[:])
			if l.accept(ok, time.Now()) {
				t.Fatal("accepted non-public mapping")
			}
		}
	}
	pm.pcp[0].expires = time.Now().Add(-time.Second)
	if pm.externalAddr().IsValid() || !pm.tcpAddr().IsValid() {
		t.Fatal("stale UDP mapping or lost TCP lease")
	}
}

func TestPCPFallback(t *testing.T) {
	var pm portMapper
	for _, reply := range [][]byte{nil, {0, 128}, make([]byte, 24)} {
		if pm.tryPCP(context.Background(), netPath{}, netip.MustParseAddr("192.168.0.1"), netip.MustParseAddr("192.168.0.7"), 29443, func(context.Context, netip.Addr, []byte, netPath) ([]byte, error) { return reply, nil }) {
			t.Fatal("unusable PCP reply prevented fallback")
		}
	}
}
