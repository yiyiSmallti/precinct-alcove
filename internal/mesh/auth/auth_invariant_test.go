package auth

// 隐式不变量测试（alcove-mesh-app 区域，见 invariants/alcove-mesh-app.md）。

import (
	"crypto/ed25519"
	"crypto/rand"
	"path/filepath"
	"strings"
	"testing"
	"testing/quick"
	"time"
)

func key(t testing.TB) ed25519.PrivateKey {
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// INV-A1：SignClaim 产出的声明总能通过 VerifyClaim（生成方 ⇒ 消费方），
// 包括 issuer 带尾部 '/' 的情况（SignClaim 去掉了 '/'，AccountKeyFor 也去掉）。
func TestInv_SignVerifyClaimRoundtrip(t *testing.T) {
	k := key(t)
	f := func(provider, issuer, subject, display, dev string) bool {
		if provider == "" || subject == "" {
			return true
		}
		c := SignClaim(provider, issuer, subject, display, dev, k)
		return VerifyClaim(c, dev, k.Public().(ed25519.PublicKey)) == nil
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 3000}); err != nil {
		t.Fatal(err)
	}
	for _, iss := range []string{"https://github.com/", "https://github.com//", " https://x ", "https://x/ "} {
		c := SignClaim("github", iss, "1", "", "d", k)
		if err := VerifyClaim(c, "d", k.Public().(ed25519.PublicKey)); err != nil {
			t.Errorf("issuer %q: %v", iss, err)
		}
	}
}

// INV-A2：任一被签名字段被改动（或换设备/换钥）都验证失败。
func TestInv_ClaimTamperRejected(t *testing.T) {
	k := key(t)
	pub := k.Public().(ed25519.PublicKey)
	base := SignClaim("github", "https://github.com", "583231", "alice", "dev-1", k)
	mut := []func(c *SignedAccountClaim){
		func(c *SignedAccountClaim) {
			c.Subject = "583232"
			c.AccountKey = AccountKeyFor(c.Provider, c.Issuer, c.Subject)
		},
		func(c *SignedAccountClaim) {
			c.Provider = "google"
			c.AccountKey = AccountKeyFor(c.Provider, c.Issuer, c.Subject)
		},
		func(c *SignedAccountClaim) {
			c.Issuer = "https://evil"
			c.AccountKey = AccountKeyFor(c.Provider, c.Issuer, c.Subject)
		},
		func(c *SignedAccountClaim) { c.DeviceID = "dev-2" },
		func(c *SignedAccountClaim) { c.IssuedAt = c.IssuedAt.Add(time.Second) },
		func(c *SignedAccountClaim) { c.AccountKey = strings.Repeat("0", 64) },
		func(c *SignedAccountClaim) { c.Signature = c.Signature[:len(c.Signature)-4] + "AAAA" },
	}
	for i, m := range mut {
		c := base
		m(&c)
		devID := "dev-1"
		if i == 3 {
			devID = "dev-2" // 声明内 deviceId 改了，按改后的期望 id 验证，签名仍应失败
		}
		if VerifyClaim(c, devID, pub) == nil {
			t.Errorf("mutation %d accepted", i)
		}
	}
	if VerifyClaim(base, "dev-1", key(t).Public().(ed25519.PublicKey)) == nil {
		t.Error("other key accepted")
	}
	if VerifyClaim(base, "dev-x", pub) == nil {
		t.Error("other device id accepted")
	}
}

// INV-A3：AccountKeyFor 对 provider 大小写/空白、issuer 尾部 '/' 规范化后一致。
func TestInv_AccountKeyNormalization(t *testing.T) {
	a := AccountKeyFor("github", "https://github.com", "1")
	for _, v := range [][3]string{{"GitHub", "https://github.com/", "1"}, {" github ", " https://github.com// ", " 1 "}} {
		if AccountKeyFor(v[0], v[1], v[2]) != a {
			t.Errorf("%q not normalized", v)
		}
	}
	if AccountKeyFor("github", "https://github.com", "2") == a {
		t.Error("different subject same key")
	}
}

// INV-A4：DeriveAccountSecret 空口令 ⇒ nil（禁止无口令自动信任）；否则 32 字节且确定。
func TestInv_DeriveAccountSecret(t *testing.T) {
	f := func(k, p string) bool {
		s := DeriveAccountSecret(k, p)
		if k == "" || strings.TrimSpace(p) == "" {
			return s == nil
		}
		return len(s) == 32 && string(s) == string(DeriveAccountSecret(k, p))
	}
	if err := quick.Check(f, nil); err != nil {
		t.Fatal(err)
	}
	if DeriveAccountSecret("k", "   ") != nil {
		t.Fatal("whitespace passphrase produced a secret")
	}
}

// INV-A5：SaveBinding 永不把 ProofToken 写盘；LoadBinding(Save(nil)) = nil。
func TestInv_BindingNeverPersistsProofToken(t *testing.T) {
	p := filepath.Join(t.TempDir(), "auth.json")
	b := &AccountBinding{Provider: "github", AccountKey: "k", Claim: SignedAccountClaim{ProofToken: "gho_SECRET"}}
	if err := SaveBinding(p, b); err != nil {
		t.Fatal(err)
	}
	if b.Claim.ProofToken != "gho_SECRET" {
		t.Fatal("SaveBinding mutated caller's binding")
	}
	got, err := LoadBinding(p)
	if err != nil || got == nil || got.Claim.ProofToken != "" {
		t.Fatalf("got %+v err %v", got, err)
	}
	_ = SaveBinding(p, nil)
	if got, err := LoadBinding(p); err != nil || got != nil {
		t.Fatalf("unbind left %+v %v", got, err)
	}
}
