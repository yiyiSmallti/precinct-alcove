package crypto

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"slices"
	"sync"
	"testing"
	"time"

	"pgregory.net/rapid"
)

// propHandshakePair runs both sides of alcove-e2ee/1 over an in-memory pipe and
// records every byte either side put on the wire.
func propHandshakePair(t *rapid.T, client, server LocalPeer) (cc, sc *SecureConn, wire []byte) {
	a, b := net.Pipe()
	var mu sync.Mutex
	var rec bytes.Buffer
	ra := &tapConn{Conn: a, mu: &mu, rec: &rec}
	rb := &tapConn{Conn: b, mu: &mu, rec: &rec}
	type res struct {
		c   *SecureConn
		err error
	}
	done := make(chan res, 1)
	go func() {
		c, err := HandshakeServer(rb, server, nil)
		done <- res{c, err}
	}()
	cc, err := HandshakeClient(ra, client, nil)
	if err != nil {
		t.Fatalf("client handshake: %v", err)
	}
	r := <-done
	if r.err != nil {
		t.Fatalf("server handshake: %v", r.err)
	}
	mu.Lock()
	wire = slices.Clone(rec.Bytes())
	mu.Unlock()
	return cc, r.c, wire
}

type tapConn struct {
	net.Conn
	mu  *sync.Mutex
	rec *bytes.Buffer
}

func (c *tapConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	c.rec.Write(p)
	c.mu.Unlock()
	return c.Conn.Write(p)
}

func propNewKey(t *rapid.T) ed25519.PrivateKey {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return priv
}

var (
	secretA = bytes.Repeat([]byte{0xA5}, 32)
	secretB = bytes.Repeat([]byte{0x5A}, 32)
)

func genPeer(t *rapid.T, who string) LocalPeer {
	addrs := rapid.SliceOfN(rapid.SampledFrom([]string{"10.0.0.2:29443", "192.168.1.9:29443", "127.0.0.1:41000", "[fd00::1]:29443"}), 0, 3).Draw(t, who+"Addrs")
	if len(addrs) == 0 {
		addrs = nil
	}
	return LocalPeer{
		DeviceID:      rapid.StringMatching(`dev-[a-f0-9]{4,8}`).Draw(t, who+"ID"),
		DeviceName:    rapid.StringMatching(`[A-Za-z ]{0,10}`).Draw(t, who+"Name"),
		PrivateKey:    propNewKey(t),
		PairToken:     rapid.SampledFrom([]string{"", "PAIR-" + rapid.StringMatching(`[A-Z2-7]{12}`).Draw(t, who+"Tok")}).Draw(t, who+"Pair"),
		DirectAddrs:   addrs,
		AccountSecret: rapid.SampledFrom([][]byte{nil, secretA, secretB}).Draw(t, who+"Secret"),
	}
}

// TestProp_HandshakeDisclosesNoSecretsAndExchangesAddrs: for any two peers,
// a completed handshake (1) never hands the server's pairing token to the
// client — ServerAuth goes out before the client is authenticated, so an
// unauthorized caller would collect it; (2) carries each side's direct
// addresses to the other; (3) marks the account proof verified on both sides
// exactly when both hold the same non-empty account secret; (4) leaves no
// pairing token or account secret readable on the wire.
//
// Covers a77aa00 (#73) fixes: "HandshakeServer 不在预认证 ServerAuth 中发送
// ProofToken"; "E2EE 握手……双向交换直连地址"; "改用零知识 HMAC 账号互信".
func TestProp_HandshakeDisclosesNoSecretsAndExchangesAddrs(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		client := genPeer(t, "client")
		server := genPeer(t, "server")
		cc, sc, wire := propHandshakePair(t, client, server)
		defer cc.Close()
		defer sc.Close()

		gotServer, gotClient := cc.Peer(), sc.Peer()
		if gotServer.PairToken != "" {
			t.Fatalf("client learned the server's pairing token %q before authenticating", gotServer.PairToken)
		}
		if gotClient.PairToken != client.PairToken {
			t.Fatalf("server saw pair token %q, client sent %q", gotClient.PairToken, client.PairToken)
		}
		if !slices.Equal(gotServer.DirectAddrs, server.DirectAddrs) {
			t.Fatalf("client saw server addrs %v, want %v", gotServer.DirectAddrs, server.DirectAddrs)
		}
		if !slices.Equal(gotClient.DirectAddrs, client.DirectAddrs) {
			t.Fatalf("server saw client addrs %v, want %v", gotClient.DirectAddrs, client.DirectAddrs)
		}
		same := len(client.AccountSecret) > 0 && bytes.Equal(client.AccountSecret, server.AccountSecret)
		if gotServer.AccountVerified != same || gotClient.AccountVerified != same {
			t.Fatalf("account verified client-side=%v server-side=%v, want %v (secrets %x / %x)",
				gotServer.AccountVerified, gotClient.AccountVerified, same, client.AccountSecret, server.AccountSecret)
		}
		for _, s := range [][]byte{client.AccountSecret, server.AccountSecret, []byte(client.PairToken), []byte(server.PairToken)} {
			if len(s) > 0 && bytes.Contains(wire, s) {
				t.Fatalf("secret %q visible on the wire", s)
			}
		}
	})
}

