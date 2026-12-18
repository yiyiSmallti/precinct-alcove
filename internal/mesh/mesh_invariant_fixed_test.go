package mesh

// 已修复的反例测试（原 *_invariant_cex_test.go，带 invariants_cex 标签；修复后转为普通测试）。
// 断言的是不变量本身，见 invariants/alcove-mesh-app.md。

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/auth"
	meshcrypto "github.com/yiyiSmallti/precinct-alcove/internal/mesh/crypto"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/relay"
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
		if !strings.Contains(err.Error(), "account claim not verified") {
			t.Fatalf("refused, but not for the forged claim: %v", err)
		}
		if _, ok, _ := host.Peers.Get("evil-box"); ok || len(h.Calls()) > 0 {
			t.Fatalf("refused, yet trusted=%v calls=%v", ok, h.Calls())
		}
		return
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

// ---------- 修复后的补充回归测试 ----------

// 修复 CEX-M7/CEX-C2 之后，同账号配对仍然可用：发起方在握手里出示身份提供方令牌，
// 响应方用 VerifyClaimOwnership 向 IdP 独立核验；口令 MAC 由响应方在确认发起方之后才发出。
// 令牌错误/属于别的账号/缺失、或口令不同，都不能获得信任。
func TestFix_SameAccountPairingVerifiedWithIdP(t *testing.T) {
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/user" {
			http.NotFound(w, r)
			return
		}
		switch r.Header.Get("Authorization") {
		case "Bearer tok-host", "Bearer tok-lap":
			_, _ = w.Write([]byte(`{"id":583231,"login":"u"}`))
		case "Bearer tok-other":
			_, _ = w.Write([]byte(`{"id":999,"login":"x"}`))
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer idp.Close()
	bind := func(m *Manager, tok, pass string) {
		key := auth.AccountKeyFor("github", idp.URL, "583231")
		m.binding = &auth.AccountBinding{Provider: "github", Issuer: idp.URL, Subject: "583231", Display: "u",
			AccountKey: key, AutoTrustSameAccount: true,
			Claim: auth.SignClaim("github", idp.URL, "583231", "u", m.Identity.ID, m.PrivateKey)}
		m.accountSecret = auth.DeriveAccountSecret(key, pass)
		m.accountProof = accountProof{Token: tok}
	}
	for _, tc := range []struct {
		name, tok, pass string
		ok              bool
	}{
		{"valid", "tok-lap", "dragon42", true},
		{"other-account-token", "tok-other", "dragon42", false},
		{"bad-token", "tok-bad", "dragon42", false},
		{"no-token", "", "dragon42", false},
		{"wrong-passphrase", "tok-lap", "dragon43", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host, _ := newInvManager(t, "host")
			host.listenAddr = "127.0.0.1:0"
			bind(host, "tok-host", "dragon42")
			if err := host.Start(context.Background()); err != nil {
				t.Fatal(err)
			}
			defer host.Close()
			lap, _ := newInvManager(t, "lap")
			bind(lap, tc.tok, tc.pass)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			rc, err := lap.PairAccountPeer(ctx, relay.PeerPresence{
				DeviceID:  "host",
				PublicKey: base64.StdEncoding.EncodeToString(invPub(host.PrivateKey)),
				Addrs:     host.DirectAddrs(),
			})
			_, hostTrustsLap, _ := host.Peers.Get("lap")
			_, lapTrustsHost, _ := lap.Peers.Get("host")
			if tc.ok {
				if err != nil {
					t.Fatalf("same-account pairing failed: %v", err)
				}
				defer rc.Close()
				if !hostTrustsLap || !lapTrustsHost {
					t.Fatalf("trust not recorded: host->lap=%v lap->host=%v", hostTrustsLap, lapTrustsHost)
				}
				return
			}
			if err == nil || hostTrustsLap || lapTrustsHost {
				t.Fatalf("pairing must fail: err=%v host->lap=%v lap->host=%v", err, hostTrustsLap, lapTrustsHost)
			}
		})
	}
}

