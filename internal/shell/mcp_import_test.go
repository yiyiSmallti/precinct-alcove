package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMCPPasteCommand(t *testing.T) {
	distributionHome(t)
	s, tt := newShell(t)
	s.mu.Lock()
	s.page = pageMCP
	s.mu.Unlock()
	until(t, tt, s, func() bool { return s.mcp.loaded })
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v %v", label, err, tt.Texts())
		}
		tt.Frame()
	}
	click("导入 MCP 服务")
	click("粘贴配置")
	paste := func(text string) {
		s.mu.Lock()
		s.mcp.paste = text
		s.mu.Unlock()
		tt.Frame()
	}
	paste("claude mcp add demo -- npx $X")
	if !tt.HasText("实际的值") {
		t.Fatalf("no reason: %v", tt.Texts())
	}
	paste("claude mcp add demo -e PASS=private -- npx -y srv")
	texts := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(texts, "将添加 demo") || !strings.Contains(texts, "npx -y srv") {
		t.Fatal(texts)
	}
	click("导入配置")
	until(t, tt, s, func() bool { return s.hasMCPServer("demo") })
}

func TestMCPImportProjectAndMove(t *testing.T) {
	home := distributionHome(t)
	claude := filepath.Join(home, ".claude.json")
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(claude, `{"mcpServers":{"mine":{"command":"mine"}}}`)
	dir := t.TempDir()
	write(filepath.Join(dir, ".mcp.json"), `{"mcpServers":{"repo":{"command":"npx","args":["repo-srv"]}}}`)
	s, tt := newShell(t)
	ws, err := s.App.Workspaces.Create("项目", dir)
	if err != nil {
		t.Fatal(err)
	}
	s.reload()
	s.mu.Lock()
	s.focus(ws.ID)
	s.page = pageMCP
	s.mu.Unlock()
	until(t, tt, s, func() bool { return s.mcp.loaded })
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v %v", label, err, tt.Texts())
		}
		tt.Frame()
	}
	ready := func() bool { return s.mcp.distribution != nil && !s.mcp.distribution.busy }
	click("导入 MCP 服务")
	click("从客户端导入")
	until(t, tt, s, ready)
	click("选择 当前项目 · Claude · repo")
	click("选择 Claude · mine")
	click("导入后从原客户端移除")
	click("查看并导入（2）")
	texts := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(texts, "npx repo-srv") || !strings.Contains(texts, claude) {
		t.Fatal(texts)
	}
	if b, _ := os.ReadFile(claude); !strings.Contains(string(b), "mine") {
		t.Fatal("moved before the confirmation")
	}
	click("返回")
	click("查看并导入（2）")
	click("备份并移动")
	until(t, tt, s, func() bool { return ready() && s.hasMCPServer("repo") && s.hasMCPServer("mine") })
	if b, _ := os.ReadFile(claude); strings.Contains(string(b), "mine") {
		t.Fatalf("still there: %s", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, ".mcp.json")); !strings.Contains(string(b), "repo-srv") {
		t.Fatal("the project's file was changed")
	}
	if copies, _ := filepath.Glob(claude + ".alcove-*.bak"); len(copies) != 1 {
		t.Fatalf("backups %v", copies)
	}
}
