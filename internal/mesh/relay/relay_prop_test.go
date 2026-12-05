package relay

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"pgregory.net/rapid"
)

// countingReader counts what the relay pulled from the connection.
type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

// TestProp_ControlLineBounded: control lines up to the limit (newline
// included) come back whole, in order; a longer one is refused after
// reading at most the limit plus one buffer, never the whole line, however
// the line and the buffer sizes fall. Covers the relay fix in a77aa00 (#73:
// "中继 readLine 改为 ReadSlice 增量限长", a line with no newline could
// exhaust memory).
func TestProp_ControlLineBounded(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		maxLen := rapid.IntRange(16, 300).Draw(t, "max")
		bufSize := rapid.IntRange(16, 128).Draw(t, "buf")
		lens := rapid.SliceOfN(rapid.IntRange(0, 400), 1, 5).Draw(t, "lens")
		huge := rapid.Bool().Draw(t, "hugeLast") // a last line far over the limit, no newline
		var stream bytes.Buffer
		var lines []string
		for i, n := range lens {
			l := strings.Repeat(string(rune('a'+i)), n) + "\n"
			lines = append(lines, l)
			stream.WriteString(l)
		}
		if huge {
			stream.WriteString(strings.Repeat("z", 1<<20))
		}
		cr := &countingReader{r: &stream}
		br := bufio.NewReaderSize(cr, bufSize)
		for i, l := range lines {
			before := cr.n
			got, err := readLine(br, maxLen)
			if len(l) <= maxLen {
				if err != nil || string(got) != l {
					t.Fatalf("line %d (%d bytes, max %d): %q, %v", i, len(l), maxLen, got, err)
				}
				continue
			}
			if err == nil {
				t.Fatalf("line %d (%d bytes) accepted over max %d", i, len(l), maxLen)
			}
			if read := cr.n - before; read > maxLen+2*bufSize {
				t.Fatalf("refusing a %d-byte line read %d bytes (max %d, buffer %d)", len(l), read, maxLen, bufSize)
			}
			return // the connection is dropped after a refused line
		}
		if huge {
			before := cr.n
			if _, err := readLine(br, maxLen); err == nil {
				t.Fatal("unterminated megabyte accepted")
			}
			if read := cr.n - before; read > maxLen+2*bufSize {
				t.Fatalf("refusing an unterminated line read %d bytes (max %d, buffer %d)", read, maxLen, bufSize)
			}
		}
	})
}

func propStartRelay(t interface {
	Fatalf(string, ...any)
	Cleanup(func())
}) (*Server, string) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := NewServer()
	go srv.Serve(ln)
	t.Cleanup(func() { _ = srv.Close() })
	return srv, ln.Addr().String()
}

// relayT adapts *rapid.T so helpers can register cleanups that run when the
// check ends.
type relayT struct {
	*rapid.T
	cleanups []func()
}

func (r *relayT) Cleanup(f func()) { r.cleanups = append(r.cleanups, f) }
func (r *relayT) done() {
	for i := len(r.cleanups) - 1; i >= 0; i-- {
		r.cleanups[i]()
	}
}

func eventually(cond func() bool) bool {
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
		if cond() {
			return true
		}
	}
	return cond()
}

