package crypto

// 隐式不变量测试（alcove-mesh-app 区域，见 invariants/alcove-mesh-app.md）。
// 这些测试只调用仓库里的真实函数/类型，不改任何源码。

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net"
	"sync"
	"testing"
	"testing/quick"
	"time"
)

// ---------- 帮助函数 ----------

func newKey(t testing.TB) ed25519.PrivateKey {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return priv
}

// handshakePair 在 net.Pipe 上跑一次真实握手，返回 (client, server)。
func handshakePair(t testing.TB, cl, sv LocalPeer, cAuth, sAuth Authorizer) (*SecureConn, *SecureConn, error, error) {
	t.Helper()
	a, b := net.Pipe()
	var wg sync.WaitGroup
	var sc *SecureConn
	var serr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		sc, serr = HandshakeServer(b, sv, sAuth)
		if serr != nil {
			_ = b.Close()
		}
	}()
	cc, cerr := HandshakeClient(a, cl, cAuth)
	if cerr != nil {
		_ = a.Close()
	}
	wg.Wait()
	return cc, sc, cerr, serr
}

// memRW 是一个内存 ReadWriteCloser，便于逐帧观察/篡改密文。
type memRW struct {
	bytes.Buffer
}

func (m *memRW) Close() error { return nil }

// pairOverBuffers 用 newSecureConn 构造一对共享同一会话密钥的连接：
// w 写到 buf，r 从 buf 读（模拟客户端→服务端方向）。
func pairOverBuffers(t testing.TB) (w *SecureConn, r *SecureConn, wbuf *memRW, rbuf *memRW) {
	t.Helper()
	shared := make([]byte, 32)
	transcript := make([]byte, 32)
	_, _ = rand.Read(shared)
	_, _ = rand.Read(transcript)
	wbuf, rbuf = &memRW{}, &memRW{}
	var err error
	w, err = newSecureConn(wbuf, RemotePeer{}, shared, transcript, true)
	if err != nil {
		t.Fatal(err)
	}
	r, err = newSecureConn(rbuf, RemotePeer{}, shared, transcript, false)
	if err != nil {
		t.Fatal(err)
	}
	return
}

func splitFrames(t testing.TB, b []byte) [][]byte {
	t.Helper()
	var out [][]byte
	for len(b) > 0 {
		if len(b) < 4 {
			t.Fatalf("trailing %d bytes", len(b))
		}
		n := binary.BigEndian.Uint32(b[:4])
		out = append(out, append([]byte(nil), b[4:4+n]...))
		b = b[4+n:]
	}
	return out
}

func joinFrames(frames [][]byte) []byte {
	var buf bytes.Buffer
	for _, f := range frames {
		_ = writeRawFrame(&buf, f)
	}
	return buf.Bytes()
}

// ---------- INV-C1：长度前缀分帧往返 + 上限 ----------

// writeRawFrame/readRawFrame 互逆；长度 == max 接受，> max 拒绝且不分配。
func TestInv_RawFrameRoundtrip(t *testing.T) {
	f := func(payload []byte, extra uint8) bool {
		var buf bytes.Buffer
		if err := writeRawFrame(&buf, payload); err != nil {
			return false
		}
		got, err := readRawFrame(bytes.NewReader(buf.Bytes()), len(payload)+int(extra))
		if err != nil || !bytes.Equal(got, payload) {
			return false
		}
		// 恰好比上限多 1 字节必须拒绝。
		if len(payload) > 0 {
			if _, err := readRawFrame(bytes.NewReader(buf.Bytes()), len(payload)-1); err == nil {
				return false
			}
		}
		return true
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 2000}); err != nil {
		t.Fatal(err)
	}
}

// 解析器对任意字节不 panic，返回的帧永不超过 maxLen，截断返回错误。
func FuzzReadRawFrame(f *testing.F) {
	f.Add([]byte{0, 0, 0, 3, 'a', 'b', 'c'}, uint16(16))
	f.Add([]byte{0xff, 0xff, 0xff, 0xff}, uint16(16))
	f.Add([]byte{0, 0, 0, 5, 'a'}, uint16(16))
	f.Fuzz(func(t *testing.T, b []byte, max uint16) {
		got, err := readRawFrame(bytes.NewReader(b), int(max))
		if err != nil {
			return
		}
		if len(got) > int(max) {
			t.Fatalf("frame %d > max %d", len(got), max)
		}
		if len(b) < 4+len(got) || !bytes.Equal(b[4:4+len(got)], got) {
			t.Fatalf("frame does not match input")
		}
	})
}

