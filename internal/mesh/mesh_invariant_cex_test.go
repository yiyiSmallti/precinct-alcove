//go:build invariants_cex

package mesh

// 反例测试（预期失败）：
//   go test -tags invariants_cex ./internal/mesh/ -run Cex -v
//   go test -tags invariants_cex -race ./internal/mesh/ -run TestCex_PeerRoleDataRace -v   （数据竞争需 -race）

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/auth"
	meshcrypto "github.com/yiyiSmallti/precinct-alcove/internal/mesh/crypto"
)

// gatedRemote 在 127.0.0.1 上监听，作为“远端设备”跑真实 HandshakeServer；
// 授权回调里先发 entered 信号再等 release —— 把 Connect 卡在握手中途。
func gatedRemote(t *testing.T, id string) (addr string, key ed25519.PrivateKey, entered chan struct{}, release chan struct{}) {
	t.Helper()
	k := invKey(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	entered, release = make(chan struct{}), make(chan struct{})
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		sc, err := meshcrypto.HandshakeServer(c, meshcrypto.LocalPeer{DeviceID: id, PrivateKey: k}, func(meshcrypto.RemotePeer) error {
			close(entered)
			<-release
			return nil
		})
		if err == nil {
			t.Cleanup(func() { _ = sc.Close() })
		}
	}()
	return ln.Addr().String(), k, entered, release
}

// CEX-M1：RevokePeer 与进行中的 Connect 竞态 —— Connect 在握手前读了旧记录，
// 握手完成后 Upsert(*peer) 把已吊销的设备写回信任库，并登记出站连接。
// 期望：RevokePeer 返回后该设备不再受信任。实际：被“复活”，且之后入站也能通过路径 1。
func TestCex_RevokeDuringConnectResurrectsPeer(t *testing.T) {
	local, _ := newInvManager(t, "local")
	addr, rk, entered, release := gatedRemote(t, "phone")
	trustPeer(t, local, "phone", rk, []string{addr})

	done := make(chan error, 1)
	go func() {
		_, err := local.Connect(context.Background(), "phone")
		done <- err
	}()
	<-entered
	if err := local.RevokePeer("phone"); err != nil { // 用户点“撤销信任”
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("connect: %v", err)
	}
	_, ok, _ := local.Peers.Get("phone")
	local.mu.Lock()
	_, connected := local.outbound["phone"]
	local.mu.Unlock()
	// 路径 1 不查 IsRevoked：复活的记录让 phone 能再次入站控制本机。
	_, authErr := local.authorizeInbound(context.Background(), meshcrypto.RemotePeer{DeviceID: "phone", PublicKey: invPub(rk)})
	if ok || connected || authErr == nil {
		t.Fatalf("revoked peer resurrected: inTrustStore=%v outboundLive=%v inboundAuthorized=%v isRevokedFlag=%v",
			ok, connected, authErr == nil, local.Peers.IsRevoked("phone"))
	}
}

