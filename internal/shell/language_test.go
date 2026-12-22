package shell

import (
	"fmt"
	"strings"
	"testing"
	"unicode"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/i18n"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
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
	click("English (preview)")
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
	click("English (preview)")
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

// hanCopy reports Chinese left in text once the fixtures' own names (a
// folder, a device) and the language's name for itself are taken out.
func hanCopy(text string) bool {
	text = strings.NewReplacer("项目", "", "小林的 Mac mini", "", "简体中文", "").Replace(text)
	return strings.ContainsFunc(text, func(r rune) bool { return unicode.Is(unicode.Han, r) })
}

// Every page named here must be fully English: a Chinese string on screen is
// copy that was never wrapped.
func TestLanguageNoSourceCopy(t *testing.T) {
	defer i18n.Set("zh")
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	s.addTask(v, tasks.Task{ID: "chat-sweep", Title: "Sweep", Runtime: "index"})
	for i, st := range []string{"running", "failed", "stopped", "completed"} {
		tk := s.addTask(v, tasks.Task{ID: fmt.Sprintf("chat-state-%d", i), Title: "State " + st, Runtime: "index"})
		tk.session.Status = st
		tk.session.Entries = append(tk.session.Entries,
			&events.Entry{Kind: events.User, Text: "Check the report"},
			&events.Entry{Kind: events.Tool, ToolName: "bash", Args: `{"command":"ls"}`, Result: "ok", Done: true},
			&events.Entry{Kind: events.Assistant, Text: "Done"})
	}
	s.addTask(v, tasks.Task{ID: "chat-term", Title: "Terminal", Terminal: &tasks.Terminal{Program: termsess.Claude, Exited: true}})
	s.agents.report = &agents.Report{} // not this computer's, which comes when it comes
	for _, a := range agents.Catalog {
		s.agents.report.Agents = append(s.agents.report.Agents, agents.Status{Agent: a})
	}
	s.mu.Unlock()
	i18n.Set("en")
	han := func(where string) {
		t.Helper()
		tt.Frame()
		tt.Frame()
		for _, text := range tt.Texts() {
			if hanCopy(text) {
				t.Errorf("%s: untranslated %q", where, text)
			}
		}
	}
	for tab := range s.settingsTabs() {
		s.mu.Lock()
		s.page, s.prefs.tab = PageSettings, tab
		s.mu.Unlock()
		han(s.settingsTabs()[tab].label)
	}
	s.mu.Lock()
	s.page = PageTasks
	s.mu.Unlock()
	han("board")
	for name, page := range map[string]string{"plugins": PagePlugins, "skills": pageSkills, "mcp": pageMCP, "artifacts": PageArtifacts, "import bot": pageBotImport, "waiting": PageWaiting, "automations": PageAutomations, "issues": PageIssues} {
		s.mu.Lock()
		s.page = page
		s.mu.Unlock()
		han(name)
	}
	for _, id := range []string{"chat-sweep", "chat-state-0", "chat-state-1", "chat-state-2", "chat-state-3", "chat-term"} {
		openPage(s, v, id)
		han(id)
	}
	s.mu.Lock()
	cmds := s.commands()
	s.mu.Unlock()
	for _, cmd := range cmds {
		if hanCopy(cmd.title + cmd.sub) {
			t.Errorf("command: untranslated %q %q", cmd.title, cmd.sub)
		}
	}
}

// A wait travels to paired devices in Chinese and is translated on screen.
func TestLanguageTerminalWhy(t *testing.T) {
	defer i18n.Set("zh")
	startup := fmt.Sprintf(terminalStartup, "Claude Code")
	if terminalWhy(startup) != startup {
		t.Fatal("source changed")
	}
	i18n.Set("en")
	if got := terminalWhy(startup); !strings.HasPrefix(got, "Claude Code is not ready.") {
		t.Fatal(got)
	}
	for _, why := range []string{codexWaits, agyWaits, "在终端里确认计划", "在终端里等你"} {
		if terminalWhy(why) == why {
			t.Errorf("untranslated %q", why)
		}
	}
	if got := terminalWhy("Apply 3 to add?"); got != "Apply 3 to add?" {
		t.Fatal(got)
	}
	if !refusal(tx("拒绝")) || !refusal("拒绝") || refusal(tx("允许")) {
		t.Fatal("refusal must not depend on the language")
	}
}
