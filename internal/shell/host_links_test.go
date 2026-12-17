package shell

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/hostlink"
)

func TestLinkedHostSettings(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("do not enumerate real WSL distros")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".ssh")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config"), []byte("Host staging\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s, tt := newShell(t)
	tt.SetSize(1250, 1000)
	s.mu.Lock()
	s.page, s.prefs.tab = PageSettings, tabDevices
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("读取主机列表"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	until(t, tt, s, func() bool { return !s.links.scanning })
	if !tt.HasText("SSH · staging") || !tt.HasText("连接并新建任务") {
		t.Fatal(tt.Texts())
	}
	s.mu.Lock()
	s.links.ports = "L:8080:localhost:80"
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("保存转发"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	got, err := s.forwardStore().Load(hostlink.Target{Kind: "ssh", Name: "staging"})
	if err != nil || got != "L:8080:localhost:80" {
		t.Fatal(got, err)
	}
}
