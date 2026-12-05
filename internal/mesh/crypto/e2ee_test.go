package crypto

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"encoding/binary"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"testing"
)

// Whatever the write sizes (past the 32 KiB frame chunk, empty) and read
// sizes, the peer reads exactly the bytes written, in order.
func TestSecureConnStream(t *testing.T) {
	_, cPriv, _ := ed25519.GenerateKey(nil)
	_, sPriv, _ := ed25519.GenerateKey(nil)
	a, b := net.Pipe()
	errs := make(chan error, 1)
	var server *SecureConn
	go func() {
		var err error
		server, err = HandshakeServer(b, LocalPeer{DeviceID: "s", PrivateKey: sPriv}, nil)
		errs <- err
	}()
	client, err := HandshakeClient(a, LocalPeer{DeviceID: "c", PrivateKey: cPriv}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewPCG(1, 2))
	var sent bytes.Buffer
	go func() {
		for _, n := range []int{0, 1, 100, 32 << 10, 32<<10 + 1, 100 << 10, 7, 65 << 10} {
			p := make([]byte, n)
			for i := range p {
				p[i] = byte(rng.IntN(256))
			}
			sent.Write(p)
			if _, err := client.Write(p); err != nil {
				errs <- err
				return
			}
		}
		errs <- client.Close()
	}()
	var got bytes.Buffer
	buf := make([]byte, 1<<20)
	for i := 0; ; i++ {
		n, err := server.Read(buf[:1+i*977%(70<<10)])
		got.Write(buf[:n])
		if err == io.EOF || err == io.ErrClosedPipe {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Bytes(), sent.Bytes()) {
		t.Fatalf("read %d bytes, sent %d, or they differ", got.Len(), sent.Len())
	}
}

// A frame header followed by end of stream is a truncated frame: Read must
// report io.ErrUnexpectedEOF, not a clean io.EOF that io.ReadAll would accept.
func TestReadHeaderThenEOFIsUnexpected(t *testing.T) {
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], 20)
	sc := &SecureConn{rRaw: bufio.NewReader(bytes.NewReader(hdr[:]))}
	if _, err := sc.Read(make([]byte, 64)); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("Read after a bare header = %v, want io.ErrUnexpectedEOF", err)
	}
}
