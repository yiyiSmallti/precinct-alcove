package crypto

// 已修复的反例测试（原 *_invariant_cex_test.go，带 invariants_cex 标签；修复后转为普通测试）。
// 断言的是不变量本身，见 invariants/alcove-mesh-app.md。

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/auth"
)

// failOnceRaw：第一次写帧体时只写出前 k 字节然后报错（例如带写超时的 net.Conn、
// 可恢复的 websocket/QUIC 流），之后的写都正常。
type failOnceRaw struct {
	buf    bytes.Buffer
	calls  int
	failAt int
	k      int
}

func (f *failOnceRaw) Write(p []byte) (int, error) {
	f.calls++
	if f.calls == f.failAt {
		n := f.k
		if n > len(p) {
			n = len(p)
		}
		f.buf.Write(p[:n])
		return n, errors.New("i/o timeout")
	}
	return f.buf.Write(p)
}
func (f *failOnceRaw) Read([]byte) (int, error) { return 0, errors.New("unused") }
func (f *failOnceRaw) Close() error             { return nil }

// CEX-C1：SecureConn.Write 在底层写失败后不推进 wSeq，也不把连接标记为坏，
// 下一次 Write 用同一 (key, nonce) 加密不同明文 —— AES-GCM nonce 复用。
// 期望：nonce 永不重复（或写失败后连接作废）。实际：第二帧与第一帧 nonce 相同。
func TestCex_NonceReuseAfterFailedWrite(t *testing.T) {
	shared := make([]byte, 32)
	tr := make([]byte, 32)
	_, _ = rand.Read(shared)
	_, _ = rand.Read(tr)
	raw := &failOnceRaw{failAt: 1, k: 24} // 头和体一次写出：第 1 次 Write 只写出头 4 字节 + 体 20 字节后报错
	w, err := newSecureConn(raw, RemotePeer{}, shared, tr, true)
	if err != nil {
		t.Fatal(err)
	}
	p1 := []byte("SECRET-ONE: transfer 100 to alice")
	p2 := []byte("public-two: hello world, nothing")
	if _, err := w.Write(p1); err == nil {
		t.Fatal("expected first write to fail")
	}
	if _, err := w.Write(p2); err != nil {
		t.Fatalf("second write: %v", err)
	}
	wire := raw.buf.Bytes()
	ct1Prefix := wire[4 : 4+20] // 第一帧（被截断）泄露在线上的前 20 字节
	ct2 := wire[4+20+4:]        // 第二帧完整密文
	leak := make([]byte, 20)
	for i := range leak {
		leak[i] = ct1Prefix[i] ^ ct2[i] ^ p2[i]
	}
	// 观察者（例如盲中继）由 ct1⊕ct2⊕p2 还原出 p1 的前缀。
	if bytes.Equal(leak, p1[:20]) {
		t.Fatalf("nonce reused: relay recovers plaintext prefix %q from two ciphertexts (wSeq=%d)", leak, w.wSeq)
	}
}

// CEX-C2：HandshakeServer 在验证/授权客户端之前就把自己的 AccountMAC 发给任何连上来的人。
// AccountSecret = SHA256(常量|AccountKey|口令)，无慢哈希；AccountKey 可由公开账号 ID 算出。
// 因而一个完全未受信任的客户端只连一次就能离线穷举口令。
// 期望：未认证对端得不到可离线验证口令的材料。实际：拿到后离线穷举成功。
func TestCex_UnauthenticatedClientGetsOfflinePassphraseOracle(t *testing.T) {
	acctKey := auth.AccountKeyFor("github", "https://github.com", "583231") // 公开的 GitHub 数字 ID
	secret := auth.DeriveAccountSecret(acctKey, "dragon42")
	a, b := net.Pipe()
	go func() {
		_, _ = HandshakeServer(b, LocalPeer{DeviceID: "victim", PrivateKey: newKey(t), AccountSecret: secret}, nil)
		_ = b.Close()
	}()
	defer a.Close()

	// 攻击者：只做到读出 ServerAuth 为止，不发任何凭据。
	eph, _ := ecdh.X25519().GenerateKey(rand.Reader)
	nonce := make([]byte, 32)
	_, _ = rand.Read(nonce)
	ch, _ := json.Marshal(helloWire{Protocol: ProtocolVersion, Ephemeral: eph.PublicKey().Bytes(), Nonce: nonce})
	if err := writeRawFrame(a, ch); err != nil {
		t.Fatal(err)
	}
	sh, err := readRawFrame(a, maxHandshakeFrame)
	if err != nil {
		t.Fatal(err)
	}
	var sHello helloWire
	_ = json.Unmarshal(sh, &sHello)
	spub, _ := ecdh.X25519().NewPublicKey(sHello.Ephemeral)
	shared, _ := eph.ECDH(spub)
	tr := handshakeTranscript(ch, sh)
	_, s2c, _ := deriveHandshakeAEADs(shared, tr)
	enc, err := readRawFrame(a, maxHandshakeFrame)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := openHandshake(s2c, 1, enc, tr)
	if err != nil {
		t.Fatal(err)
	}
	var sAuth authPayload
	_ = json.Unmarshal(plain, &sAuth)
	if len(sAuth.AccountMAC) == 0 {
		t.Skip("server did not disclose MAC (fixed)")
	}
	// 离线字典攻击（这里用小字典示意；SHA-256 每秒可试数十亿次）。
	dict := []string{"123456", "password", "qwerty", "alcove", "dragon", "dragon1", "dragon42", "letmein"}
	for _, guess := range dict {
		mac := computeAccountMAC(auth.DeriveAccountSecret(acctKey, guess), "server", tr)
		if bytes.Equal(mac, sAuth.AccountMAC) {
			t.Fatalf("unauthenticated client recovered trust passphrase offline: %q", guess)
		}
	}
}

