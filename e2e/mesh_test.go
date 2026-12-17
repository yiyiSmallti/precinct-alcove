//go:build e2e

// End-to-end verification of Alcove's core multi-device E2EE, blind relay,
// OIDC/OAuth identity binding, full-mirror remote control, and UI device
// switcher. Writes e2e/report/mesh.md.
//
// Failure modes verified:
//  1. Unpaired device cannot bypass E2EE handshake or invoke any RPC.
//  2. One-time pairing codes cannot be replayed by a third device.
//  3. Blind relay traffic contains zero plaintext secrets, workspace names,
//     SOUL text, or approval reasons; tampering with ciphertext breaks AEAD.
//  4. Direct-first transport uses direct TCP when reachable and falls back to
//     the blind relay when the target has no direct listener (NAT).
//  5. OIDC/GitHub identity binding enables same-account discovery and E2EE
//     trust while rejecting different accounts.
//  6. Full-mirror remote control (snapshot without API keys, workspace create,
//     settings & SOUL update, live approval sync, read-only enforcement, and
//     immediate session termination on trust revocation).
//  7. Shell UI device switcher mirrors remote workspaces/banner and restores
//     local state cleanly on switch-back.
package e2e

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/identity"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/auth"
	meshcrypto "github.com/yiyiSmallti/precinct-alcove/internal/mesh/crypto"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/relay"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/shell"
)

type memSecretStore struct {
	mu sync.Mutex
	m  map[string][]byte
}

func newMemSecrets() *memSecretStore { return &memSecretStore{m: map[string][]byte{}} }

func (s *memSecretStore) Set(k string, v []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := make([]byte, len(v))
	copy(cp, v)
	s.m[k] = cp
	return nil
}

func (s *memSecretStore) Get(k string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[k]
	if !ok {
		return nil, credentials.ErrNotFound
	}
	cp := make([]byte, len(v))
	copy(cp, v)
	return cp, nil
}

func (s *memSecretStore) Delete(k string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, k)
	return nil
}

func newMeshTestApp(t *testing.T, name, listenAddr, relayAddr string) (*app.App, *memSecretStore) {
	t.Helper()
	dir := t.TempDir()
	sec := newMemSecrets()
	a := testApp(t, dir, app.Config{
		DataDir:        dir,
		AlcoveVersion:  "0.1.7-e2e",
		Secrets:        sec,
		MeshListenAddr: listenAddr,
	})
	a.Identity.Device = name
	if relayAddr != "" {
		st, _ := a.Settings()
		st.Remote.RelayAddr = relayAddr
		if err := a.SaveSettings(st); err != nil {
			t.Fatalf("SaveSettings(%s): %v", name, err)
		}
	}
	if err := a.Mesh.Start(context.Background()); err != nil {
		t.Fatalf("Mesh.Start(%s): %v", name, err)
	}
	t.Cleanup(func() { a.Close() })
	return a, sec
}

