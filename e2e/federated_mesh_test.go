//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/auth"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/signaltest"
	"github.com/yiyiSmallti/precinct-alcove/internal/shell"
)

// Exercise the Worker, the desktop and the signal service together. A
// provider credential, account name or device certificate alone must not
// enable a different account to join. No manual search, pair or network
// toggle is used. Disable IPv4 announcements to force outside discovery.
func TestFederatedMesh(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Second)
	defer cancel()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	localAccountIssuer(t, "")
	sig := signaltest.Start()
	defer sig.Close()
	stun, err := signaltest.StartSTUN()
	check(err)
	defer stun.Close()
	report := &report{t: t, title: "第三方账号免口令跨网互连", file: "federated-mesh.md"}
	for _, provider := range []string{auth.ProviderGitHub, auth.ProviderGoogle, auth.ProviderFeishu, auth.ProviderWeCom, auth.ProviderOIDC} {
		t.Run(provider, func(t *testing.T) {
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			desk := func(cfg app.Config) *app.App {
				t.Helper()
				a, err := app.New(cfg)
				check(err)
				a.Mesh.SetSTUNServer(stun.Addr)
				st, err := a.Settings()
				check(err)
				st.Remote.SignalURL = sig.URL
				check(a.SaveSettings(st))
				check(a.Mesh.Start(ctx))
				return a
			}
			config := func() app.Config {
				return app.Config{DataDir: t.TempDir(), Secrets: newMemSecrets(), MeshListenAddr: "[::1]:0"}
			}
			cfg := config()
			a := desk(cfg)
			defer func() { a.Close() }()
			b := desk(config())
			defer b.Close()
			login := func(a *app.App, prefix string) (*auth.AccountBinding, error) {
				t.Helper()
				raw := make([]byte, 24)
				_, e := rand.Read(raw)
				check(e)
				token := prefix + hex.EncodeToString(raw)
				req := auth.LoginRequest{Provider: provider, AccessToken: token}
				if provider == auth.ProviderOIDC {
					req.Issuer = "https://id.example.test"
				}
				if provider == auth.ProviderWeCom {
					req.ClientID = "corp"
					req.AuthCode = token
					req.AccessToken = ""
				}
				binding, err := a.Mesh.BindAccount(ctx, req, false, true)
				if err == nil {
					if !binding.AutoTrustSameAccount || binding.Claim.Attestation == nil || !a.Mesh.GroupSecretReady() || !a.Mesh.PunchEnabled() {
						t.Fatal("login did not activate attested, automatic outside discovery")
					}
					saved, e := os.ReadFile(a.Layout.MeshAuth())
					check(e)
					if bytes.Contains(saved, []byte(token)) || binding.Claim.ProofToken != "" {
						t.Fatal("credential retained")
					}
				}
				return binding, err
			}
			if provider == auth.ProviderGitHub {
				sh := shell.New(a)
				sh.Load()
				win := ui.NewTester(sh.View, 1280, 3000)
				win.Frame()
				outOfSettings(win)
				for _, label := range []string{"切换设备", "配对与管理设备…", "账号绑定", "更多 / 企业自建", "GitHub", "Google", "企业微信", "飞书", "自定义 OIDC"} {
					check(win.Click(label))
					win.Frame()
					win.Frame()
					if win.HasText("信任口令") || win.HasText("互信口令") {
						t.Fatal("passphrase prompt in " + label)
					}
				}
				// What signing in does shows on the buttons that do it.
				// Each can be used once its field is filled in.
				for _, b := range [][2]string{{"OAuth Client ID（浏览器登录）", "浏览器 OAuth 登录"}, {"Access Token（快速验证）", "验证令牌并绑定"}} {
					check(win.Click(b[0]))
					win.Type("test")
					win.Frame()
					label := b[1]
					r, ok := win.Find(label)
					if !ok {
						t.Fatalf("no %s in %v", label, win.Texts())
					}
					win.Move(r.X+r.W/2, r.Y+r.H/2)
					win.Frame()
					win.Advance(2 * time.Second)
					win.Frame()
					if !win.HasText("登录后通过 Alcove 服务自动发现同账号电脑") {
						t.Fatalf("missing sign-in notice on %s: %v", label, win.Texts())
					}
					win.Move(1, 1)
					win.Advance(2 * time.Second)
					win.Frame()
				}
				report.step("设备页", nil, "逐个点击五种第三方登录入口，均不要求信任口令。")
			}
			first, err := login(a, "")
			check(err)
			second, err := login(b, "")
			check(err)
			if first.AccountKey != second.AccountKey {
				t.Fatal("distinct logins of one account did not converge")
			}
			connected := func(x, y *app.App) bool {
				list, e := x.Mesh.PeerStatuses()
				return e == nil && len(list) == 1 && list[0].Peer.DeviceID == y.Identity.ID && list[0].Connected && list[0].Inbound
			}
			ready := func() bool { return connected(a, b) && connected(b, a) }
			check(waitFor(ready, 12*time.Second))
			for _, x := range []*app.App{a, b} {
				peers, e := x.Mesh.PeerStatuses()
				check(e)
				if peers[0].Transport != mesh.TransportPunched && peers[0].Transport != mesh.TransportAlcoveRelay {
					t.Fatal("did not use outside discovery")
				}
				rc, e := x.Mesh.Connect(ctx, peers[0].Peer.DeviceID)
				check(e)
				var snap mesh.Snapshot
				check(rc.Call(ctx, mesh.MethodSnapshot, nil, &snap))
				if snap.Device.DeviceID != peers[0].Peer.DeviceID {
					t.Fatal("wrong peer")
				}
			}
			if _, e := auth.FetchEmailGroupSecrets(ctx, first.Claim.Attestation, a.Mesh.PrivateKey, http.DefaultClient); e != nil {
				t.Fatal(e)
			}
			if _, e := auth.FetchEmailGroupSecrets(ctx, first.Claim.Attestation, b.Mesh.PrivateKey, http.DefaultClient); e == nil {
				t.Fatal("another device refreshed a stolen grant")
			}
			if provider == auth.ProviderGitHub {
				other := desk(config())
				defer other.Close()
				if _, err = login(other, "invalid"); err == nil {
					t.Fatal("accepted an invalid credential")
				}
				third, e := login(other, "different")
				check(e)
				if third.AccountKey == first.AccountKey {
					t.Fatal("mixed accounts with the same display name")
				}
				a.Close()
				a = desk(cfg)
				check(waitFor(ready, 12*time.Second))
				if ps, e := other.Mesh.PeerStatuses(); e != nil || len(ps) != 0 {
					t.Fatal("unrelated desktop joined")
				}
				st, e := a.Settings()
				check(e)
				st.Remote.AccountLocalOnly = true
				check(a.SaveSettings(st))
				if a.Mesh.PunchEnabled() {
					t.Fatal("explicit local-only setting ignored")
				}
				a.Close()
				a = desk(cfg)
				if a.Mesh.PunchEnabled() {
					t.Fatal("restart undid local-only setting")
				}
				report.step("GitHub 重启与账号隔离", nil, "拒绝无效授权，区分同名不同账号。重启恢复自动互连，手动关闭外网后重启仍保持关闭。")
			}
			report.step(provider, nil, "不同登录凭据、同一账号，未填口令、未手动调整外网开关，自动连接并双向读取快照。设备证明可刷新，另一台电脑不能代用。")
		})
	}
	if !t.Failed() {
		report.write(fmt.Sprintf("%s/%s · 本机隔离实例与协调服务，Node 运行认证 Worker，第三方接口由本地测试服务模拟。go test -race -tags e2e ./e2e -run '^TestFederatedMesh$' -count=1", runtime.GOOS, runtime.GOARCH))
	}
}

func localAccountIssuer(t *testing.T, feishu string) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	_, file, _, _ := runtime.Caller(0)
	node := os.Getenv("ALCOVE_E2E_NODE")
	if node == "" {
		node = "node"
	}
	cmd := exec.CommandContext(ctx, node, filepath.Join(filepath.Dir(file), "federated-issuer.mjs"), feishu)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); _ = cmd.Wait() })
	var svc struct{ Endpoint, Pub string }
	if err = json.NewDecoder(out).Decode(&svc); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ALCOVE_AUTH_ENDPOINT", svc.Endpoint)
	t.Setenv("ALCOVE_AUTH_PUBKEY", svc.Pub)
}
