//go:build invariants_cex

package relay

// 反例测试（预期失败）：go test -tags invariants_cex ./internal/mesh/relay/ -run Cex -v

import (
	"context"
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
