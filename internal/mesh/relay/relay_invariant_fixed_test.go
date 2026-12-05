package relay

// 已修复的反例测试（原 *_invariant_cex_test.go，带 invariants_cex 标签；修复后转为普通测试）。
// 断言的是不变量本身，见 invariants/alcove-mesh-app.md。

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"testing"
	"time"
)

// CEX-R1：注册不要求证明持有私钥。公钥是公开信息（配对码、account_peers 列表里都有），
// 任何人用“受害者 id + 受害者公钥”注册即可把受害者的控制连接踢下线，
// 之后发给受害者的拨号全部投递给攻击者（E2EE 握手会失败 → 拒绝服务/在线状态劫持）。
// 期望：同一 deviceId 的控制通道只属于持有对应私钥的设备。
func TestCex_RelayPresenceHijackWithPublicKey(t *testing.T) {
	_, addr := startRelay(t)
	victim, ack := dialCtrl(t, addr, ctrlMsg{Type: "register", DeviceID: "victim", PublicKey: "VICTIM-PUBKEY"})
	if !ack.OK {
		t.Fatal(ack)
	}
	attacker, ack2 := dialCtrl(t, addr, ctrlMsg{Type: "register", DeviceID: "victim", PublicKey: "VICTIM-PUBKEY"})
	victimKicked := victim.read(t).Type == "eof"
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = Dial(ctx, addr, "friend", "", "victim")
	}()
	got := attacker.read(t)
	if ack2.OK && victimKicked && got.Type == "incoming" {
		t.Fatalf("impostor without private key took over 'victim' presence: victim control conn closed, dial delivered to attacker (%+v)", got)
	}
}

// CEX-R1b：受害者注册时 pubKey 为空（旧客户端/配置错误）时，不同公钥也能顶替。
func TestCex_RelayEmptyKeyTakeover(t *testing.T) {
	_, addr := startRelay(t)
	_, ack := dialCtrl(t, addr, ctrlMsg{Type: "register", DeviceID: "v"})
	if !ack.OK {
		t.Fatal(ack)
	}
	_, ack2 := dialCtrl(t, addr, ctrlMsg{Type: "register", DeviceID: "v", PublicKey: "attacker"})
	if ack2.OK {
		t.Fatal("different public key took over a device id registered without key")
	}
}

// CEX-R2：list_account 用请求里自带的 accountKey，而不是注册时的 accountKey，
// 任何连上中继的人只要算出 AccountKeyFor(provider, issuer, 公开的用户 ID)，就能枚举
// 该账号所有在线设备（名字、公钥、局域网地址）。注释称 AccountKey 是“隐私保护”的。
// 期望：只能列出与自己注册的 accountKey 相同的设备。
func TestCex_RelayListAnyAccount(t *testing.T) {
	_, addr := startRelay(t)
	_, ack := dialCtrl(t, addr, ctrlMsg{Type: "register", DeviceID: "home-pc", DeviceName: "张三的台式机", PublicKey: "pk",
		Addrs: []string{"192.168.1.23:29443"}, AccountKey: "VICTIM-ACCOUNT-KEY"})
	if !ack.OK {
		t.Fatal(ack)
	}
	snoop, ack2 := dialCtrl(t, addr, ctrlMsg{Type: "register", DeviceID: "snoop", PublicKey: "x"}) // 未绑定任何账号
	if !ack2.OK {
		t.Fatal(ack2)
	}
	if err := writeJSONLine(snoop.c, ctrlMsg{Type: "list_account", AccountKey: "VICTIM-ACCOUNT-KEY"}); err != nil {
		t.Fatal(err)
	}
	resp := snoop.read(t)
	if len(resp.Peers) > 0 {
		t.Fatalf("unbound client enumerated another account's devices: %+v", resp.Peers)
	}
}

// ---------- 修复后的补充回归测试 ----------

// 修复 CEX-R1 后，真正持有私钥的设备（带签名证明）仍能在旧控制连接未断开时重新注册、
// 取回自己的在线身份；过期的证明、换了公钥的证明都不行。
func TestFix_RelayProvenRegistrationReclaimsPresence(t *testing.T) {
	_, addr := startRelay(t)
	pub, priv, _ := ed25519.GenerateKey(nil)
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	reg := func(at time.Time, key ed25519.PrivateKey, pubKey string) ctrlMsg {
		m := ctrlMsg{Type: "register", DeviceID: "dev", PublicKey: pubKey}
		signRegistration(&m, key, at)
		return m
	}
	stale, ack := dialCtrl(t, addr, reg(time.Now(), priv, pubB64))
	if !ack.OK {
		t.Fatal(ack)
	}
	if _, ack := dialCtrl(t, addr, reg(time.Now().Add(-10*time.Minute), priv, pubB64)); ack.OK {
		t.Fatal("expired proof accepted")
	}
	_, other, _ := ed25519.GenerateKey(nil)
	otherPub := base64.StdEncoding.EncodeToString(other.Public().(ed25519.PublicKey))
	if _, ack := dialCtrl(t, addr, reg(time.Now(), other, otherPub)); ack.OK {
		t.Fatal("proof for a different key took over the device id")
	}
	fresh, ack := dialCtrl(t, addr, reg(time.Now(), priv, pubB64))
	if !ack.OK {
		t.Fatalf("owner could not reclaim its presence: %+v", ack)
	}
	if got := stale.read(t); got.Type != "eof" {
		t.Fatalf("stale control connection not replaced: %+v", got)
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = Dial(ctx, addr, "friend", "", "dev")
	}()
	if got := fresh.read(t); got.Type != "incoming" {
		t.Fatalf("dial not delivered to the reclaimed presence: %+v", got)
	}
}

// 修复 CEX-R2 后，绑定了账号的设备仍能列出同账号的其他设备。
func TestFix_RelayListOwnAccount(t *testing.T) {
	_, addr := startRelay(t)
	if _, ack := dialCtrl(t, addr, ctrlMsg{Type: "register", DeviceID: "a", PublicKey: "pa", AccountKey: "K"}); !ack.OK {
		t.Fatal(ack)
	}
	b, ack := dialCtrl(t, addr, ctrlMsg{Type: "register", DeviceID: "b", PublicKey: "pb", AccountKey: "K"})
	if !ack.OK {
		t.Fatal(ack)
	}
	if err := writeJSONLine(b.c, ctrlMsg{Type: "list_account", AccountKey: "K"}); err != nil {
		t.Fatal(err)
	}
	if resp := b.read(t); len(resp.Peers) != 1 || resp.Peers[0].DeviceID != "a" {
		t.Fatalf("own account listing broken: %+v", resp)
	}
}