// TestProp_DeviceIDStaysWithItsKey: over any sequence of registrations and
// disconnects by devices that share ids but not keys, an online deviceId is
// only ever taken over by the same public key with a proof of possession of
// its private key; a different key, or the same key without that proof, is
// refused and the owner stays registered, a proven same-key re-registration
// replaces the old control connection, and a closed owner frees the id.
//
// Covers a77aa00 (#73): "relay.Server 拒绝不同公钥顶替同一活跃 deviceId 注册".
func TestProp_DeviceIDStaysWithItsKey(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		t := &relayT{T: rt}
		defer t.done()
		srv, addr := propStartRelay(t)

		type owner struct {
			key  string
			conn net.Conn
			br   *bufio.Reader
		}
		owners := map[string]*owner{}
		var conns []net.Conn
		defer func() {
			for _, c := range conns {
				c.Close()
			}
		}()
		agentKey := func(dev string) (string, bool) {
			srv.mu.Lock()
			defer srv.mu.Unlock()
			a, ok := srv.agents[dev]
			if !ok {
				return "", false
			}
			return a.presence.PublicKey, true
		}

		// Public keys are public, so taking over an online id also needs a
		// signature by the private key (registrationProven).
		privs := map[string]ed25519.PrivateKey{}
		pubs := map[string]string{}
		for _, k := range []string{"key-1", "key-2"} {
			pub, priv, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				t.Fatalf("key: %v", err)
			}
			privs[k], pubs[k] = priv, base64.StdEncoding.EncodeToString(pub)
		}

		ops := rapid.IntRange(1, 12).Draw(t.T, "ops")
		for i := 0; i < ops; i++ {
			dev := rapid.SampledFrom([]string{"dev-a", "dev-b"}).Draw(t.T, "dev")
			if o := owners[dev]; o != nil && rapid.Bool().Draw(t.T, "disconnect") {
				o.conn.Close()
				delete(owners, dev)
				if !eventually(func() bool { _, ok := agentKey(dev); return !ok }) {
					t.Fatalf("%s still registered after its owner disconnected", dev)
				}
				continue
			}
			key := rapid.SampledFrom([]string{"key-1", "key-2"}).Draw(t.T, "key")
			c, err := net.Dial("tcp", addr)
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			conns = append(conns, c)
			proof := rapid.Bool().Draw(t.T, "proof")
			reg := ctrlMsg{Type: "register", DeviceID: dev, PublicKey: pubs[key]}
			if proof {
				signRegistration(&reg, privs[key], time.Now())
			}
			if err := writeJSONLine(c, reg); err != nil {
				t.Fatalf("register: %v", err)
			}
			br := bufio.NewReader(c)
			c.SetReadDeadline(time.Now().Add(3 * time.Second))
			line, err := readLine(br, maxControlLine)
			if err != nil {
				t.Fatalf("no reply to register: %v", err)
			}
			c.SetReadDeadline(time.Time{})
			var ack ctrlMsg
			json.Unmarshal(line, &ack)

			prev := owners[dev]
			wantOK := prev == nil || (prev.key == key && proof)
			if ack.OK != wantOK {
				t.Fatalf("register %s with %s (proof=%v) while owner=%v: ok=%v, want %v", dev, key, proof, prev != nil, ack.OK, wantOK)
			}
			if wantOK {
				owners[dev] = &owner{key: key, conn: c, br: br}
				if prev != nil {
					prev.conn.SetReadDeadline(time.Now().Add(3 * time.Second))
					if _, err := prev.br.ReadByte(); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
						t.Fatalf("replaced control connection of %s left open", dev)
					}
				}
			}
			for d, o := range owners {
				if k, ok := agentKey(d); !ok || k != pubs[o.key] {
					t.Fatalf("relay has %s -> %q (online %v), model says %q", d, k, ok, pubs[o.key])
				}
			}
		}
	})
}

