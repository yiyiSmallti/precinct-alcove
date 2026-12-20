package shell

import (
	"strings"
	"testing"

	vterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	tabs "github.com/yiyiSmallti/precinct-alcove/internal/core/tablayout"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/termconfig"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/termmarks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// terminalPage opens the 终端 page and returns what clicks and types there.
func terminalPage(t *testing.T) (s *Shell, tt *ui.Tester, click func(string)) {
	t.Helper()
	s, tt = newShell(t)
	tt.SetSize(1280, 860)
	until(t, tt, s, func() bool { return s.page == PageSettings })
	s.mu.Lock()
	s.prefs.tab = tabTerminalPage
	s.mu.Unlock()
	tt.Frame()
	return s, tt, func(name string) {
		t.Helper()
		if _, ok := tt.Find(name); !ok {
			t.Fatalf("no %q in %v", name, tt.Texts())
		}
		for range 10 {
			tt.Scroll(700, 400, 0, -400)
			tt.Frame()
		}
		reveal(t, tt, name)
		if err := tt.Click(name); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		tt.Frame()
	}
}

// typeInto replaces what the field of the row named label holds.
func typeInto(t *testing.T, tt *ui.Tester, click func(string), label, text string) {
	t.Helper()
	click(label)
	row, _ := tt.Find(label)
	fields, _ := tt.Find("终端字重")
	tt.ClickAt(fields.X+fields.W-20, row.Y+row.H/2)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type(text)
	tt.Frame()
}

// What the page changes is saved at once, is what new terminals get, and is
// there when the window opens again.
func TestTerminalSettingsPage(t *testing.T) {
	s, tt, click := terminalPage(t)
	typeInto(t, tt, click, "上下内边距", "0")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	typeInto(t, tt, click, "左右内边距", "0") // leaving the field takes it too
	for _, name := range []string{"连字", "焦点跟随鼠标", "输入时隐藏鼠标", "右键直接粘贴", "复制时去掉行首空白", "允许程序写入剪贴板", "结束终端前询问"} {
		click("切换" + name)
	}
	click("光标形状 竖线")
	p, err := termconfig.Read(s.App.Layout.Root)
	if err != nil || p.PadX != 0 || p.PadY != 0 || p.Ligatures || !p.HoverFocus || !p.HideMouse || !p.RightPaste || !p.TrimCopy || p.ClipboardWrite || !p.ConfirmClose || p.Cursor != "bar" {
		t.Fatalf("not saved: %+v %v", p, err)
	}
	p.Weight, p.Scroll, p.Contrast = 600, 2, 4.5
	if err := p.Save(s.App.Layout.Root); err != nil {
		t.Fatal(err)
	}
	var o vterm.Options
	again := &Shell{}
	again.SetTerminalStore(s.App.Layout.Root, nil)
	again.configureTerminal(&o)
	if o.Font.Weight != 600 || len(o.Font.Features) == 0 || o.Padding != (vterm.Padding{X: -1, Y: -1}) || o.RightClick != vterm.RightClickPaste || !o.NoClipboardWrite ||
		o.ScrollMultiplier != (vterm.ScrollMultiplier{Precision: 2, Discrete: 6}) || o.MinimumContrast != 4.5 || o.Cursor != vterm.CursorBar {
		t.Fatalf("a new terminal gets %+v", o)
	}
}

// The defaults leave terminals as they were before the page had them.
func TestTerminalSettingsDefaults(t *testing.T) {
	s := &Shell{}
	s.SetTerminalStore(t.TempDir(), nil)
	var o vterm.Options
	s.configureTerminal(&o)
	if len(o.Font.Features) != 0 || o.Padding != (vterm.Padding{X: 6, Y: 4}) || o.RightClick != vterm.RightClickContextMenu || o.NoClipboardWrite || o.MinimumContrast != 1 || o.Theme.Cursor != terminalLightTheme().Cursor {
		t.Fatalf("%+v", o)
	}
}

// A number out of range stays in its field with the reason, and is not saved.
func TestTerminalSettingsRefuse(t *testing.T) {
	s, tt, click := terminalPage(t)
	typeInto(t, tt, click, "终端字号", "200")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if !tt.HasText("字号范围为 6 至 96") {
		t.Fatal(tt.Texts())
	}
	click("切换连字") // the rest of the page still saves
	if p, err := termconfig.Read(s.App.Layout.Root); err != nil || p.Size != 14 || p.Ligatures {
		t.Fatal(p, err)
	}
}

// An import shows on the page, and counts once it is taken.
func TestTerminalSettingsImport(t *testing.T) {
	s, _, click := terminalPage(t)
	s.mu.Lock()
	d := newTerminalDraft()
	d.p, d.imported = s.termPrefs().active.Clone(), true
	d.p.Size = 20
	s.terminalPrefs.draft = d
	s.mu.Unlock()
	click("切换选中即复制")
	if p, _ := termconfig.Read(s.App.Layout.Root); p.Size != 14 || p.Copy {
		t.Fatal("saved before it was taken", p)
	}
	click("应用导入的设置")
	if p, _ := termconfig.Read(s.App.Layout.Root); p.Size != 20 || !p.Copy {
		t.Fatal("not taken", p)
	}
}

func TestTerminalSettingsQuick(t *testing.T) {
	s, tt, click := terminalPage(t)
	s.mu.Lock()
	s.workspaces = []workspace.Workspace{{ID: "one", Name: "Demo"}}
	if err := s.storeQuick(quickEditor(termconfig.Command{Label: "Build", Text: "make", Enter: true}), "one", ""); err != nil {
		t.Fatal(err)
	}
	s.mu.Unlock()
	tt.Frame()
	reveal(t, tt, "Demo · 终端命令 · make")
	click("编辑快捷命令 Build")
	click("快捷命令名称")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("Test")
	s.mu.Lock()
	s.terminalPrefs.quick.scope = ""
	s.mu.Unlock()
	click("保存")
	p, err := termconfig.Read(s.App.Layout.Root)
	if err != nil || len(p.Commands) != 1 || p.Commands[0].Label != "Test" || p.Commands[0].Project != "" || p.Commands[0].Text != "make" {
		t.Fatal(p.Commands, err)
	}
	click("删除快捷命令 Test")
	click("确认删除")
	if p, _ = termconfig.Read(s.App.Layout.Root); len(p.Commands) != 0 {
		t.Fatal("not removed", p.Commands)
	}
	click("新建快捷命令")
	click("快捷命令名称")
	tt.Type("List")
	click("快捷命令内容")
	tt.Type("ls")
	click("保存")
	if p, _ = termconfig.Read(s.App.Layout.Root); len(p.Commands) != 1 || p.Commands[0].Input(false) != "ls\r" {
		t.Fatal("not made", p.Commands)
	}
}

// prefTerminal is a terminal drawn with the preferences p beside a field.
func prefTerminal(t *testing.T, p termconfig.Config, text string) (*Shell, *vterm.Terminal, *ui.Tester) {
	t.Helper()
	s, v := &Shell{terminalPrefs: terminalPreferences{loaded: true, active: p}}, &wsView{}
	opts := vterm.Options{Conn: &replay{data: []byte(text), done: make(chan struct{})}}
	started := s.configureTerminal(&opts)
	term, err := vterm.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	started(term)
	t.Cleanup(func() { term.Close() })
	tk := &taskView{term: &termState{term: term, marks: &termmarks.Book{}}}
	var other string
	tt := ui.NewTester(func(c *ui.Context) {
		pal := useTheme(c, app.Appearance{})
		ui.Column(c).Fill().Children(func() {
			ui.TextInput(c, &other).Label("other").Height(40)
			s.terminalGrid(c, pal, v, tk, term, true, false)
		})
	}, 900, 480)
	for range 50 {
		tt.Frame()
		if strings.Contains(term.Text(), strings.TrimSpace(strings.Split(text, "\r")[0])) {
			break
		}
	}
	tt.Frame()
	return s, term, tt
}

func TestTerminalHoverFocus(t *testing.T) {
	for _, on := range []bool{false, true} {
		p := termconfig.Default()
		p.HoverFocus = on
		_, _, tt := prefTerminal(t, p, "hello")
		if err := tt.Click("other"); err != nil {
			t.Fatal(err)
		}
		tt.Move(300, 300)
		tt.Frame()
		tt.Frame()
		if tt.Focused("Terminal") != on {
			t.Errorf("on %v: the terminal has the keyboard: %v", on, !on)
		}
	}
}

func TestTerminalHidesMouseWhileTyping(t *testing.T) {
	for _, on := range []bool{false, true} {
		p := termconfig.Default()
		p.HideMouse = on
		_, _, tt := prefTerminal(t, p, "hello")
		tt.ClickAt(300, 300)
		tt.Frame()
		if tt.Cursor() == ui.CursorNone {
			t.Fatal("hidden before typing")
		}
		tt.Type("a")
		tt.Key(0, ui.KeyA)
		tt.Frame()
		if hidden := tt.Cursor() == ui.CursorNone; hidden != on {
			t.Errorf("on %v: hidden %v", on, hidden)
		}
		tt.Move(320, 310)
		tt.Frame()
		if tt.Cursor() == ui.CursorNone {
			t.Error("still hidden after the pointer moved")
		}
	}
}

func TestTerminalCopyAndPaste(t *testing.T) {
	const shown = "  one\r\n    two\r\nend"
	for _, on := range []bool{false, true} {
		p := termconfig.Default()
		p.TrimCopy, p.ClipboardWrite, p.Copy = on, on, true
		_, term, tt := prefTerminal(t, p, shown)
		r, _ := tt.Find("Terminal")
		tt.Press(r.X+7, r.Y+10)
		tt.Move(r.X+400, r.Y+28)
		tt.Release(r.X+400, r.Y+28)
		tt.Frame()
		tt.Frame()
		if got := strings.HasPrefix(tt.Clipboard(), "one\n  two"); got != on {
			t.Errorf("on %v: copied %q", on, tt.Clipboard())
		}
		tt.SetClipboard("before")
		term.Feed([]byte("\x1b]52;c;aGk=\x07"))
		tt.Frame()
		if got := tt.Clipboard() == "hi"; got != on {
			t.Errorf("on %v: the program left %q", on, tt.Clipboard())
		}
	}
}

// Only the terminal of a split not in use is dimmed.
func TestTerminalInactiveSplit(t *testing.T) {
	d := &workspaceDesk{layout: tabs.New(deskTask("a"))}
	if d.inactiveScreen("a") {
		t.Fatal("the only split is not in use")
	}
	d.layout.Open(d.layout.Split(d.layout.Group(d.layout.Focus), tabs.Right), deskTask("b"))
	if !d.inactiveScreen("a") || d.inactiveScreen("b") {
		t.Fatal("dims the wrong split")
	}
	if d.inactiveScreen("elsewhere") {
		t.Fatal("dims a terminal outside the splits")
	}
}

func TestTerminalCursorOpacity(t *testing.T) {
	p := termconfig.Default()
	p.Colors["background"], p.Colors["cursor-color"] = "#000000", "#c8c8c8"
	p.CursorOpacity = 0.25
	s := &Shell{terminalPrefs: terminalPreferences{loaded: true, active: p}}
	var o vterm.Options
	s.configureTerminal(&o)
	if got := o.DarkTheme.Cursor; got.R < 40 || got.R > 60 || o.DarkTheme.CursorText != o.DarkTheme.Foreground {
		t.Fatalf("%+v", o.DarkTheme)
	}
}

// With the preference on, 结束终端 asks; the program goes on until confirmed.
func TestTerminalConfirmClose(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := taskPage(t, s, t.TempDir())
	term, err := vterm.New(vterm.Options{Conn: &replay{data: []byte("hi"), done: make(chan struct{})}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { term.Close() })
	s.mu.Lock()
	tk := s.addTask(v, tasks.Task{ID: "chat-end", Title: "Shell", Terminal: &tasks.Terminal{Program: termsess.Shell, View: viewTerminal}})
	tk.term = &termState{term: term, exited: term.Done, marks: &termmarks.Book{}, rec: &termsess.Records{Dir: t.TempDir()}, conv: termsess.NewConversation(termsess.Shell)}
	p := s.termPrefs().active.Clone()
	p.ConfirmClose = true
	if err := s.saveTerminalPrefs(p); err != nil {
		t.Fatal(err)
	}
	s.mu.Unlock()
	openPage(s, v, "chat-end")
	tt.Frame()
	for _, step := range []struct{ click, after string }{{"结束终端", "结束这个终端？"}, {"取消", ""}, {"结束终端", "结束这个终端？"}} {
		if err := tt.Click(step.click); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
		tt.Frame()
		if tt.HasText("结束这个终端？") != (step.after != "") || !tk.term.alive() {
			t.Fatalf("after %s: asking %v, running %v", step.click, tk.term.ending, tk.term.alive())
		}
	}
	if err := tt.Click("确认结束"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return !tk.term.alive() })
}
