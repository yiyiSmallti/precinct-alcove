package shell

import (
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/i18n"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

func TestLanguagePicker(t *testing.T) {
	defer i18n.Set("zh")
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	until(t, tt, s, func() bool { return s.page == PageSettings })
	click := func(name string) {
		t.Helper()
		if err := tt.Click(name); err != nil {
			t.Fatalf("%s: %v %v", name, err, tt.Texts())
		}
		tt.Frame()
		tt.Frame()
	}
	click("外观")
	click("简体中文")
	click("English")
	if !tt.HasText("Appearance") || !tt.HasText("Language") || s.Lang != "en" {
		t.Fatal(tt.Texts(), s.Lang)
	}
	click("Models")
	if !tt.HasText("Add service") {
		t.Fatal(tt.Texts())
	}
	i18n.Set("zh")
	s.mu.Lock()
	s.LoadLanguage(s.App.Layout.Root)
	cmds := matchCommands(s.commands(), "Board Tasks")
	s.mu.Unlock()
	if s.Lang != "en" || i18n.Preference() != "en" {
		t.Fatal("preference not restored")
	}
	if len(cmds) == 0 || cmds[0].key != "tasks" {
		t.Fatal("missing board command")
	}
	click("Appearance")
	click("English")
	click("简体中文")
	if !tt.HasText("外观") || s.Lang != "zh" {
		t.Fatal(tt.Texts())
	}
}

func TestLanguageAlert(t *testing.T) {
	defer i18n.Set("zh")
	s := New(nil)
	s.taskAlert = mesh.TaskAlert{Message: "任务已完成", Kind: mesh.AlertDone}
	i18n.Set("en")
	if got, _, _, _, ok := s.taskAlertNow(); !ok || got != "Task completed" {
		t.Fatal(got)
	}
	i18n.Set("zh")
	if got, _, _, _, ok := s.taskAlertNow(); !ok || got != "任务已完成" {
		t.Fatal(got)
	}
}

func TestLanguageBoardAndTask(t *testing.T) {
	defer i18n.Set("zh")
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	s.addTask(v, tasks.Task{ID: "chat-example", Title: "设置", Runtime: "index"})
	s.page = PageTasks
	s.mu.Unlock()
	i18n.Set("en")
	tt.Frame()
	tt.Frame()
	if !tt.HasText("Board") || !tt.HasText("New task") || !tt.HasText("Not started") || !tt.HasText("设置") {
		t.Fatalf("board: %v", tt.Texts())
	}
	openPage(s, v, "chat-example")
	tt.Frame()
	if !tt.HasText("设置") || !tt.HasText("Type below") {
		t.Fatalf("task: %v", tt.Texts())
	}
}