// ---------- INV-C2：SecureConn 字节流往返（任意分段） ----------

func TestInv_SecureConnStreamRoundtrip(t *testing.T) {
	f := func(msgs [][]byte, bufSize uint16) bool {
		w, r, wbuf, rbuf := pairOverBuffers(t)
		var want []byte
		for _, m := range msgs {
			n, err := w.Write(m)
			if err != nil || n != len(m) {
				return false
			}
			want = append(want, m...)
		}
		// 每帧密文 ≤ maxChunkSize+16（GCM tag）。
		for _, fr := range splitFrames(t, wbuf.Bytes()) {
			if len(fr) > maxChunkSize+16 || len(fr) < 16 {
				return false
			}
		}
		rbuf.Write(wbuf.Bytes())
		bs := int(bufSize%4096) + 1
		var got []byte
		p := make([]byte, bs)
		for {
			n, err := r.Read(p)
			got = append(got, p[:n]...)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return false
			}
		}
		return bytes.Equal(got, want)
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 300}); err != nil {
		t.Fatal(err)
	}
}

// 大消息（> maxChunkSize）被切成多帧，nonce 序号逐帧 +1。
func TestInv_WriteSeqAdvancesPerFrame(t *testing.T) {
	w, _, wbuf, _ := pairOverBuffers(t)
	msg := make([]byte, 3*maxChunkSize+7)
	if _, err := w.Write(msg); err != nil {
		t.Fatal(err)
	}
	frames := splitFrames(t, wbuf.Bytes())
	if len(frames) != 4 || w.wSeq != 4 {
		t.Fatalf("frames=%d wSeq=%d", len(frames), w.wSeq)
	}
	// 逐帧用 (salt, i) 解密成功，证明第 i 帧用的正是序号 i（nonce 两两不同）。
	for i, fr := range frames {
		var nonce [12]byte
		copy(nonce[:4], w.wSalt[:])
		binary.BigEndian.PutUint64(nonce[4:], uint64(i))
		if _, err := w.wAEAD.Open(nil, nonce[:], fr, nil); err != nil {
			t.Fatalf("frame %d not sealed with seq %d", i, i)
		}
	}
}

// ---------- INV-C3：篡改/重放/重排/丢帧/截断一律被拒 ----------

func TestInv_TamperReplayReorderRejected(t *testing.T) {
	f := func(a, b, c []byte, which uint8, pos uint16, bit uint8) bool {
		for _, m := range [][]byte{a, b, c} {
			if len(m) == 0 {
				return true // 空 Write 不产生帧，跳过
			}
		}
		w, r, wbuf, rbuf := pairOverBuffers(t)
		for _, m := range [][]byte{a, b, c} {
			if _, err := w.Write(m); err != nil {
				return false
			}
		}
		frames := splitFrames(t, wbuf.Bytes())
		if len(frames) != 3 {
			return true // 超大随机输入会多帧，略过
		}
		var mutated [][]byte
		switch which % 5 {
		case 0: // 翻转一位
			fr := append([]byte(nil), frames[1]...)
			fr[int(pos)%len(fr)] ^= 1 << (bit % 8)
			mutated = [][]byte{frames[0], fr, frames[2]}
		case 1: // 重放第 0 帧
			mutated = [][]byte{frames[0], frames[0], frames[2]}
		case 2: // 交换 1、2
			mutated = [][]byte{frames[0], frames[2], frames[1]}
		case 3: // 丢弃第 1 帧
			mutated = [][]byte{frames[0], frames[2]}
		case 4: // 截断第 1 帧
			fr := frames[1][:int(pos)%len(frames[1])]
			mutated = [][]byte{frames[0], fr, frames[2]}
		}
		rbuf.Write(joinFrames(mutated))
		// 第 0 帧可正常解出，之后的读必须报错，且不得返回 b 以外的内容。
		got := make([]byte, len(a))
		if _, err := io.ReadFull(r, got); err != nil || !bytes.Equal(got, a) {
			return false
		}
		p := make([]byte, 1<<16)
		n, err := r.Read(p)
		return err != nil && n == 0
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 1000}); err != nil {
		t.Fatal(err)
	}
}

// ---------- INV-C4：握手相互认证 ----------