// 修复 CEX-M7 时新增的令牌只在显式同账号配对的发起方出示：服务端（ServerAuth 发给任何
// 未认证客户端）和普通连接都不带令牌。
func TestFix_ProofTokenOnlyOnExplicitAccountPairing(t *testing.T) {
	m, _ := newInvManager(t, "dev")
	m.binding = &auth.AccountBinding{Provider: "github", Issuer: "https://github.com", Subject: "1",
		Claim: auth.SignClaim("github", "https://github.com", "1", "", "dev", m.PrivateKey)}
	m.accountProof = accountProof{Token: "tok-secret", ClientID: "corp"}
	for _, withProof := range []bool{false, true} {
		raw, proofRaw, _ := m.handshakeAuthInfo(withProof)
		var c auth.SignedAccountClaim
		if err := json.Unmarshal(raw, &c); err != nil {
			t.Fatal(err)
		}
		if c.ProofToken != "" {
			t.Fatalf("withProof=%v: plain claim carries the token", withProof)
		}
		if !withProof {
			if proofRaw != nil {
				t.Fatal("proof claim returned for an ordinary connection")
			}
			continue
		}
		var pc auth.SignedAccountClaim
		if err := json.Unmarshal(proofRaw, &pc); err != nil || pc.ProofToken != "tok-secret" {
			t.Fatalf("proof claim missing the token: %s", proofRaw)
		}
	}
}

// 连接在被吊销期间完成握手时，Connect 不登记出站连接，返回的连接已关闭。
func TestFix_ConnectAfterRevokeNotRegistered(t *testing.T) {
	local, _ := newInvManager(t, "local")
	addr, rk, entered, release := gatedRemote(t, "phone")
	trustPeer(t, local, "phone", rk, []string{addr})
	done := make(chan *RemoteClient, 1)
	go func() {
		rc, _ := local.Connect(context.Background(), "phone")
		done <- rc
	}()
	<-entered
	if err := local.RevokePeer("phone"); err != nil {
		t.Fatal(err)
	}
	close(release)
	if rc := <-done; rc != nil {
		select {
		case <-rc.Done():
		case <-time.After(2 * time.Second):
			t.Fatal("connection to a device revoked during the handshake is still open")
		}
	}
	if st, _ := local.PeerStatuses(); len(st) != 0 {
		t.Fatalf("revoked peer listed: %+v", st)
	}
}

// 同账号配对时，冒充的设备（在中继上用同一个公开的账号摘要登记自己的公钥）拿不到发起方的
// 身份提供方令牌：令牌只在对方先证明了账号口令之后才发出。没有口令或猜错口令的冒充者，
// 在握手里看到的身份声明都不带令牌，配对失败。
func TestFix_ImpersonatingDeviceGetsNoProofToken(t *testing.T) {
	key := auth.AccountKeyFor("github", "https://github.com", "583231")
	for _, tc := range []struct{ name, pass string }{
		{"no-passphrase", ""},
		{"wrong-passphrase", "dragon43"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			evilKey := invKey(t)
			evil := meshcrypto.LocalPeer{DeviceID: "host", PrivateKey: evilKey,
				AuthClaim: mustJSON(t, auth.SignClaim("github", "https://github.com", "583231", "u", "host", evilKey))}
			if tc.pass != "" {
				evil.AccountSecret = auth.DeriveAccountSecret(key, tc.pass)
			}
			var mu sync.Mutex
			var seen []string
			go func() {
				for {
					c, err := ln.Accept()
					if err != nil {
						return
					}
					go func() {
						defer c.Close()
						_, _ = meshcrypto.HandshakeServer(c, evil, func(p meshcrypto.RemotePeer) error {
							mu.Lock()
							seen = append(seen, string(p.AuthClaim))
							mu.Unlock()
							return nil // 冒充者什么都接受，只想拿令牌
						})
					}()
				}
			}()

			lap, _ := newInvManager(t, "lap")
			lap.binding = &auth.AccountBinding{Provider: "github", Issuer: "https://github.com", Subject: "583231", Display: "u",
				AccountKey: key, AutoTrustSameAccount: true,
				Claim: auth.SignClaim("github", "https://github.com", "583231", "u", "lap", lap.PrivateKey)}
			lap.accountSecret = auth.DeriveAccountSecret(key, "dragon42")
			lap.accountProof = accountProof{Token: "tok-lap-reusable", ClientID: "corp"}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			rc, err := lap.PairAccountPeer(ctx, relay.PeerPresence{
				DeviceID:  "host",
				PublicKey: base64.StdEncoding.EncodeToString(invPub(evilKey)),
				Addrs:     []string{ln.Addr().String()},
			})
			if err == nil {
				_ = rc.Close()
				t.Fatal("pairing with an impersonating device succeeded")
			}
			if _, trusted, _ := lap.Peers.Get("host"); trusted {
				t.Fatal("impersonating device was recorded as trusted")
			}
			mu.Lock()
			defer mu.Unlock()
			if len(seen) == 0 {
				t.Fatal("impersonator never saw the client's auth payload; test is not exercising the handshake")
			}
			for _, c := range seen {
				if strings.Contains(c, "tok-lap-reusable") {
					t.Fatalf("impersonating device received the reusable IdP token: %s", c)
				}
			}
		})
	}
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
