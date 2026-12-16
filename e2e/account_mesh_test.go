//go:build e2e

package e2e

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/auth"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/relay"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/signaltest"
	"github.com/yiyiSmallti/precinct-alcove/internal/shell"
)

// TestAccountMesh signs into isolated desktops. No pairing, list, discovery
// or Connect call may be needed to bring up either direction. A late join,
// a restart with a changed port, revocation and an unrelated account must
// not strand peers, reset local roles or grant unintended access.
func TestAccountMesh(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	var issuer string
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/.well-known/alcove-auth.json":
			json.NewEncoder(w).Encode(map[string]any{"publicKey": pub})
		case "/v1/email/verify":
			var body struct{ Email, DeviceID, DevicePubKey string }
			if json.NewDecoder(req.Body).Decode(&body) != nil {
				w.WriteHeader(400)
				return
			}
			key := auth.AccountKeyFor(auth.ProviderEmail, issuer, body.Email)
			now := time.Now().Unix()
			a := &auth.DeviceAttestation{Issuer: issuer, Email: body.Email, AccountKey: key, DeviceID: body.DeviceID, DevicePubKey: body.DevicePubKey, IssuedAt: now, ExpiresAt: now + 3600}
			a.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, auth.AttestationPayload(a)))
			mac := hmac.New(sha256.New, priv.Seed())
			mac.Write([]byte(key))
			g := auth.EmailGroupSecret{Kid: "local", Secret: mac.Sum(nil), IssuedAt: now}
			g.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, auth.EmailGroupPayload(issuer, key, body.DeviceID, body.DevicePubKey, g)))
			json.NewEncoder(w).Encode(map[string]any{"issuer": issuer, "email": body.Email, "accountKey": key, "attestation": a, "groupSecrets": []auth.EmailGroupSecret{g}})
		default:
			http.NotFound(w, req)
		}
	}))
	defer idp.Close()
	issuer = idp.URL
	r := &report{t: t, title: "同账号电脑自动互连", file: "account-mesh.md"}
	for _, mode := range []string{"LAN", "Group", "Relay"} {
		t.Run(mode, func(t *testing.T) {
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			ctx := t.Context()
			var signal, stunAddr, relayAddr string
			switch mode {
			case "Group":
				sig := signaltest.Start()
				t.Cleanup(sig.Close)
				stun, err := signaltest.StartSTUN()
				check(err)
				t.Cleanup(stun.Close)
				signal, stunAddr = sig.URL, stun.Addr
			case "Relay":
				ln, err := net.Listen("tcp", "127.0.0.1:0")
				check(err)
				rs := relay.NewServer()
				go rs.Serve(ln)
				t.Cleanup(func() { _ = rs.Close() })
				relayAddr = ln.Addr().String()
			}
			newDesk := func() app.Config {
				addr := "-"
				switch mode {
				case "LAN":
					addr = "127.0.0.1:0"
				case "Group":
					// Bind punch sockets to loopback, independent of host VPN
					// routing, with no IPv4 LAN announcement available.
					addr = "[::1]:0"
				}
				return app.Config{DataDir: t.TempDir(), Secrets: newMemSecrets(), MeshListenAddr: addr}
			}
			start := func(cfg app.Config, name, email string, auto bool) *app.App {
				t.Helper()
				d, err := app.New(cfg)
				check(err)
				d.Identity.Device = name
				if signal != "" {
					d.Mesh.SetSTUNServer(stunAddr)
					d.Mesh.ConfigureNetwork(false, false, signal)
				} else {
					d.Mesh.ConfigurePunch(false, "")
				}
				check(d.Mesh.Start(ctx))
				if relayAddr != "" {
					d.Mesh.Configure(ctx, true, relayAddr)
				}
				if email != "" {
					_, err = d.Mesh.BindAccount(ctx, auth.LoginRequest{Provider: auth.ProviderEmail, Issuer: issuer, Email: email, EmailCode: fmt.Sprint(time.Now().UnixNano() % 1000000)}, false, auto)
					check(err)
				}
				return d
			}
			const owner = "owner@example.test"
			a := start(newDesk(), "Desk-A", owner, true)
			defer a.Close()
			var window *ui.Tester
			if mode == "LAN" {
				sh := shell.New(a)
				sh.Load()
				window = ui.NewTester(sh.View, 1280, 1400)
				window.Frame()
				outOfSettings(window)
				check(window.Click("切换设备"))
				window.Frame()
			}
			bCfg := newDesk()
			b := start(bCfg, "Desk-B", owner, true)
			defer func() { b.Close() }()
			connected := func(d *app.App, others ...*app.App) bool {
				ps, err := d.Mesh.PeerStatuses()
				if err != nil || len(ps) != len(others) {
					return false
				}
				for _, other := range others {
					found := false
					for _, p := range ps {
						if p.Peer.DeviceID == other.Identity.ID && p.Connected && p.Inbound {
							found = true
						}
					}
					if !found {
						return false
					}
				}
				return true
			}
			await := func(label string, cond func() bool) {
				t.Helper()
				if waitFor(cond, 15*time.Second) != nil {
					for _, d := range []*app.App{a, b} {
						ps, _ := d.Mesh.PeerStatuses()
						t.Logf("%s: %d peers, group %s", d.Identity.Device, len(ps), d.Mesh.PunchStatus().Group)
						for _, p := range ps {
							t.Logf("%s outbound=%t inbound=%t transport=%s", p.Peer.DeviceName, p.Connected, p.Inbound, p.Transport)
						}
					}
					t.Fatal(label)
				}
			}
			await("sign-in", func() bool { return connected(a, b) && connected(b, a) })
			other := start(newDesk(), "Unrelated", "other@example.test", true)
			defer other.Close()
			if mode == "LAN" {
				// One machine also has a relay. Its LAN neighbors do not.
				ln, err := net.Listen("tcp", "127.0.0.1:0")
				check(err)
				rs := relay.NewServer()
				go rs.Serve(ln)
				t.Cleanup(func() { _ = rs.Close() })
				relayAddr = ln.Addr().String()
			}
			c := start(newDesk(), "Late-C", owner, true)
			if mode == "LAN" {
				relayAddr = ""
			}
			defer c.Close()
			full := func() bool { return connected(a, b, c) && connected(b, a, c) && connected(c, a, b) && connected(other) }
			await("late join", full)
			if window != nil {
				// The menu was open before the other computers signed in.
				check(waitFor(func() bool {
					window.Frame()
					return window.HasText("Desk-B") && window.HasText("Late-C") && window.HasText("双向连接") && !window.HasText("Unrelated")
				}, 3*time.Second))
				check(window.Click("配对与管理设备…"))
				window.Frame()
				window.Frame()
				if !window.HasText("自动互连已开启") {
					t.Fatal("missing automatic discovery status")
				}
				r.step("侧栏与设备页", nil, "侧栏打开时另外两台电脑陆续登录，列表自动出现两台同账号电脑，设备页显示自动互连已开启。")
			}
			for _, from := range []*app.App{a, b, c} {
				ps, err := from.Mesh.PeerStatuses()
				check(err)
				for _, p := range ps {
					want := map[string]string{"LAN": mesh.TransportDirect, "Group": mesh.TransportPunched, "Relay": mesh.TransportRelay}[mode]
					if p.Transport != want {
						t.Fatalf("got transport %s, want %s", p.Transport, want)
					}
					rc, err := from.Mesh.Connect(ctx, p.Peer.DeviceID)
					check(err)
					var snap mesh.Snapshot
					if err := rc.Call(ctx, mesh.MethodSnapshot, nil, &snap); err != nil {
						t.Fatalf("snapshot %s -> %s: %v", from.Identity.Device, p.Peer.DeviceName, err)
					}
					if snap.Device.DeviceID != p.Peer.DeviceID {
						t.Fatal("wrong desktop")
					}
				}
			}
			check(a.Mesh.SetPeerRole(b.Identity.ID, mesh.RoleReadOnly))
			id := b.Identity.ID
			b.Close()
			b = start(bCfg, "Desk-B", "", true)
			if b.Identity.ID != id {
				t.Fatal("lost persistent identity")
			}
			await("restart", full)
			if p, ok, err := a.Mesh.Peers.Get(id); err != nil || !ok || p.Role != mesh.RoleReadOnly {
				t.Fatal("role reset")
			}
			check(a.Mesh.RevokePeer(id))
			b.Close()
			b = start(bCfg, "Desk-B", "", true)
			await("reconnect to C only", func() bool { return connected(c, a, b) && connected(a, c) })
			if !a.Mesh.Peers.IsRevoked(id) || !connected(other) {
				t.Fatal("revocation or account isolation lost")
			}
			check(c.Mesh.UnbindAccount())
			late := start(newDesk(), "Late-D", owner, true)
			defer late.Close()
			await("after unbind", func() bool { return connected(late, a, b) && connected(other) })
			path := map[string]string{"LAN": "局域网直连（含单端配置中继）", "Group": "账号目录与 QUIC 打洞", "Relay": "自建中继（无直连监听）"}[mode]
			r.step(path, nil, "同账号登录和第三台上线自动互连，六向快照核验通过。重启保留只读，撤销后不恢复，解绑后不关联新设备，其他账号隔离。")
		})
	}
	if !t.Failed() {
		r.write(fmt.Sprintf("%s/%s · 隔离数据目录，本地签名邮箱认证服务、组播、协调服务与中继。go test -race -tags e2e ./e2e -run '^TestAccountMesh$' -count=1", runtime.GOOS, runtime.GOARCH))
	}
}