// memRaw is a transport whose writes are collected and whose reads come from
// a fixed byte stream.
type memRaw struct {
	out bytes.Buffer
	in  io.Reader
}

func (m *memRaw) Read(p []byte) (int, error) {
	if m.in == nil {
		return 0, io.EOF
	}
	return m.in.Read(p)
}
func (m *memRaw) Write(p []byte) (int, error) { return m.out.Write(p) }
func (m *memRaw) Close() error                { return nil }

func propSplitFrames(t *rapid.T, b []byte) [][]byte {
	var out [][]byte
	for len(b) > 0 {
		if len(b) < 4 {
			t.Fatalf("dangling %d bytes", len(b))
		}
		n := int(binary.BigEndian.Uint32(b))
		out = append(out, slices.Clone(b[:4+n]))
		b = b[4+n:]
	}
	return out
}

// TestProp_FramingRejectsReplayReorderAndTampering: whatever the writer sent
// and however the frames are replayed, reordered, dropped, truncated or
// flipped on the way, the reader only ever yields a prefix of what was
// written; an untouched stream comes back whole, and any change other than
// losing trailing frames ends the read with an error rather than a clean EOF.
//
// Covers the framing of a77aa00 (#73, "AES-256-GCM authenticated framing with
// strictly monotonic nonces") and the chunked writes above 32 KiB.
func TestProp_FramingRejectsReplayReorderAndTampering(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		cc, sc, _ := propHandshakePair(t, LocalPeer{DeviceID: "c", PrivateKey: propNewKey(t)}, LocalPeer{DeviceID: "s", PrivateKey: propNewKey(t)})
		wr := &memRaw{}
		cc.raw = wr

		msgs := rapid.SliceOfN(rapid.Custom(func(t *rapid.T) []byte {
			size := rapid.OneOf(rapid.IntRange(0, 64), rapid.IntRange(maxChunkSize-2, maxChunkSize+70)).Draw(t, "size")
			fill := rapid.Byte().Draw(t, "fill")
			b := bytes.Repeat([]byte{fill}, size)
			if size > 0 {
				b[0] = rapid.Byte().Draw(t, "head")
			}
			return b
		}), 1, 6).Draw(t, "msgs")
		var plain []byte
		for _, m := range msgs {
			if _, err := cc.Write(m); err != nil {
				t.Fatal(err)
			}
			plain = append(plain, m...)
		}
		frames := propSplitFrames(t, wr.out.Bytes())

		mut := rapid.SampledFrom([]string{"none", "replay", "swap", "drop", "truncate", "flip"}).Draw(t, "mutation")
		cleanEOFok := true
		if len(frames) > 0 {
			i := rapid.IntRange(0, len(frames)-1).Draw(t, "i")
			switch mut {
			case "replay":
				j := rapid.IntRange(i+1, len(frames)).Draw(t, "at")
				frames = slices.Insert(frames, j, frames[i])
				cleanEOFok = false
			case "swap":
				if len(frames) > 1 {
					j := rapid.IntRange(0, len(frames)-1).Filter(func(j int) bool { return j != i }).Draw(t, "j")
					if !bytes.Equal(frames[i], frames[j]) {
						frames[i], frames[j] = frames[j], frames[i]
						cleanEOFok = false
					}
				}
			case "drop":
				frames = slices.Delete(frames, i, i+1)
				cleanEOFok = i == len(frames) // dropping the last frame looks like a closed stream
			case "truncate":
				cut := rapid.IntRange(1, len(frames[i])-1).Draw(t, "cut")
				frames[i] = frames[i][:len(frames[i])-cut]
				frames = frames[:i+1]
				cleanEOFok = false
			case "flip":
				pos := rapid.IntRange(4, len(frames[i])-1).Draw(t, "pos")
				frames[i] = slices.Clone(frames[i])
				frames[i][pos] ^= 1 << rapid.IntRange(0, 7).Draw(t, "bit")
				cleanEOFok = false
			}
		}
		sc.raw = &memRaw{in: bytes.NewReader(bytes.Join(frames, nil))}
		sc.rRaw = bufio.NewReader(sc.raw) // reads go through the read-ahead buffer, so point it at the new stream too

		var got []byte
		var rerr error
		for steps := 0; steps < 10000; steps++ {
			buf := make([]byte, rapid.IntRange(1, 40000).Draw(t, "rbuf"))
			n, err := sc.Read(buf)
			got = append(got, buf[:n]...)
			if err != nil {
				rerr = err
				break
			}
		}
		if !bytes.HasPrefix(plain, got) {
			t.Fatalf("mutation %s: reader yielded %d bytes that are not a prefix of the %d written", mut, len(got), len(plain))
		}
		if mut == "none" && !bytes.Equal(got, plain) {
			t.Fatalf("clean stream: got %d bytes, want %d", len(got), len(plain))
		}
		// A detectable mutation never reads as a stream that simply ended,
		// however much of the message came out before it.
		if !cleanEOFok && (rerr == nil || errors.Is(rerr, io.EOF) && !errors.Is(rerr, io.ErrUnexpectedEOF)) {
			t.Fatalf("mutation %s ended in a clean EOF after %d of %d bytes (err %v)", mut, len(got), len(plain), rerr)
		}
	})
}

