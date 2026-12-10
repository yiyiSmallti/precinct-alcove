package shell

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// 设置 › 设备: hole punching is off by default and a pairing code says it
// is for the local network; turning it on shows what the service sees and
// saves only once agreed; the pairing code then says the phone punches.
func TestPunchConsentAndPairingGate(t *testing.T) {
	a, err := app.New(app.Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	s := New(a)
	defer s.saves.pending.Wait()
	s.mu.Lock()
	s.page, s.prefs.tab = PageSettings, tabDevices
	s.mu.Unlock()
	tt := ui.NewTester(s.View, 1280, 2400)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("通过 Alcove 服务从外网连接") {
		t.Fatalf("no punch switch: %v", tt.Texts())
	}
	if err := tt.Click("生成配对码"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(pairReachNote(a.Mesh)) || a.Mesh.OutsideReachable() {
		t.Fatal("a pairing code made with punching off does not say it is for the local network")
	}

	// The switch sits just above its hint.
	hint, ok := tt.Find("默认关闭。打开后，手机在外面也能连这台电脑：先打洞直连，内容不经过任何服务器；打不通时经 Alcove 服务（在 Cloudflare 上）转发端到端加密的数据。")
	if !ok {
		t.Fatalf("no hint: %v", tt.Texts())
	}
	tt.ClickAt(hint.X+12, hint.Y-14)
	tt.Frame()
	if !tt.HasText("打开前请看一下") || !tt.HasText(mesh.PunchConsentText) {
		t.Fatalf("turning the switch on did not show the consent: %v", tt.Texts())
	}
	if st, _ := a.Settings(); st.Remote.Punch || a.Mesh.PunchEnabled() {
		t.Fatal("punching turned on before the user agreed")
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("打开前请看一下") {
		t.Fatal("cancel left the consent open")
	}
	tt.ClickAt(hint.X+12, hint.Y-14)
	tt.Frame()
	if err := tt.Click("同意并打开"); err != nil {
		t.Fatal(err)
	}
	s.saves.pending.Wait()
	tt.Frame()
	if st, _ := a.Settings(); !st.Remote.Punch || !a.Mesh.PunchEnabled() {
		t.Fatal("agreeing did not turn punching on")
	}
	if err := tt.Click("生成配对码"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(pairReachNote(a.Mesh)) || !a.Mesh.OutsideReachable() {
		t.Fatal("the pairing note does not follow the switch")
	}
	code := s.remote.pairCode
	inv, err := mesh.DecodeInvite(code)
	if err != nil || inv.Signal != mesh.DefaultSignalURL {
		t.Fatalf("pairing code signal %q (%v)", inv.Signal, err)
	}
	if !tt.HasText("协调服务地址") {
		t.Fatal("no service address once on")
	}
}
