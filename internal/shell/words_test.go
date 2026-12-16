package shell

// 一个词，说给用户听 (queue-r5-states 8)：Agent / 运行时 / 执行者 统一说「执行者」，
// 界面上不出现 dsh、dovetail、旧版运行时这类内部名；步骤里的路径用 ~ 缩写主目录。

import (
	"runtime"
	"strings"
	"testing"
)

// TestExecutorWords: internal names stay inside.
func TestExecutorWords(t *testing.T) {
	s, tt := newShell(t)
	s.mu.Lock()
	title := s.runtimeTitle("dsh")
	s.page, s.prefs.tab = PageSettings, tabAgents
	s.mu.Unlock()
	if strings.Contains(strings.ToLower(title), "dsh") {
		t.Fatalf("the built-in executor is named after itself: %q", title)
	}
	if title != "Index" {
		t.Fatalf("runtimeTitle(dsh) = %q", title)
	}
	tt.Frame()
	// The settings' own name for the page and its content agree.
	if !tt.HasText("执行者") {
		t.Fatalf("the settings page is not called 执行者; texts: %v", tt.Texts())
	}
	if tt.HasText("Agent") {
		t.Fatalf("the settings still say Agent; texts: %v", tt.Texts())
	}
	if tt.HasText("运行中的运行时") || tt.HasText("没有运行中的运行时") {
		t.Fatalf("the panel still says 运行时; texts: %v", tt.Texts())
	}
}

// TestStepPathsUseHome: a path a step touched reads from the home folder, not
// from the root.
func TestStepPathsUseHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("home paths differ on windows")
	}
	s, tt := newShell(t)
	v := openWorkspace(s, "rt1")
	e := &ev{sid: "chat-home"}
	e.user(s, "看看我的笔记")
	e.tool(s, "h1", "bash", `{"command":"ls -la /Users/liuliu/project/precinct-alcove"}`, "README.md", true)
	s.mu.Lock()
	if tk := v.tasks["chat-home"]; tk != nil {
		tk.meta.Runtime = "index"
	}
	s.openTask(v, "chat-home")
	s.mu.Unlock()
	tt.Frame()
	// The step's line says what it runs; its command, with the path, is
	// behind it: open the turn's work, then the step.
	clickLine(t, tt, "共 1 步")
	tt.Frame()
	if err := tt.Click("运行 ls"); err != nil {
		t.Fatalf("%v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	group, _ := tt.Find("运行 ls")
	// The step's row sits under its group's, a row down and in by the thread.
	tt.ClickAt(group.X+group.W/2+12, group.Y+group.H/2+28)
	tt.Frame()
	if !tt.HasText("~/project/precinct-alcove") {
		t.Fatalf("the step's path does not use ~; texts: %v", tt.Texts())
	}
	if tt.HasText("/Users/liuliu/project") {
		t.Fatalf("the step still spells the home folder out; texts: %v", tt.Texts())
	}
}