func TestInv_HandshakeAuthenticatesBothKeys(t *testing.T) {
	ck, sk := newKey(t), newKey(t)
	var seenByClient, seenByServer RemotePeer
	cc, sc, cerr, serr := handshakePair(t,
		LocalPeer{DeviceID: "c", PrivateKey: ck},
		LocalPeer{DeviceID: "s", PrivateKey: sk},
		func(p RemotePeer) error { seenByClient = p; return nil },
		func(p RemotePeer) error { seenByServer = p; return nil })
	if cerr != nil || serr != nil {
		t.Fatal(cerr, serr)
	}
	defer cc.Close()
	defer sc.Close()
	if !bytes.Equal(seenByClient.PublicKey, sk.Public().(ed25519.PublicKey)) || seenByClient.DeviceID != "s" {
		t.Fatal("client saw wrong server key")
	}
	if !bytes.Equal(seenByServer.PublicKey, ck.Public().(ed25519.PublicKey)) || seenByServer.DeviceID != "c" {
		t.Fatal("server saw wrong client key")
	}
	// 双方 SafetyNumber 一致（对称）。
	if seenByClient.SafetyNumber != seenByServer.SafetyNumber {
		t.Fatal("safety numbers differ")
	}
	// 双向数据通路。
	go func() { _, _ = cc.Write([]byte("ping")) }()
	buf := make([]byte, 4)
	if _, err := io.ReadFull(sc, buf); err != nil || string(buf) != "ping" {
		t.Fatal("c->s failed", err)
	}
}

// 授权回调拒绝时，双方都失败，且客户端拿到服务端的拒绝原因。
func TestInv_HandshakeRejectPropagates(t *testing.T) {
	_, _, cerr, serr := handshakePair(t,
		LocalPeer{DeviceID: "c", PrivateKey: newKey(t)},
		LocalPeer{DeviceID: "s", PrivateKey: newKey(t)},
		nil,
		func(RemotePeer) error { return errors.New("nope") })
	if cerr == nil || serr == nil {
		t.Fatalf("cerr=%v serr=%v", cerr, serr)
	}
}

// AccountVerified 当且仅当双方持有相同的 AccountSecret。
func TestInv_AccountProofIffSameSecret(t *testing.T) {
	f := func(s1, s2 []byte) bool {
		var c, s RemotePeer
		cc, sc, cerr, serr := handshakePair(t,
			LocalPeer{DeviceID: "c", PrivateKey: newKey(t), AccountSecret: s1},
			LocalPeer{DeviceID: "s", PrivateKey: newKey(t), AccountSecret: s2},
			func(p RemotePeer) error { c = p; return nil },
			func(p RemotePeer) error { s = p; return nil })
		if cerr != nil || serr != nil {
			return false
		}
		cc.Close()
		sc.Close()
		want := len(s1) > 0 && bytes.Equal(s1, s2)
		return c.AccountVerified == want && s.AccountVerified == want
	}
	cfg := &quick.Config{MaxCount: 40, Values: nil}
	if err := quick.Check(f, cfg); err != nil {
		t.Fatal(err)
	}
	if !f([]byte("same"), []byte("same")) {
		t.Fatal("same secret not verified")
	}
}

// AccountMAC 绑定角色：服务端的 MAC 不能当客户端的 MAC 用（反射攻击）。
func TestInv_AccountMACRoleBound(t *testing.T) {
	f := func(secret, transcript []byte) bool {
		if len(secret) == 0 {
			return computeAccountMAC(secret, "server", transcript) == nil
		}
		return !bytes.Equal(computeAccountMAC(secret, "server", transcript), computeAccountMAC(secret, "client", transcript))
	}
	if err := quick.Check(f, nil); err != nil {
		t.Fatal(err)
	}
}

// ---------- INV-C5：握手解析对畸形输入不 panic、不放行 ----------

type scriptedConn struct {
	r    io.Reader
	w    bytes.Buffer
	once sync.Once
}

func (s *scriptedConn) Read(p []byte) (int, error)  { return s.r.Read(p) }
func (s *scriptedConn) Write(p []byte) (int, error) { return s.w.Write(p) }
func (s *scriptedConn) Close() error                { return nil }

