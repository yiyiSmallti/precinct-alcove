package sig

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/quick"
)

func keypair(seed byte) (ed25519.PublicKey, ed25519.PrivateKey) {
	s := make([]byte, 32)
	s[0] = seed
	k := ed25519.NewKeyFromSeed(s)
	return k.Public().(ed25519.PublicKey), k
}

// INV-SIG-1（属性测试）：对任意内容的包，受信任密钥的签名通过并返回该密钥下标；
// 改动包的任意一个字节、翻转签名的任意一位、截断签名、换成其他包的签名、
// 换成不受信任密钥的签名，结果都是失败（下标 -1）。
func TestInvSignatureCannotBeBypassed(t *testing.T) {
	pub1, priv1 := keypair(1)
	pub2, priv2 := keypair(2)
	_ = pub2
	short := ed25519.PublicKey(pub1[:31])
	keys := []ed25519.PublicKey{short, nil, pub1}
	dir := t.TempDir()
	f := func(content []byte, pos uint32, bit uint8, seed int64) bool {
		r := rand.New(rand.NewSource(seed))
		tgz := filepath.Join(dir, "p.tgz")
		os.WriteFile(tgz, content, 0o644)
		good, err := Sign(tgz, priv1)
		if err != nil {
			return false
		}
		d, _ := Digest(tgz)
		if i, err := VerifyDigest(d, []byte("  \n"+good+"\t "), "s", keys); err != nil || i != 2 {
			t.Logf("good signature: %d %v", i, err)
			return false
		}
		fail := func(digest []byte, raw string) bool {
			i, err := VerifyDigest(digest, []byte(raw), "s", keys)
			return err != nil && i == -1
		}
		// 1. 改动包的一个字节
		if len(content) > 0 {
			c2 := append([]byte(nil), content...)
			c2[int(pos)%len(c2)] ^= byte(1 + r.Intn(255))
			os.WriteFile(tgz, c2, 0o644)
			d2, _ := Digest(tgz)
			if !fail(d2, good) {
				t.Log("tampered package accepted")
				return false
			}
		}
		// 2. 签名翻转一位
		raw, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(good))
		raw[int(pos)%len(raw)] ^= 1 << (bit % 8)
		if !fail(d, base64.StdEncoding.EncodeToString(raw)) {
			t.Log("bit-flipped signature accepted")
			return false
		}
		// 3. 截断、空、非 base64
		for _, bad := range []string{"", good[:len(good)/2], "!!!", base64.StdEncoding.EncodeToString(make([]byte, 64))} {
			if !fail(d, bad) {
				t.Logf("signature %q accepted", bad)
				return false
			}
		}
		// 4. 不受信任密钥
		other := base64.StdEncoding.EncodeToString(ed25519.Sign(priv2, d))
		if !fail(d, other) {
			t.Log("untrusted key accepted")
			return false
		}
		// 5. 另一个包的签名
		d3 := append([]byte(nil), d...)
		d3[0] ^= 0xff
		if !fail(d3, good) {
			t.Log("signature of another digest accepted")
			return false
		}
		return true
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 500}); err != nil {
		t.Fatal(err)
	}
	if i, err := Verify(filepath.Join(dir, "p.tgz"), filepath.Join(dir, "missing.sig"), keys); !errors.Is(err, ErrUnsigned) || i != -1 {
		t.Fatalf("missing .sig: %d %v", i, err)
	}
	if i, err := VerifyDigest(make([]byte, 32), []byte(base64.StdEncoding.EncodeToString(make([]byte, 64))), "s", nil); err == nil || i != -1 {
		t.Fatal("no keys yet verified")
	}
}
