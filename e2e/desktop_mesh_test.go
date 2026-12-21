//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/relay"
	"github.com/yiyiSmallti/precinct-alcove/internal/shell"
)

// A computer behind NAT may dial out but have no way back. Check that a
// desktop can switch back over that connection, that a third desktop needs
// its own pairing, and that concurrent calls, pushes and permissions stay
// scoped to the right desktop even when both directions share a stream.
func TestDesktopMesh(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	r := &report{t: t, title: "Alcove 电脑互连", file: "desktop-mesh.md"}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// No Index process or provider credentials are needed to use the mesh.
	desktop := func(name, listen, relayAddr string) *app.App {
		t.Helper()
		d, err := app.New(app.Config{DataDir: t.TempDir(), Secrets: newMemSecrets(), MeshListenAddr: listen})
		check(err)
		t.Cleanup(func() { d.Close() })
		d.Identity.Device = name
		if relayAddr != "" {
			st, err := d.Settings()
			check(err)
			st.Remote.RelayAddr = relayAddr
			check(d.SaveSettings(st))
		}
		check(d.Mesh.Start(context.Background()))
		return d
	}
	a := desktop("Desk-A", "127.0.0.1:0", "")
	b := desktop("Laptop-B", "-", "")
	c := desktop("Desk-C", "127.0.0.1:0", "")
	// Echo the authenticated sender at the receiving plugin boundary.
	c.Mesh.PluginMessages = func(_ context.Context, from mesh.TrustedPeer, _ string, _ json.RawMessage) (json.RawMessage, error) {
		return json.Marshal(from.DeviceID)
	}
	sh := shell.New(a)
	sh.Load()
	win := ui.NewTester(sh.View, 1280, 800)
	win.Frame()
	pair := func(from, to *app.App) *mesh.RemoteClient {
		t.Helper()
		code, _, err := to.Mesh.GeneratePairingCode(time.Minute)
		check(err)
		rc, err := from.Mesh.PairWithCode(ctx, code)
		check(err)
		return rc
	}
	ba := pair(b, a)
	pair(b, c)
	if _, err := c.Mesh.Connect(ctx, a.Identity.ID); err == nil {
		t.Fatal("pairing through a common peer must not grant trust")
	}
	ca := pair(c, a)
	r.step("逐对配对", nil, "B 无监听地址，三端都未配置中继。B 与 A、C 配对后，C 仍需单独与 A 配对。")

	// Use the same sidebar entry a user would click.
	outOfSettings(win)
	check(win.Click("切换设备"))
	check(waitFor(func() bool { win.Frame(); return win.HasText("Laptop-B") && win.HasText("对方已连接") }, 3*time.Second))
	check(win.Click("Laptop-B"))
	if err := waitFor(func() bool { win.Frame(); return sh.ActiveDeviceID() == b.Identity.ID }, 4*time.Second); err != nil {
		_, dialErr := a.Mesh.Connect(ctx, b.Identity.ID)
		t.Fatalf("A could not switch to B through the sidebar: %v", dialErr)
	}
	win.Frame()
	if !win.HasText("远程控制「Laptop-B」") {
		t.Fatal("missing remote banner")
	}
	if !b.Mesh.NotifyPeer(a.Identity.ID, mesh.NotifyTaskAlert, mesh.TaskAlert{ID: "alert-b", Message: "来自 B 的任务提醒"}) {
		t.Fatal("missing reverse subscription")
	}
	check(waitFor(func() bool { win.Frame(); return win.HasText("来自 B 的任务提醒") }, 3*time.Second))
	check(win.Click("关闭"))
	win.Frame()
	if win.HasText("来自 B 的任务提醒") {
		t.Fatal("remote task alert did not dismiss")
	}
	check(win.Click("切回本机"))
	win.Frame()
	if sh.ActiveDeviceID() != "" {
		t.Fatal("did not return to A")
	}
	outOfSettings(win)
	check(win.Click("切换设备"))
	check(waitFor(func() bool { win.Frame(); return win.HasText("双向连接") }, 3*time.Second))
	r.step("侧栏切换与通知", nil, "A 从设备菜单切换到 B，收到 B 的任务提醒，切回本机后菜单显示双向连接。")

	desks := []*app.App{a, b, c}
	t.Run("simultaneous", func(t *testing.T) {
		for _, from := range desks {
			for _, to := range desks {
				if from == to {
					continue
				}
				t.Run(from.Identity.Device+"-to-"+to.Identity.Device, func(t *testing.T) {
					t.Parallel()
					rc, err := from.Mesh.Connect(ctx, to.Identity.ID)
					if err != nil {
						t.Fatal(err)
					}
					var snap mesh.Snapshot
					if err := rc.Call(ctx, mesh.MethodSnapshot, nil, &snap); err != nil || snap.Device.DeviceID != to.Identity.ID {
						t.Fatalf("wrong snapshot %q: %v", snap.Device.DeviceName, err)
					}
				})
			}
		}
	})
	if t.Failed() {
		return
	}
	r.step("并发互连", nil, "三台电脑同时向另外两台读取快照，六个方向返回的设备身份均正确。")
	ab, err := a.Mesh.Connect(ctx, b.Identity.ID)
	check(err)
	check(b.Mesh.SetPeerRole(a.Identity.ID, mesh.RoleReadOnly))
	if err := ab.Call(ctx, mesh.MethodSoulSave, mesh.SoulSaveRequest{Text: "blocked"}, nil); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("reverse write should be read-only: %v", err)
	}
	var snap mesh.Snapshot
	check(ab.Call(ctx, mesh.MethodSnapshot, nil, &snap))
	if snap.Role != mesh.RoleReadOnly {
		t.Fatal("stale role")
	}
	check(ba.Call(ctx, mesh.MethodSoulSave, mesh.SoulSaveRequest{Text: "from B"}, nil))
	check(b.Mesh.SetPeerRole(a.Identity.ID, mesh.RoleFull))
	check(ab.Call(ctx, mesh.MethodSoulSave, mesh.SoulSaveRequest{Text: "from A"}, nil))
	soul, err := b.Personal.Soul()
	check(err)
	if strings.TrimSpace(soul.Raw) != "from A" {
		t.Fatal("reverse write missed B")
	}
	r.step("独立权限", nil, "B 将 A 设为只读，A 能读取但不能写入 B，B 仍能写入 A。恢复完全控制后 A 能写入 B。")
	waitClosed := func(rc *mesh.RemoteClient) {
		t.Helper()
		select {
		case <-rc.Done():
		case <-time.After(3 * time.Second):
			t.Fatal("session stayed open")
		}
	}
	b.Mesh.Configure(ctx, false, "")
	waitClosed(ab)
	waitClosed(ba)
	ba, err = b.Mesh.Connect(ctx, a.Identity.ID)
	check(err)
	check(ba.Call(ctx, mesh.MethodSnapshot, nil, nil))
	if rc, err := a.Mesh.Connect(ctx, b.Identity.ID); err == nil && rc.Call(ctx, mesh.MethodSnapshot, nil, nil) == nil {
		t.Fatal("reverse access with remote control disabled")
	}
	b.Mesh.Configure(ctx, true, "")
	ab, err = a.Mesh.Connect(ctx, b.Identity.ID)
	check(err)
	check(ab.Call(ctx, mesh.MethodSnapshot, nil, nil))
	check(b.Mesh.RevokePeer(a.Identity.ID))
	waitClosed(ab)
	waitClosed(ba)
	if _, err := b.Mesh.Connect(ctx, a.Identity.ID); err == nil {
		t.Fatal("revoked peer reconnected")
	}
	r.step("停用和撤销", nil, "B 停用远控后仍可主动连接 A，A 不能反向访问。恢复后重新互连，B 撤销信任立即断开双向连接。")
	// A plugin may still use a dedicated channel when the peer declines
	// reverse control. That channel must not grant access to snapshots.
	ac, err := a.Mesh.Connect(ctx, c.Identity.ID)
	check(err)
	c.Mesh.Configure(ctx, false, "")
	waitClosed(ca)
	waitClosed(ac)
	ca, err = c.Mesh.Connect(ctx, a.Identity.ID)
	check(err)
	check(ca.Call(ctx, mesh.MethodSnapshot, nil, nil))
	if _, err := a.Mesh.Connect(ctx, c.Identity.ID); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("expected C to deny reverse control: %v", err)
	}
	reply, err := a.Mesh.SendPluginMessage(ctx, c.Identity.ID, "echo", json.RawMessage(`{}`))
	check(err)
	var sender string
	check(json.Unmarshal(reply, &sender))
	if sender != a.Identity.ID {
		t.Fatal("plugin received the wrong sender")
	}
	ac, err = a.Mesh.Connect(ctx, c.Identity.ID)
	check(err)
	if err := ac.Call(ctx, mesh.MethodSnapshot, nil, nil); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("plugin channel bypassed remote control setting: %v", err)
	}
	r.step("插件消息", nil, "C 关闭远控后主动连接 A。A 的插件消息仍能到达 C 的接收回调，但同一通道不能读取 C 的快照。")

	// Two relay-only computers must keep the relay restrictions even on
	// the reverse stream. Only the target registers with the relay.
	srv := relay.NewServer()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	check(err)
	go srv.Serve(ln)
	t.Cleanup(func() { _ = srv.Close() })
	target := desktop("Relay-Desk", "-", ln.Addr().String())
	check(waitFor(target.Mesh.RelayConnected, 3*time.Second))
	forward := pair(b, target)
	back, err := target.Mesh.Connect(ctx, b.Identity.ID)
	check(err)
	if forward.Transport != mesh.TransportRelay || back.Transport != mesh.TransportRelay {
		t.Fatal("lost relay transport")
	}
	check(back.Call(ctx, mesh.MethodSnapshot, nil, &snap))
	if snap.Device.DeviceID != b.Identity.ID {
		t.Fatal("wrong relay peer")
	}
	var relayScreens mesh.ScreenListResponse
	if err := back.Call(ctx, mesh.MethodScreenList, nil, &relayScreens); err != nil {
		t.Fatalf("relay rejected remote desktop RPC: %v", err)
	}
	r.step("中继互连", nil, "B 仅向第四个实例发起中继连接，对方能反向读取 B 的快照，并能通过中继访问远程桌面 RPC。")
	r.write(fmt.Sprintf("%s/%s · 四个独立数据目录，本机 TCP 和本地中继 · go test -tags e2e ./e2e -run '^TestDesktopMesh$' -count=1", runtime.GOOS, runtime.GOARCH))
}
