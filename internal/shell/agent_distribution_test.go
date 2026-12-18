package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

func distributionHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, key := range strings.Fields("XDG_CONFIG_HOME CLAUDE_CONFIG_DIR CODEX_HOME CURSOR_CONFIG_DIR OPENCODE_CONFIG_DIR OPENCODE_CONFIG PI_CODING_AGENT_DIR COPILOT_HOME GROK_HOME FACTORY_HOME_OVERRIDE") {
		t.Setenv(key, "")
	}
	return home
}

func TestAgentMCPDistributionPage(t *testing.T) {
	home := distributionHome(t)
	s, tt := newShell(t)
	if err := s.App.AddMCPServer(app.MCPServer{Name: "demo", Command: "echo"}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.page = pageMCP
	s.mcp.sel = "demo"
	s.mu.Unlock()
	until(t, tt, s, func() bool { return s.mcp.loaded })
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v %v", label, err, tt.Texts())
		}
		tt.Frame()
	}
	click("分发或撤回")
	ready := func() bool { return s.mcp.distribution != nil && !s.mcp.distribution.busy }
	until(t, tt, s, ready)
	path := filepath.Join(home, ".claude.json")
	click("选择 Claude · 写入")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("changed before confirmation")
	}
	click("确认修改配置（1）")
	until(t, tt, s, ready)
	b, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(b), app.MCPBridgeFlag) {
		t.Fatalf("%v %s %v", err, b, tt.Texts())
	}
	click("选择 Claude · 已分发，勾选撤回")
	click("确认修改配置（1）")
	until(t, tt, s, ready)
	b, err = os.ReadFile(path)
	if err != nil || strings.Contains(string(b), "demo") {
		t.Fatalf("%v %s %v", err, b, tt.Texts())
	}
}

func TestAgentSkillDistributionPage(t *testing.T) {
	home := distributionHome(t)
	src := filepath.Join(home, ".codex", "skills", "local")
	if err := os.MkdirAll(src, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "SKILL.md"), []byte("---\nname: local\n---\nreview"), 0600); err != nil {
		t.Fatal(err)
	}
	s, tt := newShell(t)
	s.mu.Lock()
	s.page = pageSkills
	s.mu.Unlock()
	until(t, tt, s, func() bool { return s.skills.loaded })
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v %v", label, err, tt.Texts())
		}
		tt.Frame()
	}
	ready := func() bool { return s.skills.distribution != nil && !s.skills.distribution.busy }
	click("更多操作")
	click("分发与 Git")
	until(t, tt, s, ready)
	click("安装或导出")
	until(t, tt, s, ready)
	click("选择 Claude")
	dst := filepath.Join(home, ".claude", "skills", "local", "SKILL.md")
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatal("installed before confirmation")
	}
	click("确认安装（1）")
	until(t, tt, s, ready)
	b, err := os.ReadFile(dst)
	if err != nil || !strings.Contains(string(b), "review") {
		t.Fatalf("%v %s %v", err, b, tt.Texts())
	}
}

func TestMCPCatalogPage(t *testing.T) {
	distributionHome(t)
	s, tt := newShell(t)
	if err := s.App.AddMCPServer(app.MCPServer{Name: "linear", Type: app.MCPHTTP, URL: "https://mcp.linear.app/mcp"}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.page = pageMCP
	s.mu.Unlock()
	until(t, tt, s, func() bool { return s.mcp.loaded })
	for _, label := range []string{"添加", "常用服务"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(label, err, tt.Texts())
		}
		tt.Frame()
	}
	texts := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(texts, "已添加") || !strings.Contains(texts, "Sentry") {
		t.Fatal(texts)
	}
	// GitHub takes a token: its form opens, filled in, and nothing is saved.
	if err := tt.Click("添加 GitHub"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Frame()
	s.mu.Lock()
	f := s.mcp.form
	s.mu.Unlock()
	if f == nil || f.name != "github" || len(f.headers) != 1 || !f.headers[0].secret {
		t.Fatalf("%+v", f)
	}
	list, err := s.App.MCPServers("")
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
}

func TestAgentSkillRemovalAsksFirst(t *testing.T) {
	home := distributionHome(t)
	dir := filepath.Join(home, ".codex", "skills", "local")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: local\n---\nreview"), 0600); err != nil {
		t.Fatal(err)
	}
	s, tt := newShell(t)
	s.mu.Lock()
	s.page = pageSkills
	s.mu.Unlock()
	until(t, tt, s, func() bool { return s.skills.loaded })
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v %v", label, err, tt.Texts())
		}
		tt.Frame()
	}
	ready := func() bool { return s.skills.distribution != nil && !s.skills.distribution.busy }
	click("更多操作")
	click("分发与 Git")
	until(t, tt, s, ready)
	click("移除 Codex · local")
	if _, err := os.Stat(dir); err != nil {
		t.Fatal("removed before confirmation")
	}
	click("确认移除 Codex · local")
	until(t, tt, s, ready)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("not removed", tt.Texts())
	}
}
