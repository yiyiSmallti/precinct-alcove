package shell

import (
	"testing"

	vterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/termconfig"
)

func TestTerminalLinkPosition(t *testing.T) {
	for _, tt := range []struct {
		link, path string
		line, col  int
	}{
		{`C:\src\a.go:14:6`, `C:\src\a.go`, 14, 6}, {"foo.ts:5", "foo.ts", 5, 0}, {"file.txt", "file.txt", 0, 0},
	} {
		p, l, c := terminalPosition(tt.link)
		if p != tt.path || l != tt.line || c != tt.col {
			t.Errorf("got %q %d %d", p, l, c)
		}
	}
	st := &editor.State{Buffer: editor.NewBuffer("abc\n文档x\n")}
	gotoTerminalLine(st, 2, 3)
	if got := st.CursorPos(); got.Line != 1 || got.Col != 6 {
		t.Fatal(got)
	}
}

func TestTerminalMarkerChunks(t *testing.T) {
	data := "x\x1b]133;A\x07$ first\r\n\x1b]133;C\x07out\x1b]133;D;0\x07$ second\r\n\x1b]133;C;foo=1\x1b\\end"
	for chunk := 1; chunk <= len(data); chunk++ {
		var scan oscStarts
		total := 0
		for i := 0; i < len(data); {
			n, ok := scan.split([]byte(data[i:min(len(data), i+chunk)]))
			if ok {
				total++
			}
			i += n
		}
		if total != 2 {
			t.Fatalf("chunk %d got %d", chunk, total)
		}
	}
	m := &markedConn{lines: []string{"$ first", "$ second", "$ first"}}
	if line, n, i := m.target(4); line != "$ first" || n != 2 || i != 3 {
		t.Fatal(line, n, i)
	}
}

func TestTerminalPreferencesRoundTrip(t *testing.T) {
	s, tt := newShell(t)
	until(t, tt, s, func() bool { return s.page == PageSettings })
	tt.Click("外观")
	tt.Frame()
	reveal(t, tt, "终端")
	if err := tt.Click("终端"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	reveal(t, tt, "切换选中即复制")
	if err := tt.Click("切换选中即复制"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	reveal(t, tt, "保存终端设置")
	if err := tt.Click("保存终端设置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	p, err := s.App.TerminalPreferences()
	if err != nil || !p.Copy {
		t.Fatal("did not save", p, err, s.terminalPrefs.draft.err, s.terminalPrefs.draft.notice)
	}
	d := quickEditor(termconfig.Command{Label: "测试", Text: "echo 1", Project: "ws"})
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.saveQuick(d, "ws"); err != nil {
		t.Fatal(err)
	}
	p, err = s.App.TerminalPreferences()
	if err != nil || !p.Copy || len(p.Commands) != 1 || p.Commands[0].Visible("other") {
		t.Fatal(p, err)
	}
	d = quickEditor(p.Commands[0])
	d.remove = true
	if s.saveQuick(d, "other") == nil {
		t.Fatal("deleted another project's command")
	}
	if err := s.saveQuick(d, "ws"); err != nil {
		t.Fatal(err)
	}
	if len(s.termPrefs().active.Commands) != 0 {
		t.Fatal("not removed")
	}
}

func TestTerminalThemeOverride(t *testing.T) {
	p := termconfig.Default()
	p.Theme = "light:iTerm2 Solarized Light,dark:Dracula"
	p.Colors["color15"] = "#012345"
	p.Colors["cursor-text"] = "#abcdef"
	p.Copy = true
	p.Cursor = "bar"
	p.Height = 1.5
	p.Font = "Mono"
	s := &Shell{terminalPrefs: terminalPreferences{loaded: true, active: p}}
	var o vterm.Options
	s.configureTerminal(&o)
	if o.Theme.Palette[15] != ui.Hex("#012345") || o.DarkTheme.CursorText != ui.Hex("#abcdef") || o.Cursor != vterm.CursorBar || o.CopyOnSelect != vterm.CopyOnSelectClipboard || o.Font.Family != "Mono" || o.Font.LineHeight != 1.5 {
		t.Fatal(o)
	}
	if _, _, err := terminalBases(p); err != nil {
		t.Fatal(err)
	}
}

func TestTerminalOpenSource(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v, _ := editWS(t, s, tt, map[string]string{"sample.go": "package main\n\nfunc main() {}\n"})
	if !s.terminalLink(v, nil, nil, "sample.go:3:6") {
		t.Fatal("path ignored")
	}
	until(t, tt, s, func() bool { return s.previewOf(v) != nil })
	tt.Frame()
	fp := s.previewOf(v)
	if fp.lineView == nil || fp.lineView.state.CursorPos() != (editor.Pos{Line: 2, Col: 5}) {
		t.Fatal("missing line target")
	}
	if err := tt.Click("编辑"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if fp.edit == nil || fp.edit.st.CursorPos() != (editor.Pos{Line: 2, Col: 5}) {
		t.Fatal("lost line target on edit")
	}
	fp.edit.buf.Set("unsaved\nsecond")
	s.terminalLink(v, nil, nil, "sample.go:2")
	until(t, tt, s, func() bool { return fp.edit.st.CursorPos().Line == 1 })
	if s.previewOf(v) != fp || fp.edit.buf.String() != "unsaved\nsecond" {
		t.Fatal("replaced unsaved buffer")
	}
}

func TestTerminalQuickDialog(t *testing.T) {
	s := &Shell{}
	root := t.TempDir()
	s.SetTerminalStore(root, nil)
	v := &wsView{}
	v.ws.ID = "one"
	a := &terminalTools{quick: quickEditor(termconfig.Command{Enter: true})}
	tt := ui.NewTester(func(c *ui.Context) {
		pal := useTheme(c, app.Appearance{})
		if a.quick != nil {
			s.quickDialog(c, pal, v, a)
		}
	}, 800, 560)
	tt.Frame()
	for _, pair := range [][2]string{{"快捷命令名称", "构建"}, {"快捷命令内容", "go build ./..."}} {
		if err := tt.Click(pair[0]); err != nil {
			t.Fatal(err)
		}
		tt.Type(pair[1])
		tt.Frame()
	}
	if err := tt.Click("本项目"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	p, err := termconfig.Read(root)
	if err != nil || len(p.Commands) != 1 || p.Commands[0].Project != "one" || p.Commands[0].Input(false) != "go build ./...\r" {
		t.Fatal(p, err)
	}
}
