// alcove-stun provides IPv4 Binding only. No TURN, alternate destinations,
// authentication database, client logs or control plane.
package main

import (
	"encoding/binary"
	"log"
	"net"
	"net/netip"
	"time"
)

const cookie = 0x2112a442

// Reflect the observed source only. Reject malformed attributes and requests
// to redirect the response. Keep the reply fixed at 32 bytes.
func binding(b []byte, src netip.AddrPort) []byte {
	if len(b) < 20 || len(b) > 512 || !src.Addr().Is4() || src.Port() == 0 ||
		binary.BigEndian.Uint16(b) != 1 || int(binary.BigEndian.Uint16(b[2:])) != len(b)-20 ||
		binary.BigEndian.Uint32(b[4:]) != cookie {
		return nil
	}
	for a := b[20:]; len(a) > 0; {
		if len(a) < 4 || binary.BigEndian.Uint16(a) < 0x8000 {
			return nil
		}
		size := 4 + ((int(binary.BigEndian.Uint16(a[2:])) + 3) &^ 3)
		if size > len(a) {
			return nil
		}
		a = a[size:]
	}
	out := make([]byte, 32)
	copy(out, b[:20])
	out[0], out[3] = 1, 12
	out[21], out[23], out[25] = 0x20, 8, 1
	binary.BigEndian.PutUint16(out[26:], src.Port()^(cookie>>16))
	ip := src.Addr().As4()
	binary.BigEndian.PutUint32(out[28:], binary.BigEndian.Uint32(ip[:])^cookie)
	return out
}

// Global and per-source response ceilings, with bounded state even under
// spoofed traffic. Each listener owns its own window.
type limiter struct {
	second int64
	total  int
	byIP   map[netip.Addr]int
}

func (l *limiter) allow(ip netip.Addr, now int64) bool {
	if l.byIP == nil || l.second != now {
		l.second = now
		l.total = 0
		l.byIP = make(map[netip.Addr]int)
	}
	if l.total >= 256 || l.byIP[ip] >= 32 {
		return false
	}
	l.total++
	l.byIP[ip]++
	return true
}

func serve(c *net.UDPConn) error {
	var buf [513]byte
	var limit limiter
	for {
		n, src, err := c.ReadFromUDPAddrPort(buf[:])
		if err != nil {
			return err
		}
		if !src.Addr().IsGlobalUnicast() || src.Addr().IsPrivate() || !limit.allow(src.Addr(), time.Now().Unix()) {
			continue
		}
		if out := binding(buf[:n], src); out != nil {
			_, _ = c.WriteToUDPAddrPort(out, src)
		}
	}
}
func main() {
	for _, port := range []int{3478, 29445} {
		c, err := net.ListenUDP("udp4", &net.UDPAddr{Port: port})
		if err != nil {
			log.Fatal("STUN bind failed on port ", port)
		}
		go func() {
			if serve(c) != nil {
				log.Fatal("STUN listener stopped")
			}
		}()
	}
	select {}
}