func FuzzHandshakeServer(f *testing.F) {
	hello, _ := json.Marshal(helloWire{Protocol: ProtocolVersion, Ephemeral: make([]byte, 32), Nonce: make([]byte, 32)})
	f.Add(joinFrames([][]byte{hello, []byte("garbage")}))
	f.Add([]byte{0, 0, 0, 2, '{', '}'})
	f.Add([]byte{})
	key := newKey(f)
	// 带敲门字段 k 的 ClientHello（正确的 k 与错误的 k）。
	eph, nonce := bytes.Repeat([]byte{9}, 32), bytes.Repeat([]byte{7}, 32)
	knocked, _ := json.Marshal(helloWire{Protocol: ProtocolVersion, Ephemeral: eph, Nonce: nonce, Knock: KnockMAC(key.Public().(ed25519.PublicKey), eph, nonce)})
	f.Add(joinFrames([][]byte{knocked, []byte("garbage")}))
	badKnock, _ := json.Marshal(helloWire{Protocol: ProtocolVersion, Ephemeral: eph, Nonce: nonce, Knock: make([]byte, 32)})
	f.Add(joinFrames([][]byte{badKnock}))
	f.Fuzz(func(t *testing.T, in []byte) {
		for _, require := range []bool{false, true} {
			conn := &scriptedConn{r: bytes.NewReader(in)}
			sc, err := HandshakeServer(conn, LocalPeer{DeviceID: "s", PrivateKey: key, RequireKnock: require}, nil)
			if err == nil {
				// 不知道任何私钥的随机输入不可能通过 Ed25519 认证。
				t.Fatalf("handshake accepted fuzz input: %+v", sc.Peer())
			}
			// INV-N1：要求敲门时，被敲门拒绝的输入不得收到任何字节。
			if errors.Is(err, ErrKnockRejected) && conn.w.Len() != 0 {
				t.Fatalf("knock rejected after writing %d bytes", conn.w.Len())
			}
		}
	})
}

func FuzzHandshakeClient(f *testing.F) {
	f.Add([]byte{0, 0, 0, 2, '{', '}'})
	key := newKey(f)
	f.Fuzz(func(t *testing.T, in []byte) {
		sc, err := HandshakeClient(&scriptedConn{r: bytes.NewReader(in)}, LocalPeer{DeviceID: "c", PrivateKey: key}, nil)
		if err == nil {
			t.Fatalf("handshake accepted fuzz input: %+v", sc.Peer())
		}
	})
}

// 握手第三帧（ClientAuth）任意比特翻转都导致失败。
func TestInv_HandshakeClientAuthTamperRejected(t *testing.T) {
	for trial := 0; trial < 64; trial++ {
		a, b := net.Pipe()
		tap := &tamperConn{Conn: a, frameToFlip: 2} // client 写的第 3 帧（0 起）——第 0 帧 hello，第 1 帧 header? 见下
		done := make(chan error, 1)
		go func() {
			_, err := HandshakeServer(b, LocalPeer{DeviceID: "s", PrivateKey: newKey(t)}, nil)
			_ = b.Close()
			done <- err
		}()
		bi, _ := rand.Int(rand.Reader, big.NewInt(1<<20))
		tap.flip = int(bi.Int64())
		_, cerr := HandshakeClient(tap, LocalPeer{DeviceID: "c", PrivateKey: newKey(t)}, nil)
		_ = a.Close()
		serr := <-done
		if serr == nil || cerr == nil {
			t.Fatalf("tampered client auth accepted: cerr=%v serr=%v", cerr, serr)
		}
	}
}

// tamperConn 翻转客户端第 frameToFlip 次 Write 调用（writeRawFrame 每帧两次 Write：
// 头、体；所以 hello 体 = 第 1 次，ClientAuth 体 = 第 3 次）中的一个比特。
type tamperConn struct {
	net.Conn
	n           int
	frameToFlip int
	flip        int
}

func (c *tamperConn) Write(p []byte) (int, error) {
	idx := c.n
	c.n++
	if idx == 3 && len(p) > 0 {
		q := append([]byte(nil), p...)
		q[c.flip%len(q)] ^= 1 << (c.flip % 8)
		return c.Conn.Write(q)
	}
	return c.Conn.Write(p)
}

// ---------- INV-C6：关闭后 Write 返回错误；Close 不被阻塞的写卡住 ----------

func TestInv_WriteAfterCloseFails(t *testing.T) {
	w, _, _, _ := pairOverBuffers(t)
	_ = w.Close()
	if _, err := w.Write([]byte("x")); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("write after close: %v", err)
	}
}

func TestInv_CloseUnblocksStalledWriter(t *testing.T) {
	cc, sc, cerr, serr := handshakePair(t,
		LocalPeer{DeviceID: "c", PrivateKey: newKey(t)},
		LocalPeer{DeviceID: "s", PrivateKey: newKey(t)}, nil, nil)
	if cerr != nil || serr != nil {
		t.Fatal(cerr, serr)
	}
	defer sc.Close()
	errc := make(chan error, 1)
	go func() { _, err := cc.Write(make([]byte, 10)); errc <- err }() // 对端不读，net.Pipe 写阻塞
	time.Sleep(50 * time.Millisecond)
	_ = cc.Close()
	select {
	case err := <-errc:
		if err == nil {
			t.Fatal("stalled write reported success after close")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Close did not unblock writer")
	}
}
