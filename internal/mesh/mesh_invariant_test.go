package mesh

// 隐式不变量测试（alcove-mesh-app 区域，见 invariants/alcove-mesh-app.md）。
// 只新增测试，不改源码。反例见 mesh_invariant_cex_test.go（-tags invariants_cex）。

import (
	"context"
	"crypto/ed25519"
	crand "crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/quick"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/identity"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	meshcrypto "github.com/yiyiSmallti/precinct-alcove/internal/mesh/crypto"
)

// ---------- 测试夹具 ----------

func invKey(t testing.TB) ed25519.PrivateKey {
	t.Helper()
	_, k, err := ed25519.GenerateKey(crand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func invPub(k ed25519.PrivateKey) ed25519.PublicKey { return k.Public().(ed25519.PublicKey) }

type recHandler struct {
	mu    sync.Mutex
	calls []string // "peer:role:method"
}

func (h *recHandler) HandleRemoteRequest(_ context.Context, p TrustedPeer, method string, _ json.RawMessage) (any, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls = append(h.calls, p.DeviceID+":"+p.Role+":"+method)
	return map[string]bool{"ok": true}, nil
}

func (h *recHandler) Calls() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.calls...)
}

func newInvManager(t testing.TB, id string) (*Manager, *recHandler) {
	t.Helper()
	dir := t.TempDir()
	m, err := NewManager(Config{
		Identity:     &identity.Identity{ID: id, Device: id + "-dev"},
		PrivateKey:   invKey(t),
		PeersPath:    filepath.Join(dir, "peers.json"),
		AuthPath:     filepath.Join(dir, "auth.json"),
		AllowControl: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	h := &recHandler{}
	m.Handler = h
	return m, h
}

func trustPeer(t testing.TB, m *Manager, id string, k ed25519.PrivateKey, addrs []string) {
	t.Helper()
	p := makeTrustedPeer(invPub(m.PrivateKey), id, id+"-dev", invPub(k), addrs, "", "pairing-code", "")
	if err := m.Peers.Upsert(p); err != nil {
		t.Fatal(err)
	}
}

// gatedServerConn 在 handleInbound 写第 5 次（= 服务端 ack 帧头）时发信号：
// 此刻 authorizeInbound 已经通过，会话还没登记进 m.inbound。
type gatedServerConn struct {
	net.Conn
	writes  atomic.Int32
	atAck   chan struct{}
	ackOnce sync.Once
}

func (c *gatedServerConn) Write(p []byte) (int, error) {
	if c.writes.Add(1) == 5 {
		c.ackOnce.Do(func() { close(c.atAck) })
	}
	return c.Conn.Write(p)
}

// gatedClientConn 在第 5 次 Read（= 读 ack 帧头）前阻塞，直到 release 关闭。
type gatedClientConn struct {
	net.Conn
	reads   atomic.Int32
	release chan struct{}
}

func (c *gatedClientConn) Read(p []byte) (int, error) {
	if c.reads.Add(1) == 5 {
		<-c.release
	}
	return c.Conn.Read(p)
}

// inboundHarness 让 peer（私钥 pk、id pid）向 host 发起入站连接，
// 并在“授权已通过、会话未登记”的窗口里执行 during()。返回已建立的 RPC 客户端。
func inboundHarness(t testing.TB, host *Manager, pid string, pk ed25519.PrivateKey, lp meshcrypto.LocalPeer, during func()) (*jsonrpc.Conn, error) {
	t.Helper()
	a, b := net.Pipe()
	srv := &gatedServerConn{Conn: b, atAck: make(chan struct{})}
	cli := &gatedClientConn{Conn: a, release: make(chan struct{})}
	go host.handleInbound(context.Background(), srv, TransportDirect)
	lp.DeviceID, lp.PrivateKey = pid, pk
	type res struct {
		sc  *meshcrypto.SecureConn
		err error
	}
	rc := make(chan res, 1)
	go func() {
		sc, err := meshcrypto.HandshakeClient(cli, lp, nil)
		rc <- res{sc, err}
	}()
	if during != nil {
		select {
		case <-srv.atAck:
			during()
		case r := <-rc:
			close(cli.release)
			return nil, r.err
		case <-time.After(5 * time.Second):
			t.Fatal("handshake never reached ack")
		}
	}
	close(cli.release)
	r := <-rc
	if r.err != nil {
		return nil, r.err
	}
	conn := jsonrpc.New(r.sc, r.sc, nil)
	go conn.Serve(context.Background())
	t.Cleanup(func() { _ = r.sc.Close() })
	return conn, nil
}

func waitInbound(m *Manager, id string, want int) bool {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		n := len(m.inbound[id])
		m.mu.Unlock()
		if n == want {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}

// ---------- INV-M1：配对码编解码往返；畸形输入不 panic ----------

func TestInv_InviteRoundtrip(t *testing.T) {
	f := func(id, name, tok, relay string, addrs []string, secs int32) bool {
		if id == "" || tok == "" {
			return true
		}
		exp := time.Now().Add(time.Hour + time.Duration(secs%1000)*time.Second).UTC().Round(time.Second)
		pub := base64.StdEncoding.EncodeToString(make([]byte, 32))
		in := PairingInvite{DeviceID: id, DeviceName: name, PublicKey: pub, Token: tok, Addrs: addrs, RelayAddr: relay, ExpiresAt: exp}
		code, err := EncodeInvite(in)
		if err != nil {
			return false
		}
		// 码只含 base64url 字符 + 前缀，便于复制粘贴；首尾空白被容忍。
		if strings.ContainsAny(strings.TrimPrefix(code, pairPrefix), " \n\t+/=") {
			return false
		}
		out, err := DecodeInvite("  " + code + "\n")
		if err != nil {
			return false
		}
		in.Version = 1
		if len(in.Addrs) == 0 {
			in.Addrs = nil
		}
		if len(out.Addrs) == 0 {
			out.Addrs = nil
		}
		// 字符串经 JSON 往返：非法 UTF-8 会被替换成 U+FFFD，比较时按 JSON 规范化。
		norm := func(s string) string { b, _ := json.Marshal(s); var r string; _ = json.Unmarshal(b, &r); return r }
		in.DeviceID, in.DeviceName, in.Token, in.RelayAddr = norm(in.DeviceID), norm(in.DeviceName), norm(in.Token), norm(in.RelayAddr)
		for i := range in.Addrs {
			in.Addrs[i] = norm(in.Addrs[i])
		}
		return out.ExpiresAt.Equal(in.ExpiresAt) && func() bool { out.ExpiresAt = in.ExpiresAt; return reflect.DeepEqual(in, out) }()
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 2000}); err != nil {
		t.Fatal(err)
	}
}

func TestInv_InviteExpiredRejected(t *testing.T) {
	code, _ := EncodeInvite(PairingInvite{DeviceID: "x", PublicKey: "p", Token: "t", ExpiresAt: time.Now().Add(-time.Second)})
	if _, err := DecodeInvite(code); err == nil {
		t.Fatal("expired invite accepted")
	}
}

func FuzzDecodeInvite(f *testing.F) {
	good, _ := EncodeInvite(PairingInvite{DeviceID: "d", PublicKey: "p", Token: "t"})
	f.Add(good)
	f.Add(pairPrefix)
	f.Add(pairPrefix + "e30")
	f.Fuzz(func(t *testing.T, s string) {
		inv, err := DecodeInvite(s)
		if err != nil {
			return
		}
		// 消费方（PairWithCode）依赖的必填字段在成功时一定非空。
		if inv.Version != 1 || inv.DeviceID == "" || inv.PublicKey == "" || inv.Token == "" {
			t.Fatalf("decoded invite missing required fields: %+v", inv)
		}
		if !inv.ExpiresAt.IsZero() && time.Now().After(inv.ExpiresAt) {
			t.Fatal("expired invite accepted")
		}
	})
}

// ---------- INV-M2：只读白名单 ----------

// 已知写方法全部被拒；只有两个读方法放行；大小写/前后缀/Unicode 变体不放行。
func TestInv_ReadOnlyWhitelistExact(t *testing.T) {
	write := []string{MethodWorkspaceCreate, MethodWorkspaceRemove, MethodWorkspaceRename, MethodTaskSend, MethodTaskCancel,
		MethodApprovalAnswer, MethodQuestionAnswer, MethodTaskAskAnswer, MethodRuntimeStop, MethodRuntimePin, MethodSettingsSave,
		MethodCredentialAdd, MethodCredentialRemove, MethodCredentialDefault, MethodCredentialSetModel, MethodSoulSave,
		MethodPluginRestart, MethodPluginUninstall}
	for _, m := range write {
		if IsReadOnlyMethod(m) {
			t.Errorf("write method %s allowed for read-only", m)
		}
	}
	for _, m := range []string{MethodSnapshot, MethodTranscriptGet} {
		if !IsReadOnlyMethod(m) {
			t.Errorf("read method %s refused", m)
		}
		for _, v := range []string{strings.ToUpper(m), " " + m, m + " ", m + "\x00", m + ".x", "x." + m, strings.Replace(m, ".", "․", 1)} {
			if IsReadOnlyMethod(v) {
				t.Errorf("variant %q allowed", v)
			}
		}
	}
	// 随机字符串：放行 ⇔ 恰为两个读方法之一。
	f := func(s string) bool { return IsReadOnlyMethod(s) == (s == MethodSnapshot || s == MethodTranscriptGet) }
	if err := quick.Check(f, &quick.Config{MaxCount: 10000}); err != nil {
		t.Fatal(err)
	}
}

// 只读对端在真实 RPC 通道上调用写方法被拒，读方法放行。
func TestInv_ReadOnlyPeerCannotWrite(t *testing.T) {
	host, h := newInvManager(t, "host")
	pk := invKey(t)
	trustPeer(t, host, "ro", pk, nil)
	if err := host.Peers.SetRole("ro", RoleReadOnly); err != nil {
		t.Fatal(err)
	}
	c, err := inboundHarness(t, host, "ro", pk, meshcrypto.LocalPeer{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := c.Call(ctx, MethodSnapshot, nil, nil); err != nil {
		t.Fatalf("read refused: %v", err)
	}
	if err := c.Call(ctx, MethodSettingsSave, map[string]any{}, nil); err == nil {
		t.Fatal("read-only peer could write")
	}
	for _, call := range h.Calls() {
		if strings.HasSuffix(call, MethodSettingsSave) {
			t.Fatal("handler reached for write method")
		}
	}
}

// ---------- INV-M3：PeerStore 与 map 模型一致（基于模型的随机操作序列） ----------

type storeModel struct {
	peers   map[string]TrustedPeer
	revoked map[string]bool
}

func TestInv_PeerStoreModel(t *testing.T) {
	for seed := uint64(0); seed < 60; seed++ {
		r := rand.New(rand.NewPCG(seed, 7))
		dir := t.TempDir()
		path := filepath.Join(dir, "peers.json")
		s := &PeerStore{Path: path}
		mod := storeModel{peers: map[string]TrustedPeer{}, revoked: map[string]bool{}}
		ids := []string{"a", "b", "c", "d"}
		for step := 0; step < 80; step++ {
			id := ids[r.IntN(len(ids))]
			switch r.IntN(7) {
			case 0, 1: // Upsert
				p := TrustedPeer{DeviceID: id, DeviceName: fmt.Sprintf("n%d", r.IntN(3)), PublicKey: "k", PairedAt: time.Unix(int64(r.IntN(1000)+1), 0).UTC()}
				if r.IntN(2) == 0 {
					p.Role = RoleReadOnly
				}
				if err := s.Upsert(p); err != nil {
					t.Fatal(err)
				}
				if p.Role == "" {
					p.Role = RoleFull
				}
				mod.peers[id] = p
			case 2:
				if err := s.Remove(id); err != nil {
					t.Fatal(err)
				}
				delete(mod.peers, id)
			case 3:
				role := []string{RoleFull, RoleReadOnly, "admin"}[r.IntN(3)]
				err := s.SetRole(id, role)
				p, ok := mod.peers[id]
				switch {
				case role == "admin":
					if err == nil {
						t.Fatal("invalid role accepted")
					}
				case !ok:
					if err == nil {
						t.Fatal("SetRole on unknown peer succeeded")
					}
				default:
					if err != nil {
						t.Fatal(err)
					}
					p.Role = role
					mod.peers[id] = p
				}
			case 4:
				_ = s.MarkRevoked(id)
				mod.revoked[id] = true
			case 5:
				_ = s.ClearRevoked(id)
				delete(mod.revoked, id)
			case 6:
				s = &PeerStore{Path: path} // 重启：从磁盘重新加载
			}
			// 不变量：List 与模型一致、按 (名字, id) 排序、id 唯一、Role 合法。
			list, err := s.List()
			if err != nil {
				t.Fatal(err)
			}
			if len(list) != len(mod.peers) {
				t.Fatalf("seed %d step %d: len %d vs model %d", seed, step, len(list), len(mod.peers))
			}
			seen := map[string]bool{}
			for _, p := range list {
				if seen[p.DeviceID] {
					t.Fatal("duplicate device id")
				}
				seen[p.DeviceID] = true
				want := mod.peers[p.DeviceID]
				if p.Role != want.Role || p.DeviceName != want.DeviceName || !p.PairedAt.Equal(want.PairedAt) {
					t.Fatalf("seed %d step %d: %+v vs %+v", seed, step, p, want)
				}
				if p.Role != RoleFull && p.Role != RoleReadOnly {
					t.Fatal("bad role")
				}
			}
			if !sort.SliceIsSorted(list, func(i, j int) bool {
				if list[i].DeviceName != list[j].DeviceName {
					return list[i].DeviceName < list[j].DeviceName
				}
				return list[i].DeviceID < list[j].DeviceID
			}) {
				t.Fatal("list not sorted")
			}
			for _, id := range ids {
				if s.IsRevoked(id) != mod.revoked[id] {
					t.Fatalf("revoked mismatch for %s", id)
				}
			}
		}
	}
}

// ---------- INV-M4：配对码一次性（并发下恰好一个成功；过期拒绝） ----------

func TestInv_PairTokenOneTimeUnderConcurrency(t *testing.T) {
	for round := 0; round < 20; round++ {
		host, _ := newInvManager(t, "host")
		if _, _, err := host.GeneratePairingCode(time.Minute); err != nil {
			t.Fatal(err)
		}
		tok := host.activePair.token
		var ok atomic.Int32
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				k := invKey(t)
				_, err := host.authorizeInbound(context.Background(), meshcrypto.RemotePeer{
					DeviceID: fmt.Sprintf("joiner-%d", i), PublicKey: invPub(k), PairToken: tok})
				if err == nil {
					ok.Add(1)
				}
			}(i)
		}
		wg.Wait()
		if ok.Load() != 1 {
			t.Fatalf("round %d: %d joiners accepted with one token", round, ok.Load())
		}
	}
}

func TestInv_PairTokenExpiryAndMismatch(t *testing.T) {
	host, _ := newInvManager(t, "host")
	host.activePair = &pendingPair{token: "abc", expiresAt: time.Now().UTC().Add(-time.Millisecond)}
	if _, err := host.authorizeInbound(context.Background(), meshcrypto.RemotePeer{DeviceID: "j", PublicKey: invPub(invKey(t)), PairToken: "abc"}); err == nil {
		t.Fatal("expired token accepted")
	}
	host.activePair = &pendingPair{token: "abc", expiresAt: time.Now().UTC().Add(time.Minute)}
	for _, bad := range []string{"ab", "abcd", "ABC", "abc\x00"} {
		if _, err := host.authorizeInbound(context.Background(), meshcrypto.RemotePeer{DeviceID: "j", PublicKey: invPub(invKey(t)), PairToken: bad}); err == nil {
			t.Fatalf("token %q accepted", bad)
		}
	}
	if host.activePair == nil {
		t.Fatal("failed attempt consumed the token")
	}
}

// ---------- INV-M5：已信任设备必须用记录里的公钥；同 id 不同钥被拒 ----------

func TestInv_TrustedIDRequiresSameKey(t *testing.T) {
	host, _ := newInvManager(t, "host")
	real := invKey(t)
	trustPeer(t, host, "phone", real, nil)
	// 即使同时带了有效配对码，也不能以已存在的 id + 新钥加入。
	_, _, _ = host.GeneratePairingCode(time.Minute)
	tok := host.activePair.token
	if _, err := host.authorizeInbound(context.Background(), meshcrypto.RemotePeer{DeviceID: "phone", PublicKey: invPub(invKey(t)), PairToken: tok}); err == nil {
		t.Fatal("impostor key accepted for trusted id")
	}
	if _, err := host.authorizeInbound(context.Background(), meshcrypto.RemotePeer{DeviceID: "phone", PublicKey: invPub(real)}); err != nil {
		t.Fatal(err)
	}
}

// ---------- INV-M6：（顺序执行时）吊销后不能再连、不能自动信任回来 ----------

func TestInv_RevokeSequentialBlocksReconnect(t *testing.T) {
	host, h := newInvManager(t, "host")
	pk := invKey(t)
	trustPeer(t, host, "lap", pk, nil)
	c, err := inboundHarness(t, host, "lap", pk, meshcrypto.LocalPeer{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !waitInbound(host, "lap", 1) {
		t.Fatal("session not registered")
	}
	if err := host.RevokePeer("lap"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := c.Call(ctx, MethodSnapshot, nil, nil); err == nil {
		t.Fatal("revoked session still answers")
	}
	if _, err := inboundHarness(t, host, "lap", pk, meshcrypto.LocalPeer{}, nil); err == nil {
		t.Fatal("revoked device reconnected")
	}
	for _, call := range h.Calls() {
		if strings.HasPrefix(call, "lap:") {
			t.Fatal("handler reached for revoked device")
		}
	}
}

// ---------- INV-M7：关闭远程控制后已有会话被断开、新请求被拒 ----------

func TestInv_DisableControlDropsSessions(t *testing.T) {
	host, h := newInvManager(t, "host")
	pk := invKey(t)
	trustPeer(t, host, "lap", pk, nil)
	c, err := inboundHarness(t, host, "lap", pk, meshcrypto.LocalPeer{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !waitInbound(host, "lap", 1) {
		t.Fatal("not registered")
	}
	host.Configure(context.Background(), false, "")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := c.Call(ctx, MethodSnapshot, nil, nil); err == nil {
		t.Fatal("session survived disabling control")
	}
	if len(h.Calls()) != 0 {
		t.Fatal("handler reached")
	}
}

// ---------- INV-M8：makeTrustedPeer 生成的记录能通过消费方 PubKey() 校验 ----------

func TestInv_MakeTrustedPeerPubKeyRoundtrip(t *testing.T) {
	for i := 0; i < 200; i++ {
		k := invKey(t)
		p := makeTrustedPeer(invPub(invKey(t)), "id", "n", invPub(k), nil, "", "", "")
		got, err := p.PubKey()
		if err != nil || !got.Equal(invPub(k)) || p.Fingerprint != identity.Fingerprint(invPub(k)) {
			t.Fatal("roundtrip failed")
		}
	}
}

var _ = os.ReadFile