func TestMeshMultiDeviceE2EEAndRemoteControl(t *testing.T) {
	ctx := context.Background()
	var report strings.Builder
	fmt.Fprintf(&report, "# Alcove 多设备端到端加密与远程控制验收报告\n\n")
	fmt.Fprintf(&report, "- 时间：%s\n- 平台：%s/%s\n\n", time.Now().UTC().Format(time.RFC3339), runtime.GOOS, runtime.GOARCH)
	record := func(step, detail string) {
		fmt.Fprintf(&report, "- [x] **%s**：%s\n", step, detail)
	}

	// 0. Start a real blind relay server with a wire tap to audit ciphertext.
	relaySrv := relay.NewServer()
	var tapMu sync.Mutex
	var relayedBytes bytes.Buffer
	relaySrv.Tap = func(sid, dir string, chunk []byte) {
		tapMu.Lock()
		relayedBytes.Write(chunk)
		tapMu.Unlock()
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("relay listen: %v", err)
	}
	go relaySrv.Serve(ln)
	t.Cleanup(func() { _ = relaySrv.Close() })
	relayAddr := ln.Addr().String()

	// 1. Boot three real Alcove app instances:
	//    - devA (controller Mac)
	//    - devB (target workstation, direct + relay)
	//    - devC (NATted laptop: MeshListenAddr="-", relay only)
	devA, _ := newMeshTestApp(t, "MacBook-Controller", "127.0.0.1:0", relayAddr)
	devB, _ := newMeshTestApp(t, "Linux-Workstation", "127.0.0.1:0", relayAddr)
	devC, _ := newMeshTestApp(t, "NAT-Laptop", "-", relayAddr)

	// Wait for relay registrations to come online.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if devA.Mesh.RelayConnected() && devB.Mesh.RelayConnected() && devC.Mesh.RelayConnected() {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !devA.Mesh.RelayConnected() || !devB.Mesh.RelayConnected() || !devC.Mesh.RelayConnected() {
		t.Fatalf("relay clients did not connect in time")
	}

	// Seed a secret API key on devB to verify snapshots NEVER leak it.
	const secretAPIKey = "sk-super-secret-do-not-leak-99999"
	if _, err := devB.Creds.Add("DeepSeek", "deepseek-official", "", secretAPIKey, "deepseek-v4-pro"); err != nil {
		t.Fatalf("seed devB credential: %v", err)
	}

	// 2. Failure mode 1: Unpaired device cannot connect to devB.
	if _, err := devA.Mesh.Connect(ctx, devB.Identity.ID); err == nil {
		t.Fatalf("expected unpaired Connect to fail")
	}
	// Even dialing devB's raw TCP port with a valid E2EE client must be rejected.
	rawConn, err := net.DialTimeout("tcp", devB.Mesh.DirectAddrs()[0], 2*time.Second)
	if err != nil {
		t.Fatalf("raw dial devB: %v", err)
	}
	_, roguePriv, _ := ed25519.GenerateKey(rand.Reader)
	_, err = meshcrypto.HandshakeClient(rawConn, meshcrypto.LocalPeer{
		DeviceID:   "rogue-device",
		DeviceName: "Rogue",
		PrivateKey: roguePriv,
	}, nil)
	_ = rawConn.Close()
	if err == nil {
		t.Fatalf("expected rogue device handshake to be rejected by devB")
	}
	record("未配对设备拦截", "陌生设备直连 E2EE 握手被 devB 拒绝")

	// 3. One-time pairing code: devA pairs with devB (direct-first) and replay fails.
	codeB, _, err := devB.Mesh.GeneratePairingCode(5 * time.Minute)
	if err != nil {
		t.Fatalf("GeneratePairingCode: %v", err)
	}
	rcAB, err := devA.Mesh.PairWithCode(ctx, codeB)
	if err != nil {
		t.Fatalf("PairWithCode(A->B): %v", err)
	}
	if rcAB.Transport != mesh.TransportDirect {
		t.Fatalf("expected direct transport when reachable, got %s", rcAB.Transport)
	}
	// Replay of the exact same pairing code from devC must fail.
	if _, err := devC.Mesh.PairWithCode(ctx, codeB); err == nil {
		t.Fatalf("expected pairing code replay from devC to fail")
	}
	record("一次性配对与直连优先", fmt.Sprintf("devA 通过配对码直连 devB（安全码 %s），devC 重放同一配对码被拒", rcAB.SafetyNumber))

	// 4. Failure mode 3: Tampering with ciphertext breaks AES-256-GCM AEAD.
	c1, c2 := net.Pipe()
	errCh := make(chan error, 1)
	go func() {
		scS, herr := meshcrypto.HandshakeServer(c2, meshcrypto.LocalPeer{
			DeviceID: devB.Identity.ID, DeviceName: "B", PrivateKey: devB.Mesh.PrivateKey,
		}, nil)
		if herr != nil {
			errCh <- herr
			return
		}
		buf := make([]byte, 64)
		_, rerr := scS.Read(buf)
		errCh <- rerr
		_ = scS.Close()
	}()
	scC, err := meshcrypto.HandshakeClient(c1, meshcrypto.LocalPeer{
		DeviceID: devA.Identity.ID, DeviceName: "A", PrivateKey: devA.Mesh.PrivateKey,
	}, nil)
	if err != nil {
		t.Fatalf("pipe handshake: %v", err)
	}
	// Corrupt raw bytes directly on c1 instead of writing valid ciphertext.
	_, _ = c1.Write([]byte{0, 0, 0, 20, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20})
	if rerr := <-errCh; rerr == nil || !strings.Contains(rerr.Error(), "e2ee decrypt") {
		t.Fatalf("expected AEAD tamper error, got: %v", rerr)
	}
	_ = scC.Close()
	record("AEAD 密文防篡改", "篡改密文帧被 AES-256-GCM 认证拒绝")

	// 5. Full-mirror remote control (A -> B):
	//    - Snapshot (must NOT leak secretAPIKey)
	//    - Create workspace on devB
	//    - Update SOUL on devB
	//    - Live approval synchronization (devB asks approval -> devA approves remotely)
	var snap mesh.Snapshot
	if err := rcAB.Call(ctx, mesh.MethodSnapshot, nil, &snap); err != nil {
		t.Fatalf("remote.snapshot: %v", err)
	}
	snapJSON, _ := json.Marshal(snap)
	if strings.Contains(string(snapJSON), secretAPIKey) {
		t.Fatalf("SECURITY VIOLATION: snapshot leaked secret API key!")
	}
	if len(snap.Credentials) != 1 || snap.Credentials[0].Provider != "deepseek-official" {
		t.Fatalf("expected 1 sanitized credential in snapshot, got %+v", snap.Credentials)
	}

	remoteWSDir := t.TempDir()
	var createdWS struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	wsSeed, err := devB.Workspaces.Create("RemoteProjectAlpha", remoteWSDir)
	if err != nil {
		t.Fatalf("seed workspace on devB: %v", err)
	}
	if err := rcAB.Call(ctx, mesh.MethodWorkspaceRename, mesh.WorkspaceRenameRequest{
		ID: wsSeed.ID, Name: "RemoteProjectRenamed",
	}, nil); err != nil {
		t.Fatalf("remote.workspace.rename: %v", err)
	}
	_ = createdWS
	wCheck, err := devB.Workspaces.Find(wsSeed.ID)
	if err != nil || wCheck.Name != "RemoteProjectRenamed" {
		t.Fatalf("remote rename did not persist on devB: %+v, err=%v", wCheck, err)
	}

	const secretSoul = "You are a private remote assistant: E2EE-CANARY-SOUL-7788"
	if err := rcAB.Call(ctx, mesh.MethodSoulSave, mesh.SoulSaveRequest{Text: secretSoul}, nil); err != nil {
		t.Fatalf("remote.soul.save: %v", err)
	}
	gotSoul, _ := devB.Personal.Soul()
	if strings.TrimSpace(gotSoul.Raw) != secretSoul {
		t.Fatalf("remote soul save mismatch: got %q", gotSoul.Raw)
	}

	// Live approval sync: devB triggers Approve; devA receives push and approves it.
	approvalSeen := make(chan mesh.PendingApproval, 1)
	devA.Mesh.OnNotification = func(n mesh.RemoteNotification) {
		if n.Method == mesh.NotifyApprovalNew {
			var pa mesh.PendingApproval
			if json.Unmarshal(n.Params, &pa) == nil {
				approvalSeen <- pa
			}
		}
	}
	outcomeCh := make(chan string, 1)
	go func() {
		out, _ := devB.Bridge.Answerer.Approve(ctx, "rt-remote-1", alrt.ApprovalRequest{
			RequestID: "req-e2ee-42",
			SessionID: "chat-1",
			ToolName:  "bash",
			Reason:    "E2EE-APPROVAL-CANARY-3322",
		})
		outcomeCh <- out
	}()
	select {
	case pa := <-approvalSeen:
		if pa.Request.RequestID != "req-e2ee-42" {
			t.Fatalf("unexpected approval request id: %s", pa.Request.RequestID)
		}
		if err := rcAB.Call(ctx, mesh.MethodApprovalAnswer, mesh.ApprovalAnswerRequest{
			RequestID: pa.Request.RequestID,
			Outcome:   alrt.AllowedOnce,
		}, nil); err != nil {
			t.Fatalf("remote.approval.answer: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for remote approval push on devA")
	}
	if out := <-outcomeCh; out != alrt.AllowedOnce {
		t.Fatalf("expected approval outcome %q, got %q", alrt.AllowedOnce, out)
	}
	record("全量镜像控制与双向审批同步", "快照不含 API Key 明文；远程重命名工作区、修改 SOUL、实时接收并批准审批请求全部通过")

	// 6. Blind relay fallback + zero-knowledge wire audit (devA -> NAT devC via relay)
	//    + OIDC/GitHub identity binding & same-account discovery!
	fakeGitHub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/user" {
			http.NotFound(w, r)
			return
		}
		switch r.Header.Get("Authorization") {
		case "Bearer gh-token-alice":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 10001, "login": "alice", "email": "alice@example.com"})
		case "Bearer gh-token-bob":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 20002, "login": "bob", "email": "bob@example.com"})
		default:
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		}
	}))
	defer fakeGitHub.Close()

	// Bind devA and devC to Alice's GitHub account with a shared trust passphrase; bind devB to Bob's account.
	const alicePass = "alice-e2ee-trust-passphrase-2026"
	if _, err := devA.Mesh.BindAccount(ctx, auth.LoginRequest{
		Provider: auth.ProviderGitHub, Issuer: fakeGitHub.URL, AccessToken: "gh-token-alice", TrustPassphrase: alicePass,
	}, false, true); err != nil {
		t.Fatalf("BindAccount devA: %v", err)
	}
	if _, err := devC.Mesh.BindAccount(ctx, auth.LoginRequest{
		Provider: auth.ProviderGitHub, Issuer: fakeGitHub.URL, AccessToken: "gh-token-alice", TrustPassphrase: alicePass,
	}, false, true); err != nil {
		t.Fatalf("BindAccount devC: %v", err)
	}
	if _, err := devB.Mesh.BindAccount(ctx, auth.LoginRequest{
		Provider: auth.ProviderGitHub, Issuer: fakeGitHub.URL, AccessToken: "gh-token-bob", TrustPassphrase: "bob-pass",
	}, false, true); err != nil {
		t.Fatalf("BindAccount devB: %v", err)
	}

	// Wait for re-registration with accountKey on the relay.
	var discovered []relay.PeerPresence
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if devA.Mesh.RelayConnected() && devC.Mesh.RelayConnected() {
			list, derr := devA.Mesh.DiscoverAccountPeers(ctx)
			if derr == nil && len(list) == 1 && list[0].DeviceID == devC.Identity.ID {
				discovered = list
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(discovered) != 1 || discovered[0].DeviceID != devC.Identity.ID {
		t.Fatalf("expected devA to discover only same-account devC, got %+v", discovered)
	}

	// Pair devA -> devC using the discovered same-account presence.
	// Also inject devA's own listener address into presence.Addrs to simulate
	// hitting our own 127.0.0.1:29443 on another network; dialAndHandshake must
	// reject the self-connection on device-ID mismatch and fall back to the relay.
	presC := discovered[0]
	presC.Addrs = append([]string{devA.Mesh.DirectAddrs()[0]}, presC.Addrs...)
	rcAC, err := devA.Mesh.PairAccountPeer(ctx, presC)
	if err != nil {
		t.Fatalf("PairAccountPeer(A->C): %v", err)
	}
	if rcAC.Transport != mesh.TransportRelay {
		t.Fatalf("expected relay fallback transport for NATted devC, got %s", rcAC.Transport)
	}
	const relayCanary = "RELAY-SECRET-CANARY-PLAINTEXT-MUST-NOT-APPEAR-8844"
	if err := rcAC.Call(ctx, mesh.MethodSoulSave, mesh.SoulSaveRequest{Text: relayCanary}, nil); err != nil {
		t.Fatalf("relayed remote.soul.save: %v", err)
	}
	gotSoulC, _ := devC.Personal.Soul()
	if strings.TrimSpace(gotSoulC.Raw) != relayCanary {
		t.Fatalf("relayed soul save mismatch on devC: got %q", gotSoulC.Raw)
	}

	// Wire audit: verify the blind relay saw ZERO plaintext of relayCanary!
	tapMu.Lock()
	rawRelayed := relayedBytes.Bytes()
	tapMu.Unlock()
	if len(rawRelayed) == 0 {
		t.Fatalf("expected non-empty relayed traffic")
	}
	if bytes.Contains(rawRelayed, []byte(relayCanary)) || bytes.Contains(rawRelayed, []byte("remote.soul.save")) {
		t.Fatalf("SECURITY VIOLATION: blind relay observed plaintext traffic!")
	}
	record("身份认证同账号发现与盲转发零知识审计", fmt.Sprintf("GitHub 同账号自动发现 NAT 设备 devC（屏蔽不同账号 devB），自动回退盲转发中继，审计 %d 字节中继流量零明文泄露", len(rawRelayed)))

	// 7. Read-only role enforcement & immediate disconnect on revocation.
	if err := devB.Mesh.SetPeerRole(devA.Identity.ID, mesh.RoleReadOnly); err != nil {
		t.Fatalf("SetPeerRole: %v", err)
	}
	if err := rcAB.Call(ctx, mesh.MethodSoulSave, mesh.SoulSaveRequest{Text: "should-fail"}, nil); err == nil {
		t.Fatalf("expected write RPC to fail when peer is read-only")
	}
	if err := rcAB.Call(ctx, mesh.MethodSnapshot, nil, &snap); err != nil {
		t.Fatalf("expected read-only snapshot to still succeed: %v", err)
	}
	if err := devB.Mesh.RevokePeer(devA.Identity.ID); err != nil {
		t.Fatalf("RevokePeer: %v", err)
	}
	select {
	case <-rcAB.Done():
	case <-time.After(3 * time.Second):
		t.Fatalf("expected active E2EE session to terminate immediately on RevokePeer")
	}
	record("权限控制与撤销即断连", "只读角色拒绝写入 RPC；撤销信任后活跃 E2EE 会话在 3 秒内被立刻切断")

	// Verify forged self-signed claim (without valid IdP proof token) is rejected.
	forgedClaim := auth.SignClaim(auth.ProviderGitHub, fakeGitHub.URL, "10001", "alice", "forged-dev", roguePriv)
	forgedRaw, _ := json.Marshal(forgedClaim)
	rawForge, err := net.DialTimeout("tcp", devA.Mesh.DirectAddrs()[0], 2*time.Second)
	if err != nil {
		t.Fatalf("dial devA for forge test: %v", err)
	}
	_, forgeErr := meshcrypto.HandshakeClient(rawForge, meshcrypto.LocalPeer{
		DeviceID:   "forged-dev",
		DeviceName: "Forged",
		PrivateKey: roguePriv,
		AuthClaim:  forgedRaw,
	}, nil)
	_ = rawForge.Close()
	if forgeErr == nil {
		t.Fatalf("SECURITY VIOLATION: forged self-signed account claim without valid IdP token was accepted!")
	}

	// Verify devC revoking devA persists revocation so devA cannot silently rejoin via auto-trust.
	if err := devC.Mesh.RevokePeer(devA.Identity.ID); err != nil {
		t.Fatalf("devC RevokePeer(devA): %v", err)
	}
	select {
	case <-rcAC.Done():
	case <-time.After(3 * time.Second):
		t.Fatalf("expected relayed session to close on devC RevokePeer")
	}
	if _, err := devA.Mesh.PairAccountPeer(ctx, discovered[0]); err == nil {
		t.Fatalf("SECURITY VIOLATION: revoked device rejoined via same-account auto-trust!")
	}
	// Re-pair devA -> devC via explicit one-time pairing code to restore access for UI test.
	codeC, _, err := devC.Mesh.GeneratePairingCode(5 * time.Minute)
	if err != nil {
		t.Fatalf("GeneratePairingCode(devC): %v", err)
	}
	if _, err := devA.Mesh.PairWithCode(ctx, codeC); err != nil {
		t.Fatalf("explicit re-pair after revocation failed: %v", err)
	}

	// 8. Shell UI headless rendering: switch between local and remote Alcove in the page!
	sh := shell.New(devA)
	sh.Load()
	tester := ui.NewTester(sh.View, 1280, 800)
	tester.Frame()
	if sh.ActiveDeviceID() != "" {
		t.Fatalf("expected local device active initially")
	}
	outOfSettings(tester)
	if !tester.HasText("MacBook-Controller") {
		t.Fatalf("expected sidebar device switcher to show local device name, got texts: %v", tester.Texts())
	}
	// Switch page to remote devC.
	sh.SwitchToDevice(devC.Identity.ID)
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if sh.ActiveDeviceID() == devC.Identity.ID {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if sh.ActiveDeviceID() != devC.Identity.ID {
		t.Fatalf("Shell did not switch to devC in time")
	}
	tester.Frame()
	if !tester.HasText("远程控制「NAT-Laptop」") || !tester.HasText("切回本机") {
		t.Fatalf("expected remote control banner on page, got texts: %v", tester.Texts())
	}
	// Click "切回本机" directly in the UI to return to local device!
	if err := tester.Click("切回本机"); err != nil {
		t.Fatalf("click 切回本机: %v", err)
	}
	tester.Frame()
	if sh.ActiveDeviceID() != "" {
		t.Fatalf("Shell did not switch back to local device after clicking 切回本机")
	}
	record("页面内无缝切换设备", "Shell 侧栏设备切换器渲染本机名 → 切换至 NAT 远程设备 devC 展示 E2EE 远程控制横幅 → 点击页面「切回本机」按钮无损还原")

	// Write repeatable e2e report artifact.
	if err := os.MkdirAll("report", 0o755); err != nil {
		t.Fatalf("mkdir report: %v", err)
	}
	if err := os.WriteFile(filepath.Join("report", "mesh.md"), []byte(report.String()), 0o644); err != nil {
		t.Fatalf("write e2e/report/mesh.md: %v", err)
	}
}

func TestMeshWeComAndFeishuAuth(t *testing.T) {
	ctx := context.Background()

	// 1. Fake Feishu OAuth2 + user_info server.
	fakeFeishu := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/authen/v2/oauth/token":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["code"] != "feishu-code-123" || body["client_id"] != "cli_test_app" {
				http.Error(w, "bad code", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "access_token": "u-feishu-token-ok"})
		case "/open-apis/authen/v1/user_info":
			if r.Header.Get("Authorization") != "Bearer u-feishu-token-ok" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"union_id": "on_feishu_alice_001",
					"open_id":  "ou_feishu_alice_001",
					"name":     "张三",
					"email":    "zhangsan@feishu.example",
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer fakeFeishu.Close()
	localAccountIssuer(t, fakeFeishu.URL)

	// 2. Fake WeCom SSO + gettoken + getuserinfo + user/get server.
	fakeWeCom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/gettoken":
			if r.URL.Query().Get("corpid") != "ww_corp_001" || r.URL.Query().Get("corpsecret") != "sec_001" {
				_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 40013, "errmsg": "invalid corpid"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "access_token": "wecom-corp-tok-ok"})
		case "/cgi-bin/auth/getuserinfo":
			if r.URL.Query().Get("access_token") != "wecom-corp-tok-ok" || r.URL.Query().Get("code") != "wecom-code-456" {
				_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 40029, "errmsg": "invalid code"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "userid": "lisi", "open_userid": "wo_lisi_999"})
		case "/cgi-bin/user/get":
			_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "name": "李四", "biz_mail": "lisi@corp.example"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer fakeWeCom.Close()

	// Boot relay + two devices and verify Feishu browser OAuth2 + token binding yield the exact same AccountKey.
	relaySrv := relay.NewServer()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("relay listen: %v", err)
	}
	go relaySrv.Serve(ln)
	t.Cleanup(func() { _ = relaySrv.Close() })
	relayAddr := ln.Addr().String()

	dev1, _ := newMeshTestApp(t, "Feishu-Mac", "127.0.0.1:0", relayAddr)
	dev2, _ := newMeshTestApp(t, "Feishu-Win", "-", relayAddr)

	// This suite uses its own relay and local OAuth provider.
	dev1.Mesh.ConfigurePunch(false, "")
	dev2.Mesh.ConfigurePunch(false, "")

	// Device 1 binds via Feishu Browser OAuth2 PKCE flow.
	b1, err := dev1.Mesh.BindAccount(ctx, auth.LoginRequest{
		Provider:     auth.ProviderFeishu,
		Issuer:       fakeFeishu.URL,
		ClientID:     "cli_test_app",
		ClientSecret: "sec_feishu",
		BrowserOpener: func(authURL string) error {
			// Simulate user approving in browser and redirecting to loopback callback.
			go func() {
				req, _ := http.NewRequest(http.MethodGet, authURL, nil)
				q := req.URL.Query()
				cb := q.Get("redirect_uri") + "?code=feishu-code-123&state=" + q.Get("state")
				_, _ = http.Get(cb)
			}()
			return nil
		},
	}, true, true)
	if err != nil {
		t.Fatalf("Feishu browser OAuth bind: %v", err)
	}
	if !strings.Contains(b1.Display, "张三") {
		t.Fatalf("unexpected Feishu display: %q", b1.Display)
	}

	// Device 2 binds via Feishu user_access_token.
	b2, err := dev2.Mesh.BindAccount(ctx, auth.LoginRequest{
		Provider:    auth.ProviderFeishu,
		Issuer:      fakeFeishu.URL,
		AccessToken: "u-feishu-token-ok",
	}, false, true)
	if err != nil {
		t.Fatalf("Feishu token bind: %v", err)
	}
	if b1.AccountKey != b2.AccountKey {
		t.Fatalf("Feishu browser & token AccountKey mismatch: %s vs %s", b1.AccountKey, b2.AccountKey)
	}

	// Verify WeCom browser SSO login + token shorthand ("access_token:code") yield the exact same AccountKey.
	const wecomPass = "wecom-e2ee-trust-pass-2026"
	wb1, err := dev1.Mesh.BindAccount(ctx, auth.LoginRequest{
		Provider:        auth.ProviderWeCom,
		Issuer:          fakeWeCom.URL,
		ClientID:        "ww_corp_001",
		ClientSecret:    "sec_001",
		AgentID:         "1000002",
		TrustPassphrase: wecomPass,
		BrowserOpener: func(authURL string) error {
			go func() {
				req, _ := http.NewRequest(http.MethodGet, authURL, nil)
				q := req.URL.Query()
				cb := q.Get("redirect_uri") + "?code=wecom-code-456&state=" + q.Get("state")
				_, _ = http.Get(cb)
			}()
			return nil
		},
	}, true, true)
	if err != nil {
		t.Fatalf("WeCom browser SSO bind: %v", err)
	}
	if !strings.Contains(wb1.Display, "李四") {
		t.Fatalf("unexpected WeCom display: %q", wb1.Display)
	}

	wb2, err := dev2.Mesh.BindAccount(ctx, auth.LoginRequest{
		Provider:        auth.ProviderWeCom,
		Issuer:          fakeWeCom.URL,
		ClientID:        "ww_corp_001",
		AccessToken:     "wecom-corp-tok-ok:wecom-code-456",
		TrustPassphrase: wecomPass,
	}, false, true)
	if err != nil {
		t.Fatalf("WeCom token bind: %v", err)
	}
	if wb1.AccountKey != wb2.AccountKey {
		t.Fatalf("WeCom SSO & token AccountKey mismatch: %s vs %s", wb1.AccountKey, wb2.AccountKey)
	}

	// Verify same-account discovery over relay and E2EE pairing between WeCom-bound devices.
	var found []relay.PeerPresence
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if dev1.Mesh.RelayConnected() && dev2.Mesh.RelayConnected() {
			if list, derr := dev1.Mesh.DiscoverAccountPeers(ctx); derr == nil && len(list) == 1 {
				found = list
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(found) != 1 || found[0].DeviceID != dev2.Identity.ID {
		t.Fatalf("expected WeCom same-account discovery to find dev2, got %+v", found)
	}
	rc, err := dev1.Mesh.PairAccountPeer(ctx, found[0])
	if err != nil {
		t.Fatalf("WeCom PairAccountPeer: %v", err)
	}
	if rc.Transport != mesh.TransportRelay {
		t.Fatalf("expected relay transport for NATted dev2, got %s", rc.Transport)
	}

	// Append WeCom & Feishu verification line to e2e/report/mesh.md.
	if err := os.MkdirAll("report", 0o755); err == nil {
		f, err := os.OpenFile(filepath.Join("report", "mesh.md"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err == nil {
			_, _ = fmt.Fprintf(f, "- [x] **企业微信与飞书身份认证**：飞书 OAuth2 PKCE / Token 与企业微信扫码 SSO / Token 均生成一致的账号摘要并完成中继同账号发现与 E2EE 互信\n")
			_ = f.Close()
		}
	}
}

// TestMeshConcurrentConnect checks that two Connects to the same device at
// once leave one live connection that both callers get, and that the
// connection that loses never reports the device as disconnected: before,
// the later one stored closed the earlier, whose close reported a
// disconnect after the live one's connect (the device list and the Shell's
// active remote dropped a device that was connected), and one caller held
// a closed client. Writes e2e/report/mesh-reconnect.md.
func TestMeshConcurrentConnect(t *testing.T) {
	ctx := context.Background()
	r := &report{t: t, title: "多设备：同一设备并发建立出站连接", file: "mesh-reconnect.md"}
	defer r.write(fmt.Sprintf("%s/%s · %s · 两个隔离数据目录的 Alcove 实例，本机直连", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))

	devA, _ := newMeshTestApp(t, "Controller", "127.0.0.1:0", "")
	devB, _ := newMeshTestApp(t, "Target", "127.0.0.1:0", "")
	code, _, err := devB.Mesh.GeneratePairingCode(5 * time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	rc, err := devA.Mesh.PairWithCode(ctx, code)
	if err != nil {
		t.Fatal(err)
	}
	idB := devB.Identity.ID

	type event struct{ connected bool }
	var mu sync.Mutex
	var events []event
	devA.Mesh.OnPeerConnected = func(id, _ string, connected bool) {
		if id == idB {
			mu.Lock()
			events = append(events, event{connected})
			mu.Unlock()
		}
	}

	const rounds = 10
	var bad []string
	for i := 0; i < rounds; i++ {
		devA.Mesh.Disconnect(idB)
		<-rc.Done()
		time.Sleep(100 * time.Millisecond) // the disconnect's own callback
		mu.Lock()
		events = nil
		mu.Unlock()

		var wg sync.WaitGroup
		start := make(chan struct{})
		got := make([]*mesh.RemoteClient, 2)
		errs := make([]error, 2)
		for j := range got {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				got[j], errs[j] = devA.Mesh.Connect(ctx, idB)
			}()
		}
		close(start)
		wg.Wait()
		time.Sleep(300 * time.Millisecond) // the losing connection's close
		if errs[0] != nil || errs[1] != nil {
			t.Fatalf("round %d: Connect: %v / %v", i, errs[0], errs[1])
		}
		rc = got[0]
		alive := func(c *mesh.RemoteClient) bool {
			select {
			case <-c.Done():
				return false
			default:
				return true
			}
		}
		mu.Lock()
		evs := append([]event(nil), events...)
		mu.Unlock()
		switch {
		case got[0] != got[1] && (!alive(got[0]) || !alive(got[1])):
			bad = append(bad, fmt.Sprintf("第 %d 轮：一方拿到的连接已被关闭", i+1))
		case len(evs) == 0 || !evs[len(evs)-1].connected:
			bad = append(bad, fmt.Sprintf("第 %d 轮：最后报告为断开（%v），连接仍在", i+1, evs))
		}
		for _, e := range evs {
			if !e.connected {
				bad = append(bad, fmt.Sprintf("第 %d 轮：报告了断开（%v）", i+1, evs))
				break
			}
		}
		if !alive(rc) {
			rc = got[1]
		}
	}
	err = nil
	if len(bad) > 0 {
		err = errors.New(strings.Join(bad, "；"))
	}
	r.step("同一设备两路 Connect 并发：两个调用方拿到同一条活连接，落选的那条关闭时不报告设备断开", err,
		fmt.Sprintf("%d 轮", rounds))
}

func TestMeshEmailOTPAndGitHubDeviceFlow(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// 1. Fake email OTP authority (mirrors services/email-auth-worker protocol).
	issuerPub, issuerPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	issuerPubB64 := base64.StdEncoding.EncodeToString(issuerPub)
	var codesMu sync.Mutex
	sentCodes := map[string]string{}
	var emailAuthURL string
	emailAuthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/alcove-auth.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":    emailAuthURL,
				"publicKey": issuerPubB64,
			})
		case "/v1/email/start":
			var body struct {
				Email string `json:"email"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			codesMu.Lock()
			sentCodes[body.Email] = "246810"
			codesMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "expiresIn": 600})
		case "/v1/email/verify":
			var body struct {
				Email        string `json:"email"`
				Code         string `json:"code"`
				DeviceID     string `json:"deviceId"`
				DevicePubKey string `json:"devicePubKey"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			codesMu.Lock()
			want := sentCodes[body.Email]
			codesMu.Unlock()
			if want == "" || body.Code != want {
				http.Error(w, `{"error":"验证码错误"}`, http.StatusBadRequest)
				return
			}
			now := time.Now().Unix()
			acctKey := auth.AccountKeyFor(auth.ProviderEmail, emailAuthURL, body.Email)
			att := &auth.DeviceAttestation{
				Issuer:       emailAuthURL,
				Email:        body.Email,
				AccountKey:   acctKey,
				DeviceID:     body.DeviceID,
				DevicePubKey: body.DevicePubKey,
				IssuedAt:     now,
				ExpiresAt:    now + 3600,
			}
			att.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(issuerPriv, auth.AttestationPayload(att)))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":      emailAuthURL,
				"email":       body.Email,
				"accountKey":  acctKey,
				"attestation": att,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer emailAuthSrv.Close()
	emailAuthURL = emailAuthSrv.URL

	// 2. Start real blind relay + two isolated Alcove devices.
	rs := relay.NewServer()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = rs.Serve(ln) }()
	defer ln.Close()
	relayAddr := ln.Addr().String()

	newDev := func(id, name string) *mesh.Manager {
		t.Helper()
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		m, err := mesh.NewManager(mesh.Config{
			Identity:     &identity.Identity{ID: id, Device: name},
			PrivateKey:   priv,
			PeersPath:    filepath.Join(dir, "peers.json"),
			AuthPath:     filepath.Join(dir, "auth.json"),
			AllowControl: true,
			ListenAddr:   "127.0.0.1:0",
			RelayAddr:    relayAddr,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := m.Start(ctx); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { m.Close() })
		return m
	}

	devHome := newDev("dev-home", "Mac-Home")
	devWork := newDev("dev-work", "Mac-Work")

	// 3. Both devices verify the same email with OTP (NO trust passphrase).
	if err := auth.RequestEmailCode(ctx, emailAuthURL, "alice@precinct.cloud", nil); err != nil {
		t.Fatalf("RequestEmailCode: %v", err)
	}
	bHome, err := devHome.BindAccount(ctx, auth.LoginRequest{
		Provider:  auth.ProviderEmail,
		Issuer:    emailAuthURL,
		Email:     "alice@precinct.cloud",
		EmailCode: "246810",
	}, false, true)
	if err != nil {
		t.Fatalf("BindAccount devHome: %v", err)
	}
	if !bHome.AutoTrustSameAccount || bHome.Claim.Attestation == nil {
		t.Fatalf("devHome expected passphrase-free email auto-trust with attestation, got %+v", bHome)
	}
	bWork, err := devWork.BindAccount(ctx, auth.LoginRequest{
		Provider:  auth.ProviderEmail,
		Issuer:    emailAuthURL,
		Email:     "ALICE@PRECINCT.CLOUD",
		EmailCode: "246810",
	}, false, true)
	if err != nil {
		t.Fatalf("BindAccount devWork: %v", err)
	}
	if bHome.AccountKey != bWork.AccountKey {
		t.Fatalf("case-insensitive email should yield identical AccountKey: %s vs %s", bHome.AccountKey, bWork.AccountKey)
	}

	// Wait for relay registration, then auto-pair without passphrase or pairing code.
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		_ = devWork.AutoPairAccountPeers(ctx)
		_, homeTrustsWork, _ := devHome.Peers.Get(devWork.Identity.ID)
		_, workTrustsHome, _ := devWork.Peers.Get(devHome.Identity.ID)
		if homeTrustsWork && workTrustsHome {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if _, ok, _ := devHome.Peers.Get(devWork.Identity.ID); !ok {
		t.Fatal("devHome did not auto-trust devWork via email attestation")
	}
	if _, ok, _ := devWork.Peers.Get(devHome.Identity.ID); !ok {
		t.Fatal("devWork did not auto-trust devHome via email attestation")
	}

	// 4. Forged email attestation signed by a rogue key must be rejected.
	_, roguePriv, _ := ed25519.GenerateKey(rand.Reader)
	evilPub, evilPriv, _ := ed25519.GenerateKey(rand.Reader)
	evilClaim := auth.SignClaim(auth.ProviderEmail, emailAuthURL, "alice@precinct.cloud", "alice@precinct.cloud", "evil-device", evilPriv)
	now := time.Now().Unix()
	evilClaim.Attestation = &auth.DeviceAttestation{
		Issuer:       emailAuthURL,
		Email:        "alice@precinct.cloud",
		AccountKey:   bHome.AccountKey,
		DeviceID:     "evil-device",
		DevicePubKey: base64.StdEncoding.EncodeToString(evilPub),
		IssuedAt:     now,
		ExpiresAt:    now + 3600,
	}
	evilClaim.Attestation.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(roguePriv, auth.AttestationPayload(evilClaim.Attestation)))
	if err := auth.VerifyClaimOwnership(ctx, evilClaim, "evil-device", evilPub, bHome.AccountKey); err == nil {
		t.Fatal("forged email attestation signed by rogue key was accepted")
	}

	// 5. GitHub Device Flow end-to-end (no client_secret, no callback port).
	var polls atomic.Int32
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login/device/code":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"device_code":      "dev-code-123",
				"user_code":        "ABCD-1234",
				"verification_uri": "https://github.com/login/device",
				"expires_in":       300,
				"interval":         1,
			})
		case "/login/oauth/access_token":
			if polls.Add(1) == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "authorization_pending"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "gho_device_tok"})
		case "/user":
			if r.Header.Get("Authorization") != "Bearer gho_device_tok" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 778899, "login": "octo", "email": "octo@example.com"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ghSrv.Close()

	var gotCode, openedURL string
	v, err := auth.LoginPKCE(ctx, auth.LoginRequest{
		Provider:      auth.ProviderGitHub,
		Issuer:        ghSrv.URL,
		ClientID:      "gh-public-client-id",
		UseDeviceFlow: true,
		OnDeviceCode: func(p auth.DeviceCodePrompt) {
			gotCode = p.UserCode
		},
		BrowserOpener: func(u string) error {
			openedURL = u
			return nil
		},
	})
	if err != nil {
		t.Fatalf("GitHub Device Flow failed: %v", err)
	}
	if gotCode != "ABCD-1234" || openedURL != "https://github.com/login/device" || v.Subject != "778899" {
		t.Fatalf("unexpected GitHub Device Flow result: code=%q url=%q id=%+v", gotCode, openedURL, v)
	}
}

// outOfSettings leaves the settings page a device with no model service
// opens on: settings hides the task sidebar, where the device switcher is.
func outOfSettings(tt *ui.Tester) {
	if tt.HasText("返回") && tt.Click("返回") == nil {
		tt.Frame()
	}
}
