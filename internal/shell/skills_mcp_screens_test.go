package shell

// The 技能 and MCP 服务 screens with example content, drawn for review into
// $ALCOVE_SKILLS_SCREENS (PNG, light and dark).

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

func TestSkillsMCPScreens(t *testing.T) {
	dir := os.Getenv("ALCOVE_SKILLS_SCREENS")
	if dir == "" {
		t.Skip("set ALCOVE_SKILLS_SCREENS to a folder")
	}
	os.MkdirAll(dir, 0o755)
	for _, dark := range []bool{false, true} {
		suffix := map[bool]string{false: "light", true: "dark"}[dark]
		s, tt := newShell(t)
		tt.SetDark(dark)
		tt.SetScale(2)
		tt.SetSize(1280, 800)
		tt.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})
		// The window's own pickers, so that 导入 is drawn as in the app.
		s.PickFolder = func() (string, error) { return "", nil }
		s.PickFiles = func() ([]string, error) { return nil, nil }
		ws := demoScreenWorkspace(t, s)
		shot := func(name string) {
			tt.Frame()
			tt.Advance(time.Second)
			tt.Frame()
			f, err := os.Create(filepath.Join(dir, name+"-"+suffix+".png"))
			if err != nil {
				t.Fatal(err)
			}
			png.Encode(f, tt.Image())
			f.Close()
		}

		// The list of skills, and one open with its files.
		s.mu.Lock()
		s.page = pageSkills
		s.mu.Unlock()
		s.ensureSkills()
		until(t, tt, s, func() bool { return s.skills.loaded && len(s.skills.list) > 0 })
		shot("skills-list")
		s.mu.Lock()
		sel := s.skills.list[0]
		for _, sk := range s.skills.list {
			if sk.Name == "quarter-report" {
				sel = sk
			}
		}
		s.mu.Unlock()
		s.mu.Lock()
		s.selectSkill(sel)
		s.mu.Unlock()
		until(t, tt, s, func() bool { return s.skills.text != "" && len(s.skills.files) > 0 })
		shot("skills-detail")

		// The MCP page: the user's servers and the plugins', one tested and
		// one that failed, one open beside them.
		s.mu.Lock()
		s.page = pageMCP
		s.mu.Unlock()
		s.ensureMCP()
		until(t, tt, s, func() bool { return s.mcp.loaded && len(s.mcp.list) > 0 })
		s.mu.Lock()
		s.mcp.results = map[string]app.MCPTest{
			"github": {OK: true, Tools: []string{"create_issue", "get_pull_request", "search_code"}},
			"remote": {Reason: "服务回了 401 Unauthorized"},
		}
		s.mcp.sel = "github"
		s.mu.Unlock()
		shot("mcp-servers")

		// The add form.
		s.mu.Lock()
		s.openMCPForm(nil)
		s.mcp.form.name = "github"
		s.mcp.form.command = "npx"
		s.mcp.form.args = "-y\n@modelcontextprotocol/server-github"
		s.mcp.form.env = []mcpVarRow{{key: "GITHUB_PERSONAL_ACCESS_TOKEN", value: "", secret: true, kept: true}, {key: "LOG_LEVEL", value: "info"}}
		s.mu.Unlock()
		shot("mcp-form")

		s.mu.Lock()
		s.mcp.form = nil
		s.page = pageSkills
		s.skills.creating = true
		s.skills.newName = "quarter-report"
		s.skills.newDesc = "把 data/ 下的报表汇总成一份季度报告"
		s.skills.newScope = 1
		s.mu.Unlock()
		shot("skills-create")
		_ = ws
	}
}

// demoScreenWorkspace gives the window a workspace with skills and MCP
// servers to draw.
func demoScreenWorkspace(t *testing.T, s *Shell) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "quarterly")
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"data/2026-07.csv", "data/2026-08.csv", "data/2026-09.csv", "notes.md"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ws, err := s.App.Workspaces.Create("季度报表", dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.App.CreateSkill(app.SkillWorkspace, ws.ID, "quarter-report", "把 data/ 下的报表汇总成一份季度报告"); err != nil {
		t.Fatal(err)
	}
	body := `---
name: quarterly-check
description: 核对季度报表的支出有没有漏项
---

# 核对支出

1. 读 data/ 下每个月的 csv。
2. 把支出逐项对一遍总和。
3. 差额超过 1% 就在 report/Q3.md 里列出。

参考 notes.md 里的口径。
`
	skillDir := filepath.Join(dir, ".agents", "skills", "quarterly-check")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.App.CreateSkill(app.SkillPersonal, "", "weekly-review", "每周五把一周的待办复盘一遍"); err != nil {
		t.Fatal(err)
	}
	for _, v := range []app.MCPServer{
		{Name: "github", Type: app.MCPStdio, Command: "npx", Args: []string{"-y", "@modelcontextprotocol/server-github"},
			Env: []app.MCPVar{{Key: "GITHUB_PERSONAL_ACCESS_TOKEN", Secret: true}, {Key: "LOG_LEVEL", Value: "info"}}},
		{Name: "remote", Type: app.MCPHTTP, URL: "https://mcp.example.com/sse",
			Headers: []app.MCPVar{{Key: "Authorization", Secret: true}}},
	} {
		if err := s.App.SaveMCPServer(v); err != nil {
			t.Fatal(err)
		}
	}
	s.reload()
	s.mu.Lock()
	s.focus(ws.ID)
	s.mu.Unlock()
	tt := ui.TitleBar{}
	_ = tt
	return ws.ID
}
