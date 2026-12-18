package shell

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/paths"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/auth"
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
	if err := tt.Click("快速配对"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("生成配对码"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(pairReachNote(a.Mesh)) || a.Mesh.OutsideReachable() {
		t.Fatal("a pairing code made with punching off does not say it is for the local network")
	}

	// The switch sits at the right end of its row.
	turnOn := func() {
		t.Helper()
		r, ok := tt.Find("通过 Alcove 服务从外网连接")
		if !ok {
			t.Fatalf("no punch switch: %v", tt.Texts())
		}
		for x := float32(1270); x > r.X+r.W; x -= 4 {
			tt.ClickAt(x, r.Y+r.H/2)
			tt.Frame()
			if tt.HasText("打开前请看一下") {
				return
			}
		}
		t.Fatalf("clicking the punch row did not turn it on: %v", tt.Texts())
	}
	turnOn()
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
	turnOn()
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
	if err := tt.Click("网络高级设置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("协调服务地址") {
		t.Fatal("no service address once on")
	}
}

// 设置 › 设备 › 账号绑定 with a Google account: the one way to find the
// account's other computers is「我的其他电脑」right under the account. It
// says a trust passphrase is needed without one; with one and the outside
// switch off, it offers the switch (after the same consent); then the
// search. The self-hosted relay's discovery, which can only fail without a
// relay, is not shown.
func TestGroupSectionUnderAccount(t *testing.T) {
	for _, withPass := range []bool{false, true} {
		dir := t.TempDir()
		b := &auth.AccountBinding{Provider: auth.ProviderGoogle, Issuer: "https://accounts.google.com", Subject: "1",
			Display: "someone", AccountKey: auth.AccountKeyFor(auth.ProviderGoogle, "https://accounts.google.com", "1"), AutoTrustSameAccount: withPass}
		if err := auth.SaveBinding(paths.Layout{Root: dir}.MeshAuth(), b); err != nil {
			t.Fatal(err)
		}
		secrets := &memSecrets{m: map[string][]byte{}}
		if withPass {
			secrets.m["alcove/mesh-account-secret"] = auth.DeriveAccountSecret(b.AccountKey, "pass")
		}
		a, err := app.New(app.Config{DataDir: dir, Secrets: secrets, MeshListenAddr: "-"})
		if err != nil {
			t.Fatal(err)
		}
		s := New(a)
		s.mu.Lock()
		s.page, s.prefs.tab = PageSettings, tabDevices
		s.mu.Unlock()
		tt := ui.NewTester(s.View, 1280, 3200)
		tt.Frame()
		tt.Frame()
		if !tt.HasText("我的其他电脑") || !tt.HasText("someone") {
			t.Fatalf("no group section under the account: %v", tt.Texts())
		}
		for _, legacy := range []string{"经自建中继查找", "经自建中继自动关联", "发现同账号在线设备", "中继服务未连接"} {
			if tt.HasText(legacy) {
				t.Fatalf("relay discovery shown without a relay: %q", legacy)
			}
		}
		if !withPass {
			_, why := a.Mesh.GroupReady()
			if !strings.Contains(why, "信任口令") || !tt.HasText(why) {
				t.Fatalf("no passphrase reason: %q %v", why, tt.Texts())
			}
			if tt.HasText("打开「通过 Alcove 服务从外网连接」") {
				t.Fatal("offered the switch although the passphrase is missing")
			}
			s.saves.pending.Wait()
			a.Close()
			continue
		}
		if err := tt.Click("打开「通过 Alcove 服务从外网连接」"); err != nil {
			t.Fatalf("switch not offered: %v (%v)", err, tt.Texts())
		}
		tt.Frame()
		if !tt.HasText(mesh.PunchConsentText) || a.Mesh.PunchEnabled() {
			t.Fatal("the switch was turned on without the consent")
		}
		if err := tt.Click("同意并打开"); err != nil {
			t.Fatal(err)
		}
		s.saves.pending.Wait()
		tt.Frame()
		tt.Frame()
		if !a.Mesh.PunchEnabled() || !tt.HasText("查找我的其他电脑") {
			t.Fatalf("after agreeing: punch %v, texts %v", a.Mesh.PunchEnabled(), tt.Texts())
		}
		a.Close()
	}
}
