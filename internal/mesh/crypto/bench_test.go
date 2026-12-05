package crypto

import (
	"crypto/ed25519"
	"fmt"
	"io"
	"net"
	"testing"
)

// securePair handshakes a client and a server over loopback TCP, as two
// devices on a LAN.
func securePair(b *testing.B) (client, server *SecureConn) {
	b.Helper()
	_, cPriv, _ := ed25519.GenerateKey(nil)
	_, sPriv, _ := ed25519.GenerateKey(nil)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	defer ln.Close()
	type res struct {
		c   *SecureConn
		err error
	}
	ch := make(chan res, 1)
	go func() {
		raw, err := ln.Accept()
		if err != nil {
			ch <- res{err: err}
			return
		}
		c, err := HandshakeServer(raw, LocalPeer{DeviceID: "srv", DeviceName: "srv", PrivateKey: sPriv}, nil)
		ch <- res{c, err}
	}()
	raw, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		b.Fatal(err)
	}
	client, err = HandshakeClient(raw, LocalPeer{DeviceID: "cli", DeviceName: "cli", PrivateKey: cPriv}, nil)
	if err != nil {
		b.Fatal(err)
	}
	r := <-ch
	if r.err != nil {
		b.Fatal(r.err)
	}
	return client, r.c
}

// BenchmarkHandshake is connecting to a paired device.
func BenchmarkHandshake(b *testing.B) {
	for b.Loop() {
		c, s := securePair(b)
		c.Close()
		s.Close()
	}
}

// BenchmarkRoundTrip is one message to the peer and its echo: the latency a
// remote-control call adds on the wire.
func BenchmarkRoundTrip(b *testing.B) {
	for _, size := range []int{256, 4 << 10} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			c, s := securePair(b)
			defer c.Close()
			defer s.Close()
			go func() {
				buf := make([]byte, 64<<10)
				for {
					n, err := s.Read(buf)
					if err != nil {
						return
					}
					if _, err := s.Write(buf[:n]); err != nil {
						return
					}
				}
			}()
			msg := make([]byte, size)
			got := make([]byte, size)
			b.SetBytes(int64(size))
			b.ReportAllocs()
			for b.Loop() {
				if _, err := c.Write(msg); err != nil {
					b.Fatal(err)
				}
				if _, err := io.ReadFull(c, got); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkStream is bulk transfer (a full mirror sync) one way.
func BenchmarkStream(b *testing.B) {
	c, s := securePair(b)
	defer c.Close()
	defer s.Close()
	const size = 1 << 10 // a typical mirrored event
	done := make(chan struct{})
	go func() {
		io.Copy(io.Discard, s)
		close(done)
	}()
	msg := make([]byte, size)
	b.SetBytes(size)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := c.Write(msg); err != nil {
			b.Fatal(err)
		}
	}
	c.Close()
	<-done
}
