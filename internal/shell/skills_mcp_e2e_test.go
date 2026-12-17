package shell

// The skills and MCP pages, from the window: a skill made on the 技能 page is
// a `/name` of the next turn and stops being one when it is turned off; an
// MCP server added on 设置 › MCP 服务 is tested by starting it, and reaches
// the next task's configuration with its secret, which never lands in
// mcp.json.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// runtimeSkillNames are the skills a task in wsID would be given.
func runtimeSkillNames(s *Shell, wsID string) []string {
	var out []string
	for _, c := range s.App.RuntimeCommands(wsID, "", runtime.KindIndex) {
		out = append(out, c.Name)
	}
	return out
}

func hasName(list []string, name string) bool {
	for _, v := range list {
		if v == name {
			return true
		}
	}
	return false
}

// TestSkillsPage: 新建技能 on the page makes a `/name` the runtime gets, and
// 停用 takes it out of the roots again.
func TestSkillsPage(t *testing.T) {
	s, tt := newShell(t)
	dir := t.TempDir()
	ws, err := s.App.Workspaces.Create("项目", dir)
	if err != nil {
		t.Fatal(err)
	}
	s.reload()
	s.mu.Lock()
	s.focus(ws.ID)
	s.mu.Unlock()
	tt.Frame()

	// 技能 is a page under the sidebar's 更多.
	if err := tt.Click("更多"); err != nil {
		t.Fatalf("the sidebar has no 更多: %v (%v)", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click("技能"); err != nil {
		t.Fatalf("更多 has no 技能: %v (%v)", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click("新建技能"); err != nil {
		t.Fatalf("no 新建技能: %v (%v)", err, tt.Texts())
	}
	tt.Frame()
	s.mu.Lock()
	s.skills.newName = "quarter-report"
	s.skills.newDesc = "把 data/ 下的报表汇总成季度报告"
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("创建"); err != nil {
		t.Fatalf("no 创建: %v (%v)", err, tt.Texts())
	}
	until(t, tt, s, func() bool {
		for _, sk := range s.skills.list {
			if sk.Name == "quarter-report" && sk.Enabled {
				return true
			}
		}
		return false
	})
	if !hasName(runtimeSkillNames(s, ws.ID), "quarter-report") {
		t.Fatalf("the new skill is not a runtime skill: %v", runtimeSkillNames(s, ws.ID))
	}
	if !filepath.IsAbs(s.skills.sel) || !strings.HasSuffix(s.skills.sel, filepath.Join(".agents", "skills", "quarter-report")) {
		t.Fatalf("the new skill is not shown: %q", s.skills.sel)
	}
	// It is read on the page as a skill is: its SKILL.md, its metadata.
	until(t, tt, s, func() bool { return strings.Contains(s.skills.text, "quarter-report") })

	if err := tt.Click("停用技能 quarter-report"); err != nil {
		t.Fatalf("no 停用: %v (%v)", err, tt.Texts())
	}
	until(t, tt, s, func() bool { return !hasName(runtimeSkillNames(s, ws.ID), "quarter-report") })
	if !tt.HasText("已停用") {
		t.Errorf("the turned-off skill does not say so: %v", tt.Texts())
	}

	// Turned back on from the same page.
	if err := tt.Click("启用技能 quarter-report"); err != nil {
		t.Fatalf("no 启用: %v (%v)", err, tt.Texts())
	}
	until(t, tt, s, func() bool { return hasName(runtimeSkillNames(s, ws.ID), "quarter-report") })
}

// TestMCPPage: a stdio server added on the MCP page is tested there, then in
// the next task's configuration with its secret, while the file dug up on
// disk has no secret in it.
func TestMCPPage(t *testing.T) {
	s, tt := newShell(t)
	dir := t.TempDir()
	ws, err := s.App.Workspaces.Create("项目", dir)
	if err != nil {
		t.Fatal(err)
	}
	s.reload()
	s.mu.Lock()
	s.focus(ws.ID)
	s.page = pageMCP
	s.mu.Unlock()
	s.ensureMCP()
	tt.Frame()

	if err := tt.Click("添加"); err != nil {
		t.Fatalf("no 添加: %v (%v)", err, tt.Texts())
	}
	tt.Frame()
	s.mu.Lock()
	s.mcp.form.name = "echo"
	s.mcp.form.command = os.Args[0]
	s.mcp.form.args = "-test.run=TestMCPEchoServerHelper"
	s.mcp.form.env = []mcpVarRow{
		{key: "ALCOVE_TEST_MCP_ECHO", value: "1"},
		{key: "GITHUB_TOKEN", value: "ghp_page_secret"},
	}
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatalf("no 保存: %v (%v)", err, tt.Texts())
	}
	until(t, tt, s, func() bool {
		for _, v := range s.mcp.list {
			if v.Name == "echo" {
				return true
			}
		}
		return false
	})

	// 测试连接 starts the server and lists its tools.
	if err := tt.Click("测试 echo"); err != nil {
		t.Fatalf("no 测试连接: %v (%v)", err, tt.Texts())
	}
	until(t, tt, s, func() bool {
		res, ok := s.mcp.results["echo"]
		return ok && (res.OK || res.Reason != "")
	})
	s.mu.Lock()
	res := s.mcp.results["echo"]
	s.mu.Unlock()
	if !res.OK {
		t.Fatalf("test failed: %+v", res)
	}
	if len(res.Tools) != 2 {
		t.Fatalf("tools: %v", res.Tools)
	}
	until(t, tt, s, func() bool { return s.mcp.sel == "echo" })
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	if !tt.HasText("已连接") || !tt.HasText("工具 · 2") {
		t.Errorf("the page does not say what it found: %v", tt.Texts())
	}
	if !tt.HasText("shout") {
		t.Errorf("the tools are not listed: %v", tt.Texts())
	}

	// The next task's configuration has the server and its secret.
	path, err := s.App.MCPConfigFor(ws.Profile, ws.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if path == "" {
		t.Fatal("no MCP configuration for the workspace")
	}
	cfg, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		MCPServers map[string]struct {
			Command string            `json:"command"`
			Env     map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(cfg, &doc); err != nil {
		t.Fatal(err)
	}
	srv, ok := doc.MCPServers["echo"]
	if !ok {
		t.Fatalf("not in the runtime's configuration: %s", cfg)
	}
	if srv.Env["GITHUB_TOKEN"] != "ghp_page_secret" {
		t.Fatalf("the runtime did not get the secret: %+v", srv.Env)
	}
	// The file on disk has the variable's name and no secret.
	raw, err := os.ReadFile(filepath.Join(s.App.Layout.Root, "mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "ghp_page_secret") {
		t.Fatalf("the secret is in mcp.json:\n%s", raw)
	}
	if !strings.Contains(string(raw), "GITHUB_TOKEN") {
		t.Fatalf("the variable is not kept:\n%s", raw)
	}
	// And the page shows the name, not the value.
	if tt.HasText("ghp_page_secret") {
		t.Error("the page shows the secret")
	}
}

// TestMCPEchoServerHelper is a minimal MCP server on stdio, started by the
// page's 测试连接 as any server would be.
func TestMCPEchoServerHelper(t *testing.T) {
	if os.Getenv("ALCOVE_TEST_MCP_ECHO") != "1" {
		t.Skip("not the helper process")
	}
	serveEcho(os.Stdin, os.Stdout)
	os.Exit(0)
}

func serveEcho(in *os.File, out *os.File) {
	dec := json.NewDecoder(in)
	enc := json.NewEncoder(out)
	for {
		var msg struct {
			ID     *json.RawMessage `json:"id"`
			Method string           `json:"method"`
		}
		if err := dec.Decode(&msg); err != nil {
			return
		}
		if msg.ID == nil {
			continue
		}
		var result any
		switch msg.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
				"serverInfo": map[string]string{"name": "echo", "version": "1"}}
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{
				{"name": "echo", "inputSchema": map[string]any{"type": "object"}},
				{"name": "shout", "inputSchema": map[string]any{"type": "object"}},
			}}
		default:
			result = map[string]any{}
		}
		if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result}); err != nil {
			return
		}
	}
}