// blockingRaw blocks every Write until Close, like a peer that stopped reading.
type blockingRaw struct {
	once   sync.Once
	closed chan struct{}
}

func (b *blockingRaw) Read([]byte) (int, error) { <-b.closed; return 0, io.EOF }
func (b *blockingRaw) Write([]byte) (int, error) {
	<-b.closed
	return 0, io.ErrClosedPipe
}
func (b *blockingRaw) Close() error { b.once.Do(func() { close(b.closed) }); return nil }

// TestProp_CloseNeverWaitsForABlockedWriter: with any number of writers stuck
// on a stalled peer, Close returns at once, every writer is released, and
// later writes fail with ErrClosedPipe.
//
// Covers a77aa00 (#73): "SecureConn.Close 使用 atomic.Bool 立即关闭底层连接，
// 不阻塞于写锁".
func TestProp_CloseNeverWaitsForABlockedWriter(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		raw := &blockingRaw{closed: make(chan struct{})}
		shared := make([]byte, 32)
		rand.Read(shared)
		c, err := newSecureConn(raw, RemotePeer{}, shared, []byte("transcript"), rapid.Bool().Draw(t, "client"))
		if err != nil {
			t.Fatal(err)
		}
		writers := rapid.IntRange(1, 4).Draw(t, "writers")
		sizes := rapid.SliceOfN(rapid.IntRange(1, 3*maxChunkSize), writers, writers).Draw(t, "sizes")
		delay := time.Duration(rapid.IntRange(0, 3).Draw(t, "delayMs")) * time.Millisecond

		var wg sync.WaitGroup
		for _, n := range sizes {
			wg.Add(1)
			go func(n int) {
				defer wg.Done()
				_, _ = c.Write(make([]byte, n))
			}(n)
		}
		time.Sleep(delay)
		closed := make(chan struct{})
		go func() { _ = c.Close(); close(closed) }()
		select {
		case <-closed:
		case <-time.After(2 * time.Second):
			raw.Close() // release the test
			t.Fatalf("Close blocked behind %d stalled writer(s)", writers)
		}
		released := make(chan struct{})
		go func() { wg.Wait(); close(released) }()
		select {
		case <-released:
		case <-time.After(2 * time.Second):
			t.Fatal("writers still blocked after Close")
		}
		if _, err := c.Write([]byte("x")); !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("write after Close: %v, want ErrClosedPipe", err)
		}
	})
}