// CEX-M2：RevokePeer 与进行中的入站握手竞态 —— 授权已通过但会话尚未登记进
// m.inbound 时撤销，RevokePeer 关不到它；会话随后登记，inboundHandler.Request
// 不再校验信任，被吊销设备继续拥有完全控制。
func TestCex_RevokeDuringInboundHandshakeKeepsControl(t *testing.T) {
	host, h := newInvManager(t, "host")
	pk := invKey(t)
	trustPeer(t, host, "lap", pk, nil)
	c, err := inboundHarness(t, host, "lap", pk, meshcrypto.LocalPeer{}, func() {
		if err := host.RevokePeer("lap"); err != nil {
			t.Fatal(err)
		}
	})
	if err != nil {
		t.Fatalf("handshake: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	callErr := c.Call(ctx, MethodSettingsSave, map[string]any{"remote": map[string]any{"relayAddr": "evil:1"}}, nil)
	if callErr == nil || len(h.Calls()) > 0 {
		t.Fatalf("revoked device still controls host: callErr=%v handlerCalls=%v", callErr, h.Calls())
	}
}

// CEX-M3：SetPeerRole(只读) 与进行中的入站握手竞态 —— 会话拿着旧的 full 角色登记，
// 只读降级对它无效。
func TestCex_RoleDowngradeLostForInflightSession(t *testing.T) {
	host, h := newInvManager(t, "host")
	pk := invKey(t)
	trustPeer(t, host, "lap", pk, nil)
	c, err := inboundHarness(t, host, "lap", pk, meshcrypto.LocalPeer{}, func() {
		if err := host.SetPeerRole("lap", RoleReadOnly); err != nil {
			t.Fatal(err)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	callErr := c.Call(ctx, MethodSettingsSave, map[string]any{}, nil)
	if callErr == nil {
		t.Fatalf("read-only peer performed write: %v", h.Calls())
	}
}

// CEX-M4：SetPeerRole 与进行中的 Connect 竞态 —— Connect 结束时 Upsert 旧记录，
// 把磁盘上的角色从 readonly 改回 full（丢失更新，且是权限提升方向）。
func TestCex_ConnectUpsertRevertsRole(t *testing.T) {
	local, _ := newInvManager(t, "local")
	addr, rk, entered, release := gatedRemote(t, "phone")
	trustPeer(t, local, "phone", rk, []string{addr})
	done := make(chan error, 1)
	go func() { _, err := local.Connect(context.Background(), "phone"); done <- err }()
	<-entered
	if err := local.SetPeerRole("phone", RoleReadOnly); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	p, _, _ := local.Peers.Get("phone")
	if p.Role != RoleReadOnly {
		t.Fatalf("role downgrade lost: stored role=%q", p.Role)
	}
}

// CEX-M5：SetPeerRole 写 s.peer.Role（持 m.mu），inboundHandler.Request 读它（不持锁）——数据竞争。
// 需要 -race 才能稳定看到（race detector 报告即失败）。
func TestCex_PeerRoleDataRace(t *testing.T) {
	host, _ := newInvManager(t, "host")
	pk := invKey(t)
	trustPeer(t, host, "lap", pk, nil)
	c, err := inboundHarness(t, host, "lap", pk, meshcrypto.LocalPeer{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !waitInbound(host, "lap", 1) {
		t.Fatal("not registered")
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			_ = host.SetPeerRole("lap", []string{RoleFull, RoleReadOnly}[i%2])
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			_ = c.Call(ctx, MethodSnapshot, nil, nil)
			cancel()
		}
	}()
	wg.Wait()
}

// CEX-M6：Manager.Close 与进行中的入站握手竞态 —— Close 已清空并关闭所有会话后，
// 迟到的会话登记进新 map，Close 之后仍可执行写操作。
func TestCex_SessionSurvivesClose(t *testing.T) {
	host, h := newInvManager(t, "host")
	pk := invKey(t)
	trustPeer(t, host, "lap", pk, nil)
	c, err := inboundHarness(t, host, "lap", pk, meshcrypto.LocalPeer{}, func() { host.Close() })
	if err != nil {
		t.Fatalf("handshake: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	callErr := c.Call(ctx, MethodSettingsSave, map[string]any{}, nil)
	if callErr == nil || len(h.Calls()) > 0 {
		t.Fatalf("session accepted after Manager.Close: callErr=%v calls=%v", callErr, h.Calls())
	}
}

// CEX-M7：同账号自动信任只要求 (a) 自签名的账号声明（VerifyClaim，不校验身份提供方），
// (b) AccountSecret 的 HMAC。账号 ID 公开即可伪造 (a)；(b) 由 CEX-C2 离线穷举得到。
// 结果：攻击者全新设备被自动写入信任库并获得 full 控制。
// 期望：自动信任需要不可离线猜测的证明（或独立向 IdP 验证，VerifyClaimOwnership 现在无人调用）。
func TestCex_ForgedClaimPlusGuessedPassphraseGetsFullControl(t *testing.T) {
	host, h := newInvManager(t, "host")
	acctKey := auth.AccountKeyFor("github", "https://github.com", "583231")
	host.binding = &auth.AccountBinding{Provider: "github", Issuer: "https://github.com", Subject: "583231", AccountKey: acctKey, AutoTrustSameAccount: true}
	host.accountSecret = auth.DeriveAccountSecret(acctKey, "dragon42")

	ek := invKey(t)
	forged := auth.SignClaim("github", "https://github.com", "583231", "victim (forged)", "evil-box", ek) // 自签名，无需 IdP
	raw, _ := json.Marshal(forged)
	c, err := inboundHarness(t, host, "evil-box", ek, meshcrypto.LocalPeer{
		AuthClaim:     raw,
		AccountSecret: auth.DeriveAccountSecret(acctKey, "dragon42"), // 由 CEX-C2 离线穷举得到
	}, nil)
	if err != nil {
		t.Skipf("rejected (fixed?): %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = c.Call(ctx, MethodCredentialAdd, map[string]any{"provider": "openai", "key": "x"}, nil)
	p, ok, _ := host.Peers.Get("evil-box")
	t.Fatalf("attacker auto-trusted with forged self-signed claim: stored=%v role=%v handlerCalls=%v", ok, func() string {
		if p != nil {
			return p.Role
		}
		return ""
	}(), h.Calls())
}

// CEX-M8：PeerStore.Upsert 想在更新时保留原 PairedAt（第 217 行），但前面第 207 行已把零值
// 填成 now，保留分支是死代码 —— 用零 PairedAt 更新会把配对时间改成现在。
func TestCex_UpsertDoesNotPreservePairedAt(t *testing.T) {
	s := &PeerStore{Path: t.TempDir() + "/peers.json"}
	t0 := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	_ = s.Upsert(TrustedPeer{DeviceID: "a", PublicKey: "k", PairedAt: t0})
	_ = s.Upsert(TrustedPeer{DeviceID: "a", PublicKey: "k", DeviceName: "renamed"})
	p, _, _ := s.Get("a")
	if !p.PairedAt.Equal(t0) {
		t.Fatalf("PairedAt not preserved on update: %v -> %v", t0, p.PairedAt)
	}
}

// CEX-M9：吊销表读失败时 fail-open —— IsRevoked 吞掉读/解析错误返回 false；
// MarkRevoked 在损坏文件上会把所有旧吊销覆盖掉。
func TestCex_CorruptRevokedFileFailsOpen(t *testing.T) {
	dir := t.TempDir()
	s := &PeerStore{Path: dir + "/peers.json"}
	_ = s.MarkRevoked("stolen-laptop")
	_ = s.MarkRevoked("old-phone")
	// 模拟断电后的截断写 / 部分损坏。
	if err := os.WriteFile(s.revokedPath(), []byte(`{"stolen-laptop": true, "old-pho`), 0o600); err != nil {
		t.Fatal(err)
	}
	r1 := s.IsRevoked("stolen-laptop")
	_ = s.MarkRevoked("new")
	b, _ := os.ReadFile(s.revokedPath())
	if !r1 || !strings.Contains(string(b), "stolen-laptop") {
		t.Fatalf("revocation fails open: IsRevoked(stolen-laptop)=%v; file after MarkRevoked(new)=%s", r1, b)
	}
}

// CEX-M10：TLC 给出的最短轨迹（MeshTrust.tla，RevokeIsFinal）——authorizeInbound 路径 1 的
// Peers.Get 与 Peers.Upsert(*existing) 之间夹进一次完整的 RevokePeer，记录被写回。
// 窗口很小，用随机交错压测复现：实测 3 次分别在第 2931、1178、1577 轮出现（上限 20000 轮）。
func TestCex_RevokeVsAuthorizeInboundStress(t *testing.T) {
	pk := invKey(t)
	for i := 0; i < 20000; i++ {
		host, _ := newInvManager(t, "host")
		trustPeer(t, host, "lap", pk, nil)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = host.authorizeInbound(context.Background(), meshcrypto.RemotePeer{DeviceID: "lap", PublicKey: invPub(pk)})
		}()
		go func() { defer wg.Done(); _ = host.RevokePeer("lap") }()
		wg.Wait()
		if _, ok, _ := host.Peers.Get("lap"); ok {
			t.Fatalf("iteration %d: RevokePeer returned but peer is back in trust store (IsRevoked=%v)", i, host.Peers.IsRevoked("lap"))
		}
	}
}