// TestProp_SpliceClosesPeerWhenOneEndExits: whatever the two ends of a
// relayed stream exchange and whichever end hangs up first, the other end
// receives everything sent before the hang-up and then sees the stream end
// promptly, instead of hanging on a half-dead splice.
//
// Covers a77aa00 (#73): "中继 splice 单端退出时立即关闭对端".
func TestProp_SpliceClosesPeerWhenOneEndExits(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		t := &relayT{T: rt}
		defer t.done()
		_, addr := propStartRelay(t)
		streams := make(chan net.Conn, 1)
		callee := &Client{RelayAddr: addr, Presence: PeerPresence{DeviceID: "callee", PublicKey: "k"},
			OnStream: func(s net.Conn, _ string) { streams <- s }}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		callee.Start(ctx)
		defer callee.Stop()
		if !eventually(callee.Connected) {
			t.Fatalf("callee never registered")
		}
		caller, err := Dial(ctx, addr, "caller", "Caller", "callee")
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer caller.Close()
		var other net.Conn
		select {
		case other = <-streams:
		case <-time.After(3 * time.Second):
			t.Fatalf("callee never got the stream")
		}
		defer other.Close()

		ends := [2]net.Conn{caller, other}
		var sent [2]bytes.Buffer
		var recv [2]lockedBuf
		readDone := [2]chan error{make(chan error, 1), make(chan error, 1)}
		for i := range ends {
			go func(i int) {
				_, err := io.Copy(&recv[i], ends[i])
				readDone[i] <- err
			}(i)
		}
		chunks := rapid.SliceOfN(rapid.Custom(func(t *rapid.T) [2]int {
			return [2]int{rapid.IntRange(0, 1).Draw(t, "from"), rapid.IntRange(1, 5000).Draw(t, "n")}
		}), 0, 8).Draw(t.T, "chunks")
		for k, c := range chunks {
			b := bytes.Repeat([]byte{byte('a' + k)}, c[1])
			if _, err := ends[c[0]].Write(b); err != nil {
				t.Fatalf("write: %v", err)
			}
			sent[c[0]].Write(b)
		}
		quitter := rapid.IntRange(0, 1).Draw(t.T, "quitter")
		stayer := 1 - quitter
		// The quitter takes everything addressed to it, then hangs up.
		if !eventually(func() bool { return recv[quitter].Len() == sent[stayer].Len() }) {
			t.Fatalf("end %d got %d of %d bytes before hanging up", quitter, recv[quitter].Len(), sent[stayer].Len())
		}
		ends[quitter].Close()
		select {
		case err := <-readDone[stayer]:
			if err != nil {
				t.Fatalf("end %d read error %v, want a clean end of stream", stayer, err)
			}
		case <-time.After(3 * time.Second):
			ends[stayer].Close()
			<-readDone[stayer]
			t.Fatalf("end %d still waiting 3s after end %d hung up (got %d of %d bytes)", stayer, quitter, recv[stayer].Len(), sent[quitter].Len())
		}
		if got := recv[stayer].Bytes(); !bytes.Equal(got, sent[quitter].Bytes()) {
			t.Fatalf("end %d received %d bytes, %d were sent before the hang-up", stayer, len(got), sent[quitter].Len())
		}
	})
}

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedBuf) Len() int { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Len() }
func (l *lockedBuf) Bytes() []byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	return bytes.Clone(l.b.Bytes())
}

// TestProp_DialHonoursContext: a relay that accepts the connection but never
// answers cannot hold Dial past the caller's cancellation or deadline,
// whenever it comes.
//
// Covers a77aa00 (#73): "relay.Dial 绑定 ctx 取消关闭底层连接，防止中继未回
// ready 时阻塞".
func TestProp_DialHonoursContext(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var held []net.Conn
	// closeHeld closes the relay ends accepted so far, so a check's socket
	// does not outlive it (1000 checks would otherwise run out of
	// descriptors and stop the accept loop).
	closeHeld := func() {
		mu.Lock()
		for _, c := range held {
			c.Close()
		}
		held = nil
		mu.Unlock()
	}
	accepting := make(chan struct{})
	go func() {
		defer close(accepting)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			held = append(held, c) // read nothing, answer nothing
			mu.Unlock()
		}
	}()
	defer func() {
		ln.Close()
		<-accepting
		closeHeld()
	}()
	rapid.Check(t, func(t *rapid.T) {
		t.Cleanup(closeHeld)
		after := time.Duration(rapid.IntRange(0, 30).Draw(t, "cancelAfterMs")) * time.Millisecond
		useDeadline := rapid.Bool().Draw(t, "deadline")
		var ctx context.Context
		var cancel context.CancelFunc
		if useDeadline {
			ctx, cancel = context.WithTimeout(context.Background(), after)
		} else {
			ctx, cancel = context.WithCancel(context.Background())
			time.AfterFunc(after, cancel)
		}
		defer cancel()
		res := make(chan error, 1)
		go func() {
			c, err := Dial(ctx, ln.Addr().String(), "a", "A", "b")
			if c != nil {
				c.Close()
			}
			res <- err
		}()
		select {
		case err := <-res:
			if err == nil {
				t.Fatalf("Dial succeeded against a silent relay")
			}
		case <-time.After(after + 2*time.Second):
			closeHeld()
			<-res
			t.Fatalf("Dial still blocked 2s after the context ended (%v)", after)
		}
	})
}
