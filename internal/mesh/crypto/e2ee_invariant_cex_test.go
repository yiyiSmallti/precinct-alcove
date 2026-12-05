//go:build invariants_cex

package crypto

// 反例测试（预期失败）：go test -tags invariants_cex ./internal/mesh/crypto/ -run Cex -v

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net"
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
	raw := &failOnceRaw{failAt: 2, k: 20} // 第 1 次 Write=头，第 2 次=体（只写出 20 字节后报错）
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
