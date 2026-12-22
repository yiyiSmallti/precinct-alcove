package shell

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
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
	s.links.listen, s.links.dest = "8080", "localhost:80"
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("添加转发"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("本机 8080 → 远端 localhost:80") {
		t.Fatal(tt.Texts())
	}
	got, err := s.forwardStore().Load(hostlink.Target{Kind: "ssh", Name: "staging"})
	if err != nil || got != "L:8080:localhost:80" {
		t.Fatal(got, err)
	}
	if err := tt.Click("移除转发 本机 8080 → 远端 localhost:80"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.forwardStore().Load(hostlink.Target{Kind: "ssh", Name: "staging"}); err != nil || got != "" {
		t.Fatal(got, err)
	}
}

// shellSSH puts a fake ssh first on PATH.
func shellSSH(t *testing.T, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ssh")
	}
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte("#!/bin/sh\n[ \"$1\" = -G ] && exit 0\n"+script), 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

// Connected hosts come back at the next start with their forwards; one that
// needs the user says so once and stays remembered.
func TestRestoreHostLinks(t *testing.T) {
	dir := shellSSH(t, `printf '%s\n' "$@" > "$HOME/args"
echo 'dev: Permission denied (publickey).' >&2
exit 255`)
	s, tt := newShell(t)
	dev := hostlink.Target{Kind: "ssh", Name: "dev"}
	store := s.forwardStore()
	if err := store.Save(dev, "L:8080:localhost:80"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetConnected(dev, true); err != nil {
		t.Fatal(err)
	}
	s.RestoreHostLinks()
	until(t, tt, s, func() bool {
		return strings.Contains(s.links.message, "Permission denied") && len(s.links.sessions) == 0
	})
	if b, _ := os.ReadFile(filepath.Join(dir, "args")); !strings.Contains(string(b), "127.0.0.1:8080:localhost:80") {
		t.Fatal(string(b))
	}
	if list, err := store.Connected(); err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
}

// The first contact's fingerprint is shown, and only the user's yes is passed
// on to ssh.
func TestHostKeyQuestion(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1250, 1000)
	dev := hostlink.Target{Kind: "ssh", Name: "dev"}
	session := &linkedHost{cancel: func() {}, status: "正在连接…"}
	s.mu.Lock()
	s.page, s.prefs.tab = PageSettings, tabDevices
	s.links.sessions = map[hostlink.Target]*linkedHost{dev: session}
	s.mu.Unlock()
	for click, want := range map[string]string{"信任并连接": "yes", "取消验证": "no"} {
		got := make(chan string, 1)
		go func() {
			v, _ := s.hostAskpass(dev, session)(t.Context(), hostlink.Prompt{Mode: hostlink.HostKey, Text: "ED25519 key fingerprint is SHA256:abc."})
			got <- v
		}()
		until(t, tt, s, func() bool { return session.prompt != nil })
		tt.Frame()
		if !tt.HasText("ED25519 key fingerprint is SHA256:abc.") {
			t.Fatal(tt.Texts())
		}
		if err := tt.Click(click); err != nil {
			t.Fatal(err)
		}
		if v := <-got; v != want {
			t.Fatal(click, v)
		}
		until(t, tt, s, func() bool { return session.prompt == nil })
	}
}

// A host that stayed out of reach keeps its row: the network's return, or the
// user, has it tried again.
func TestHostLinkWaitsForNetwork(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1250, 1000)
	dev := hostlink.Target{Kind: "ssh", Name: "dev"}
	session := &linkedHost{cancel: func() {}, status: "连不上", stuck: true, wake: make(chan struct{}, 1)}
	s.mu.Lock()
	s.page, s.prefs.tab = PageSettings, tabDevices
	s.links.sessions = map[hostlink.Target]*linkedHost{dev: session}
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("立即重连") {
		t.Fatal(tt.Texts())
	}
	s.WakeHostLinks()
	s.WakeHostLinks() // signals come in bursts
	until(t, tt, s, func() bool { return len(session.wake) == 1 })
	shellSSH(t, `echo 'dev: Permission denied (publickey).' >&2
exit 255`)
	if err := tt.Click("立即重连"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return strings.Contains(s.links.message, "Permission denied") })
}
