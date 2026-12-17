package shell

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBotRemovalDialog(t *testing.T) {
	s, tt := newShell(t)
	offSettings(s)
	tt.SetSize(1380, 900)
	autoBot(t, s, "helper", "小助手")
	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.bots.loading })
	openBotPage(s, "maker")
	until(t, tt, s, func() bool { return !s.bots.loading })
	if tt.HasText("删除助手…") {
		t.Fatal("built-in bot has a removal button")
	}
	openBotPage(s, "helper")
	until(t, tt, s, func() bool { return !s.bots.loading })
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %s: %v, %v", label, err, tt.Texts())
		}
		tt.Frame()
	}
	click("删除助手…")
	click("同时删除记忆")
	shot(t, tt, "bot-removal")
	if !tt.HasText("无法撤销") {
		t.Fatalf("missing warning: %v", tt.Texts())
	}
	click("取消")
	if _, err := s.App.Bots.Get("helper"); err != nil {
		t.Fatal(err)
	}
	if err := tt.RightClick("小助手"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	click("删除助手…")
	if tt.HasText("无法撤销") || !tt.HasText("保留在本机") {
		t.Fatalf("memory deletion carried over after cancel: %v", tt.Texts())
	}
	click("确认删除")
	until(t, tt, s, func() bool { return s.bots.removal == nil && !s.bots.loading })
	page := botPage(s.App.Identity.ID, "helper")
	if _, ok := s.contact(page); ok || s.page == page || s.bots.chats[page] != nil {
		t.Fatal("deleted bot still open or listed")
	}
	dirs, err := filepath.Glob(filepath.Join(s.App.Bots.Dir, ".removed-helper-*"))
	if err != nil || len(dirs) != 1 {
		t.Fatalf("expected bot archive: %v %v", dirs, err)
	}
	if _, err := os.Stat(filepath.Join(dirs[0], "memory")); err != nil {
		t.Fatal(err)
	}
}
