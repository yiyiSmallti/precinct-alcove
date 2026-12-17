package shell

import (
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/cli"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

func soonOrch(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never: " + what)
		}
	}
}

// Installing asks first and says which file it edits; replacing the user's
// own skill asks too.
func TestCLISettings(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("edits the registry")
	}
	home := t.TempDir()
	in := &cli.Installer{Exe: "/opt/alcove", Home: home, PATH: "/usr/bin", Shell: "/bin/zsh", Backups: filepath.Join(home, "backups")}
	host := cli.SkillHost{ID: "claude", Title: "Claude Code", Dir: filepath.Join(home, ".claude", "skills")}
	mine := filepath.Join(host.Dir, "orchestration", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(mine), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mine, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := cliSetup
	cliSetup = func() (*cli.Installer, []cli.SkillHost, error) { return in, []cli.SkillHost{host}, nil }
	t.Cleanup(func() { cliSetup = old })

	s, tt := newShell(t)
	s.mu.Lock()
	s.page, s.prefs.tab = PageSettings, tabOther
	s.mu.Unlock()
	idle := func() {
		t.Helper()
		soonOrch(t, "read", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.cliRead && !s.cliBusy })
		tt.Frame()
	}
	tt.Frame()
	boardClick(t, tt, "命令行与编排")
	tt.Frame()
	idle()
	tt.Scroll(700, 400, 0, 200)
	tt.Frame()
	if p := os.Getenv("ALCOVE_TEST_SHOT"); p != "" {
		if f, err := os.Create(p); err == nil {
			png.Encode(f, tt.Image())
			f.Close()
		}
	}
	shim := filepath.Join(home, ".local", "bin", "alcove")
	boardClick(t, tt, "安装到 PATH")
	tt.Frame()
	if _, err := os.Stat(shim); err == nil || !strings.Contains(strings.Join(tt.Texts(), "\n"), ".zprofile") {
		t.Fatal("installed, or did not say what it edits, before the second press", tt.Texts())
	}
	boardClick(t, tt, "确认安装")
	idle()
	if _, err := os.Stat(shim); err != nil || !tt.HasText("卸载") {
		t.Fatal(err, tt.Texts())
	}
	boardClick(t, tt, "Claude Code 替换")
	tt.Frame()
	if b, _ := os.ReadFile(mine); string(b) != "mine" {
		t.Fatal("replaced at the first press")
	}
	boardClick(t, tt, "Claude Code 确认替换")
	idle()
	if cli.CheckSkill(host, "orchestration").State != cli.Installed || cli.CheckSkill(host, "alcove-cli").State != cli.Installed {
		t.Fatal(s.cliErr)
	}
	boardClick(t, tt, "同时工作的执行者上限")
	boardClick(t, tt, "3")
	soonOrch(t, "the limit is saved", func() bool { return s.App.Orchestration() == app.Orchestration{Depth: 4, Workers: 3} })
}

// A terminal the command opens is listed without taking the window from
// its user, and one it removed is gone from the list.
func TestWindowDrivesTerminals(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("/bin/sh")
	}
	t.Setenv("SHELL", "/bin/sh")
	s, tt := newShell(t)
	w, err := s.App.CreateWorkspace(t.Context(), "项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	page := s.page
	s.mu.Unlock()
	if err := s.StartTerminal(t.Context(), app.TerminalStart{Workspace: w.ID, Session: "term-cli", Program: "shell", Title: "开发服务器"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.HangUpTerminals() })
	if err := s.RemoteTerminalInput(w.ID, "term-cli", []byte("echo up-$((40+2))\r")); err != nil {
		t.Fatal(err)
	}
	soonOrch(t, "its screen", func() bool {
		text, ok := s.TerminalText(w.ID, "term-cli")
		return ok && strings.Contains(text, "up-42")
	})
	s.mu.Lock()
	moved := s.page != page || s.views[w.ID].current != ""
	s.mu.Unlock()
	if moved {
		t.Fatal("the window moved to it")
	}
	if err := s.ShowSession(w.ID, "term-cli"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("开发服务器") {
		t.Fatal(tt.Texts())
	}
	if err := s.CloseTerminal(t.Context(), w.ID, "term-cli"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.TerminalText(w.ID, "term-cli"); ok {
		t.Fatal("still runs")
	}
	s.TasksListed(w.ID, "term-cli")
	soonOrch(t, "its record goes", func() bool {
		s.saves.pending.Wait()
		_, there := s.App.Tasks.Get(w.ID, "term-cli")
		return !there
	})
	if err := s.ShowSession(w.ID, "term-cli"); err == nil {
		t.Fatal("a removed session is shown")
	}
	// A workspace removed by the command leaves the window too.
	if err := s.App.RemoveWorkspace(t.Context(), w.ID); err != nil {
		t.Fatal(err)
	}
	s.TasksListed(w.ID)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.find(w.ID) != nil || s.views[w.ID] != nil {
		t.Fatal("the workspace is still listed")
	}
}

// A run on the board: stopping asks again, and the worker's conversation
// opens from its task.
func TestOrchestrationOnBoard(t *testing.T) {
	s, tt := newShell(t)
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	s.addTask(v, tasks.Task{ID: "chat-worker", Title: "执行者", Runtime: "index"})
	row := app.PanelTask{Plugin: app.OrchestrationPlugin, Session: "chat-worker"}
	row.ID, row.Title, row.State, row.WorkspaceID, row.Detail = "task_1", "写测试", "running", v.ws.ID, "执行者：Index"
	row.Actions = []sidecar.PanelAction{{ID: "stop", Label: "停止执行者", Style: "danger"}}
	s.panelTasks = func() []app.PanelTask { return []app.PanelTask{row} }
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()
	boardClick(t, tt, "写测试")
	boardClick(t, tt, "停止执行者")
	if !tt.HasText("确认停止执行者") {
		t.Fatal(tt.Texts())
	}
	boardClick(t, tt, "打开执行者会话")
	s.mu.Lock()
	defer s.mu.Unlock()
	if v.current != "chat-worker" || s.page != pageWS+v.ws.ID {
		t.Fatal(v.current, s.page)
	}
}
