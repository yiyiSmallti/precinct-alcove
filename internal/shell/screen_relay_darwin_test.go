package shell

import "testing"

// Only the explicit test button may probe an address. Exercise the actual
// controls with a disposable data directory and never contact a relay.
func TestScreenRelaySettings(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1160, 1850)
	s.mu.Lock()
	s.page, s.prefs.tab = PageSettings, tabDevices
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		tt.Frame()
	}
	click("远程桌面高速中继")
	if !tt.HasText("专用中继地址") || !tt.HasText("测试连接") {
		t.Fatal("missing relay controls")
	}
	edit := func(addr string) {
		s.mu.Lock()
		s.remote.screenRelay.input = addr
		s.mu.Unlock()
		tt.Frame()
	}
	edit("127.0.0.1:80")
	click("测试连接")
	if !tt.HasText("请填写公网 IPv4 和端口") {
		t.Fatal("local address did not show an error")
	}
	const endpoint = "203.0.113.10:25001"
	edit(endpoint)
	if addr, err := s.App.Mesh.ScreenRelayAddress(); err != nil || addr != "" {
		t.Fatalf("edited address was saved: %q %v", addr, err)
	}
	click("保存")
	if addr, err := s.App.Mesh.ScreenRelayAddress(); err != nil || addr != endpoint {
		t.Fatalf("saved address: %q %v", addr, err)
	}
	if !tt.HasText("已保存，下次连接桌面时生效") {
		t.Fatal("missing save confirmation")
	}
	edit("")
	click("保存")
	if addr, err := s.App.Mesh.ScreenRelayAddress(); err != nil || addr != "" {
		t.Fatalf("disabled address: %q %v", addr, err)
	}
}