// ---------- 修复后的补充回归测试 ----------

// manualClient 手工走客户端一侧：发 hello、读 ServerAuth、发带（或不带）MAC 的 ClientAuth、读 ack。
func manualClient(t *testing.T, srvSecret, cliSecret []byte) (sAuth authPayload, ack ackWire) {
	t.Helper()
	a, b := net.Pipe()
	go func() {
		_, _ = HandshakeServer(b, LocalPeer{DeviceID: "srv", PrivateKey: newKey(t), AccountSecret: srvSecret}, nil)
		_ = b.Close()
	}()
	defer a.Close()
	eph, _ := ecdh.X25519().GenerateKey(rand.Reader)
	nonce := make([]byte, 32)
	_, _ = rand.Read(nonce)
	ch, _ := json.Marshal(helloWire{Protocol: ProtocolVersion, Ephemeral: eph.PublicKey().Bytes(), Nonce: nonce})
	if err := writeRawFrame(a, ch); err != nil {
		t.Fatal(err)
	}
	sh, err := readRawFrame(a, maxHandshakeFrame)
	if err != nil {
		t.Fatal(err)
	}
	var sHello helloWire
	_ = json.Unmarshal(sh, &sHello)
	spub, _ := ecdh.X25519().NewPublicKey(sHello.Ephemeral)
	shared, _ := eph.ECDH(spub)
	tr := handshakeTranscript(ch, sh)
	c2s, s2c, _ := deriveHandshakeAEADs(shared, tr)
	enc, err := readRawFrame(a, maxHandshakeFrame)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := openHandshake(s2c, 1, enc, tr)
	if err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal(plain, &sAuth)
	k := newKey(t)
	cAuth, _ := json.Marshal(authPayload{DeviceID: "cli", PublicKey: k.Public().(ed25519.PublicKey),
		Signature: ed25519.Sign(k, signInput("client", tr)), AccountMAC: computeAccountMAC(cliSecret, "client", tr)})
	if err := writeRawFrame(a, sealHandshake(c2s, 1, cAuth, tr)); err != nil {
		t.Fatal(err)
	}
	enc, err = readRawFrame(a, maxHandshakeFrame)
	if err != nil {
		t.Fatal(err)
	}
	plain, err = openHandshake(s2c, 2, enc, tr)
	if err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal(plain, &ack)
	return sAuth, ack
}

// 修复 CEX-C2 后：服务端的 AccountMAC 只在 ack 里、且只发给已用同一口令证明自己的客户端。
func TestFix_ServerAccountMACOnlyAfterClientProof(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	for _, tc := range []struct {
		name    string
		cli     []byte
		wantMAC bool
	}{
		{"no-proof", nil, false},
		{"wrong-proof", []byte("fedcba9876543210fedcba9876543210"), false},
		{"valid-proof", secret, true},
	} {
		sAuth, ack := manualClient(t, secret, tc.cli)
		if len(sAuth.AccountMAC) != 0 {
			t.Fatalf("%s: ServerAuth discloses AccountMAC before the client is authenticated", tc.name)
		}
		if got := len(ack.AccountMAC) > 0; got != tc.wantMAC || !ack.OK {
			t.Fatalf("%s: ack ok=%v carries MAC=%v, want %v", tc.name, ack.OK, got, tc.wantMAC)
		}
	}
}

// 兼容旧版服务端：它在 ServerAuth 里就带 AccountMAC，新客户端照旧验证，且授权回调只需一次。
func TestFix_ClientAcceptsLegacyServerAccountMAC(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	a, b := net.Pipe()
	defer a.Close()
	srvKey := newKey(t)
	go func() { // 旧版服务端：MAC 在 ServerAuth，ack 只有 ok。
		defer b.Close()
		chb, err := readRawFrame(b, maxHandshakeFrame)
		if err != nil {
			return
		}
		var cHello helloWire
		_ = json.Unmarshal(chb, &cHello)
		cpub, _ := ecdh.X25519().NewPublicKey(cHello.Ephemeral)
		eph, _ := ecdh.X25519().GenerateKey(rand.Reader)
		nonce := make([]byte, 32)
		_, _ = rand.Read(nonce)
		sh, _ := json.Marshal(helloWire{Protocol: ProtocolVersion, Ephemeral: eph.PublicKey().Bytes(), Nonce: nonce})
		_ = writeRawFrame(b, sh)
		shared, _ := eph.ECDH(cpub)
		tr := handshakeTranscript(chb, sh)
		_, s2c, _ := deriveHandshakeAEADs(shared, tr)
		sAuth, _ := json.Marshal(authPayload{DeviceID: "old", PublicKey: srvKey.Public().(ed25519.PublicKey),
			Signature: ed25519.Sign(srvKey, signInput("server", tr)), AccountMAC: computeAccountMAC(secret, "server", tr)})
		_ = writeRawFrame(b, sealHandshake(s2c, 1, sAuth, tr))
		if _, err := readRawFrame(b, maxHandshakeFrame); err != nil {
			return
		}
		ack, _ := json.Marshal(map[string]bool{"ok": true})
		_ = writeRawFrame(b, sealHandshake(s2c, 2, ack, tr))
		_, _ = io.Copy(io.Discard, b)
	}()
	calls := 0
	sc, err := HandshakeClient(a, LocalPeer{DeviceID: "new", PrivateKey: newKey(t), AccountSecret: secret}, func(p RemotePeer) error {
		calls++
		if !p.AccountVerified || p.AccountProofPending {
			return errors.New("legacy server proof not verified")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = sc.Close()
	// Once before ClientAuth, once after the ack: the server's AuthClaim
	// (none here) is only final then, see RemotePeer.AuthClaimPending.
	if calls != 2 {
		t.Fatalf("authorizer called %d times", calls)
	}
}

// fakeServer 跑服务端一侧的握手到 ClientAuth 为止：legacyMAC 为真时像旧版服务端那样在
// ServerAuth 里带 AccountMAC；之后回一个声称要令牌的中间 ack（MAC 由 ackMAC 给出），
// 再把客户端随后发来的所有解密明文交给 got。
func fakeServer(t *testing.T, b net.Conn, secret []byte, legacyMAC bool, ackMAC func(tr []byte) []byte, got chan<- []string) {
	defer b.Close()
	var plains []string
	defer func() { got <- plains }()
	srvKey := newKey(t)
	chb, err := readRawFrame(b, maxHandshakeFrame)
	if err != nil {
		return
	}
	var cHello helloWire
	_ = json.Unmarshal(chb, &cHello)
	cpub, _ := ecdh.X25519().NewPublicKey(cHello.Ephemeral)
	eph, _ := ecdh.X25519().GenerateKey(rand.Reader)
	nonce := make([]byte, 32)
	_, _ = rand.Read(nonce)
	sh, _ := json.Marshal(helloWire{Protocol: ProtocolVersion, Ephemeral: eph.PublicKey().Bytes(), Nonce: nonce})
	_ = writeRawFrame(b, sh)
	shared, _ := eph.ECDH(cpub)
	tr := handshakeTranscript(chb, sh)
	c2s, s2c, _ := deriveHandshakeAEADs(shared, tr)
	sa := authPayload{DeviceID: "host", PublicKey: srvKey.Public().(ed25519.PublicKey), Signature: ed25519.Sign(srvKey, signInput("server", tr))}
	if legacyMAC {
		sa.AccountMAC = computeAccountMAC(secret, "server", tr)
	}
	sAuth, _ := json.Marshal(sa)
	_ = writeRawFrame(b, sealHandshake(s2c, 1, sAuth, tr))
	for seq := uint64(1); seq <= 2; seq++ {
		enc, err := readRawFrame(b, maxHandshakeFrame)
		if err != nil {
			return
		}
		p, err := openHandshake(c2s, seq, enc, tr)
		if err != nil {
			return
		}
		plains = append(plains, string(p))
		if seq == 1 {
			ack, _ := json.Marshal(ackWire{OK: true, AccountMAC: ackMAC(tr), ClaimWanted: true})
			_ = writeRawFrame(b, sealHandshake(s2c, 2, ack, tr))
		}
	}
}

// 带令牌的身份声明（ProofClaim）只在服务端证明了账号口令之后才离开客户端：
// 冒充的服务端伪造中间 ack（没有 MAC 或 MAC 不对）时，客户端中止握手、令牌从未发出；
// 旧版服务端在 ServerAuth 里已经证明了口令，令牌照旧随 ClientAuth 发出（兼容）。
func TestFix_ProofClaimOnlyAfterServerAccountProof(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	local := func() LocalPeer {
		return LocalPeer{DeviceID: "lap", PrivateKey: newKey(t), AccountSecret: secret,
			AuthClaim: json.RawMessage(`{"proofToken":""}`), ProofClaim: json.RawMessage(`{"proofToken":"tok-reusable"}`)}
	}
	for _, tc := range []struct {
		name   string
		mac    func(tr []byte) []byte
		legacy bool
		leak   bool
	}{
		{"forged-interim-ack-no-mac", func([]byte) []byte { return nil }, false, false},
		{"forged-interim-ack-wrong-mac", func(tr []byte) []byte { return computeAccountMAC([]byte("guess"), "server", tr) }, false, false},
		{"legacy-server-proved-in-server-auth", func([]byte) []byte { return nil }, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := net.Pipe()
			got := make(chan []string, 1)
			go fakeServer(t, b, secret, tc.legacy, tc.mac, got)
			sc, err := HandshakeClient(a, local(), nil)
			if sc != nil {
				_ = sc.Close()
			}
			_ = a.Close()
			sent := strings.Join(<-got, "\n")
			if !strings.Contains(sent, `"deviceId":"lap"`) {
				t.Fatalf("fake server never read ClientAuth: %q", sent)
			}
			if leaked := strings.Contains(sent, "tok-reusable"); leaked != tc.leak {
				t.Fatalf("token sent=%v, want %v (err=%v): %s", leaked, tc.leak, err, sent)
			}
			if !tc.legacy && err == nil {
				t.Fatal("handshake with a server that failed its account proof succeeded")
			}
		})
	}
}

// 真服务端（同一口令）：客户端先收到并核验服务端的口令证明，再补发带令牌的声明；
// 服务端的授权回调只看到带令牌的那份，并且只调用一次。口令不同则授权回调看不到令牌。
func TestFix_ProofClaimDeliveredToProvenServer(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	for _, tc := range []struct {
		name      string
		srvSecret []byte
		wantTok   bool
	}{
		{"same-secret", secret, true},
		{"other-secret", []byte("fedcba9876543210fedcba9876543210"), false},
		{"no-secret", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := net.Pipe()
			defer a.Close()
			type res struct {
				claims []string
				err    error
			}
			done := make(chan res, 1)
			go func() {
				defer b.Close()
				var claims []string
				sc, err := HandshakeServer(b, LocalPeer{DeviceID: "host", PrivateKey: newKey(t), AccountSecret: tc.srvSecret}, func(p RemotePeer) error {
					claims = append(claims, string(p.AuthClaim))
					if !strings.Contains(string(p.AuthClaim), "tok-reusable") {
						return errors.New("no proof token")
					}
					return nil
				})
				if sc != nil {
					_ = sc.Close()
				}
				done <- res{claims, err}
			}()
			clientCalls := 0
			sc, cerr := HandshakeClient(a, LocalPeer{DeviceID: "lap", PrivateKey: newKey(t), AccountSecret: secret,
				AuthClaim: json.RawMessage(`{"proofToken":""}`), ProofClaim: json.RawMessage(`{"proofToken":"tok-reusable"}`)},
				func(p RemotePeer) error {
					clientCalls++
					if !p.AccountVerified && !p.AccountProofPending {
						return errors.New("server not proven")
					}
					return nil
				})
			if sc != nil {
				_ = sc.Close()
			}
			_ = a.Close()
			r := <-done
			if len(r.claims) != 1 {
				t.Fatalf("server authorizer called %d times: %v", len(r.claims), r.claims)
			}
			gotTok := strings.Contains(r.claims[0], "tok-reusable")
			if gotTok != tc.wantTok {
				t.Fatalf("server saw token=%v, want %v", gotTok, tc.wantTok)
			}
			// Client authorizer: before ClientAuth, after the interim ack's
			// account proof, and after the final ack with the server's claim.
			if tc.wantTok && (cerr != nil || r.err != nil || clientCalls != 3) {
				t.Fatalf("pairing failed: client=%v server=%v clientAuthCalls=%d", cerr, r.err, clientCalls)
			}
			if !tc.wantTok && cerr == nil {
				t.Fatal("client handshake succeeded although the server rejected it")
			}
		})
	}
}
