package shell

import (
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	vterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/termconfig"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/termmarks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// settleSearch draws frames until no search work is left.
func settleSearch(t *testing.T, tt *ui.Tester, a *terminalTools) {
	t.Helper()
	tt.Frame()
	for deadline := time.Now().Add(20 * time.Second); a.search.done != nil || a.nth != 0 || a.term.SearchStatus().Searching; tt.Frame() {
		if time.Now().After(deadline) {
			t.Fatal("the search never ended")
		}
		time.Sleep(time.Millisecond)
	}
	tt.Frame()
}

// shownTerminal is a terminal showing text in the tools, with no program.
func shownTerminal(t *testing.T, opts vterm.Options, text string) (*vterm.Terminal, *taskView, *ui.Tester) {
	t.Helper()
	opts.Conn = &replay{data: []byte("\r"), done: make(chan struct{})}
	tk := &taskView{term: &termState{marks: &termmarks.Book{}}}
	if opts.OnClear == nil {
		opts.OnClear = func(vterm.Clear) bool {
			tk.term.marks.Clear()
			tk.termTools.cleared(tk.term.term)
			return false
		}
	}
	term, err := vterm.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { term.Close() })
	tk.term.term = term
	s, v := &Shell{}, &wsView{}
	tt := ui.NewTester(func(c *ui.Context) { s.terminalGrid(c, useTheme(c, app.Appearance{}), v, tk, term, true, true) }, 900, 480)
	tt.Frame()
	term.Feed([]byte(text))
	tt.Frame()
	return term, tk, tt
}

func TestQuickPromptStaysInTheTerminalsWorktree(t *testing.T) {
	s, tt := newShell(t)
	v, _ := editWS(t, s, tt, map[string]string{"a.txt": "a"})
	wt := &worktree.Info{Path: t.TempDir(), Name: "copy", Branch: "alcove/copy"}
	s.mu.Lock()
	defer s.mu.Unlock()
	from := &taskView{meta: tasks.Task{ID: "term-from", Worktree: wt, Terminal: &tasks.Terminal{Program: termsess.Shell}}}
	// A program that is nowhere: nothing starts.
	prompt := termconfig.Command{Agent: "alcove-test-no-such-agent", Text: "改代码"}
	to := s.quickAgent(v, from, prompt)
	if to == nil || to.meta.Worktree == nil || to.meta.Worktree.Path != wt.Path || terminalDir(v, to) != wt.Dir() {
		t.Fatalf("the prompt left the terminal's copy: %+v", to)
	}
	from.meta.Worktree = nil
	if to = s.quickAgent(v, from, prompt); to == nil || terminalDir(v, to) != v.ws.Dir {
		t.Fatalf("not in the project: %+v", to)
	}
}

func TestQuickDialogNamesTheFolder(t *testing.T) {
	wt := &worktree.Info{Path: "/tmp/copy-of-project"}
	tk := &taskView{meta: tasks.Task{Worktree: wt, Terminal: &tasks.Terminal{Shell: "cmd"}}}
	s, v := &Shell{}, &wsView{}
	a := &terminalTools{quick: quickEditor(termconfig.Command{Label: "改", Text: "改代码", Agent: termsess.Claude})}
	a.quick.run = true
	tt := ui.NewTester(func(c *ui.Context) { s.terminalQuickDialog(c, useTheme(c, app.Appearance{}), v, tk, a) }, 800, 560)
	tt.Frame()
	if all := strings.Join(tt.Texts(), "\n"); !strings.Contains(all, wt.Dir()) || !strings.Contains(all, "独立副本") {
		t.Fatal("the dialog does not say where it runs:", all)
	}
	// A cmd terminal, the resident host's too, joins rows its own way.
	a.quick = quickEditor(termconfig.Command{Label: "两行", Text: "echo 1\necho 2", Enter: true})
	a.quick.run = true
	tt.Frame()
	if all := strings.Join(tt.Texts(), "\n"); !strings.Contains(all, "echo 1 & echo 2") {
		t.Fatal("cmd would get:", all)
	}
}

// clearKey is the platform's key that clears the terminal, and the
// binding to add where MyGo has none (Linux).
func clearKey(opts *vterm.Options) (ui.Modifiers, ui.Key) {
	mods, key := ui.Cmd, ui.KeyK
	if runtime.GOOS != "darwin" {
		mods |= ui.Shift
		if runtime.GOOS != "windows" {
			opts.Keybinds = append(opts.Keybinds, vterm.Keybind{Mods: mods, Key: key, Action: vterm.ActionClearScreen, Performable: true})
		}
	}
	return mods, key
}

func TestClearedCommandsStayGone(t *testing.T) {
	opts := vterm.Options{}
	mods, key := clearKey(&opts)
	term, tk, tt := shownTerminal(t, opts, "$ deploy --token hunter2\r\ndone\r\n$ ls\r\na\r\n$ ")
	tk.term.marks.Add("$ deploy --token hunter2", false)
	tk.term.marks.Add("$ ls", false)
	tt.Frame()
	a := &tk.termTools
	for i, want := range []string{"$ ls", "$ deploy --token hunter2"} {
		if err := tt.Click("上一命令"); err != nil {
			t.Fatal(err)
		}
		settleSearch(t, tt, a)
		if a.query != want || a.mark != i+1 || term.SearchStatus().Selected != 1 {
			t.Fatalf("jumped to %q (%d) %+v", a.query, a.mark, term.SearchStatus())
		}
	}
	// The user's clear, with the command still in the find bar.
	if err := tt.ClickWith(0, "关闭终端搜索"); err != nil {
		t.Fatal(err)
	}
	settleSearch(t, tt, a)
	tt.Click("上一命令")
	settleSearch(t, tt, a)
	tt.Click("上一命令")
	settleSearch(t, tt, a)
	tt.ClickAt(400, 300)
	tt.Key(mods, key)
	tt.Frame()
	if strings.Contains(term.Text(), "hunter2") {
		t.Fatal("not cleared")
	}
	if a.find || a.query != "" || tt.HasText("上一命令") || strings.Contains(strings.Join(tt.Texts(), "\n"), "hunter2") {
		t.Fatalf("still there: find=%v query=%q %v", a.find, a.query, tt.Texts())
	}
	// A clear the marks do not hear of, as cls on Windows: the rows are gone,
	// and with them the commands.
	term.Feed([]byte("make secret\r\n$ "))
	tk.term.marks.Add("$ make secret", false)
	tt.Frame()
	tt.Click("上一命令")
	settleSearch(t, tt, a)
	if a.query != "$ make secret" {
		t.Fatalf("query %q", a.query)
	}
	term.Feed([]byte("\x1b[H\x1b[2J\x1b[3J$ "))
	for range 3 {
		settleSearch(t, tt, a)
	}
	if a.query != "" {
		t.Fatalf("the find bar kept %q", a.query)
	}
	tt.Click("上一命令")
	settleSearch(t, tt, a)
	if a.query != "" || a.problem == "" {
		t.Fatalf("brought back %q", a.query)
	}
}

func TestReopeningSearchAfterClearDropsStaleCommand(t *testing.T) {
	opts := vterm.Options{}
	term, tk, tt := shownTerminal(t, opts, "$ deploy --token hunter2\r\n$ ")
	tk.term.marks.Add("$ deploy --token hunter2", false)
	tt.Frame()
	a := &tk.termTools
	if err := tt.Click("上一命令"); err != nil {
		t.Fatal(err)
	}
	settleSearch(t, tt, a)
	if a.mark != 1 || a.query != "$ deploy --token hunter2" {
		t.Fatalf("not on the command: %q (%d)", a.query, a.mark)
	}
	// Clear the terminal without hearing of it yet (the real clear posts its
	// callback), then reopen the find bar while the command mark is still set.
	term.Feed([]byte("\x1b[H\x1b[2J\x1b[3J$ "))
	tt.Frame()
	if err := tt.ClickWith(0, withKey("搜索终端", "F")); err != nil {
		t.Fatal(err)
	}
	settleSearch(t, tt, a)
	if a.query != "" || strings.Contains(strings.Join(tt.Texts(), "\n"), "hunter2") {
		t.Fatalf("stale command in search after reopening: %q %v", a.query, tt.Texts())
	}
	a.cleared(term)
	settleSearch(t, tt, a)
	if a.query != "" || strings.Contains(strings.Join(tt.Texts(), "\n"), "hunter2") {
		t.Fatalf("stale command came back after the clear callback: %q %v", a.query, tt.Texts())
	}
}

// Closing the find bar, or switching its options, drops a command it showed:
// clearing the terminal afterwards must not bring the command back.
func TestClosedSearchForgetsTheCommand(t *testing.T) {
	opts := vterm.Options{}
	mods, key := clearKey(&opts)
	term, tk, tt := shownTerminal(t, opts, "$ deploy --token hunter2\r\ndone\r\n$ ls\r\na\r\n$ ")
	tk.term.marks.Add("$ deploy --token hunter2", false)
	tk.term.marks.Add("$ ls", false)
	tt.Frame()
	a := &tk.termTools
	for range 2 {
		if err := tt.Click("上一命令"); err != nil {
			t.Fatal(err)
		}
		settleSearch(t, tt, a)
	}
	if a.mark != 2 || !strings.Contains(a.query, "hunter2") {
		t.Fatalf("not on the command: %q (%d)", a.query, a.mark)
	}
	// Esc closes the find bar and forgets what it showed.
	tt.Key(0, ui.KeyEscape)
	settleSearch(t, tt, a)
	if a.find || a.query != "" {
		t.Fatalf("kept %q after closing: %v", a.query, a.find)
	}
	// The user's clear, then a new find: nothing of the command remains.
	tt.ClickAt(400, 300)
	tt.Key(mods, key)
	tt.Frame()
	if strings.Contains(term.Text(), "hunter2") {
		t.Fatal("not cleared")
	}
	tt.Key(ui.Cmd, ui.KeyF)
	settleSearch(t, tt, a)
	if !a.find || a.query != "" || strings.Contains(strings.Join(tt.Texts(), "\n"), "hunter2") {
		t.Fatalf("came back: find=%v query=%q %v", a.find, a.query, tt.Texts())
	}
	// Switching Aa or .* while showing a command drops it too.
	for _, toggle := range []struct {
		label, line, row string
		on               *bool
	}{{"Aa", "make secret", "$ make secret", &a.matchCase}, {".*", "regex secret", "$ regex secret", &a.regex}} {
		term.Feed([]byte(toggle.line + "\r\n$ "))
		tk.term.marks.Add(toggle.row, false)
		tt.Frame()
		if err := tt.Click("上一命令"); err != nil {
			t.Fatal(err)
		}
		settleSearch(t, tt, a)
		if a.query != toggle.row || a.mark != 1 {
			t.Fatalf("jumped to %q (%d), want %q", a.query, a.mark, toggle.row)
		}
		if err := tt.Click(toggle.label); err != nil {
			t.Fatal(err)
		}
		settleSearch(t, tt, a)
		if a.query != "" || a.mark != 0 || !*toggle.on {
			t.Fatalf("%s left %q (%d), on=%v", toggle.label, a.query, a.mark, *toggle.on)
		}
	}
}

// The frames that draw while a large scrollback is searched do not wait for
// the search, and only the last of what was typed runs.
func TestLargeSearchLeavesTheUI(t *testing.T) {
	var b strings.Builder
	for i := range 50000 {
		fmt.Fprintf(&b, "Row %d abcdefgh\r\n", i)
	}
	term, tk, tt := shownTerminal(t, vterm.Options{Scrollback: 50000 * 1024}, b.String())
	a := &tk.termTools
	a.find, a.regex, a.matchCase = true, true, true
	block, ran := make(chan struct{}), make(chan string, 8)
	a.background(func(string) func(*terminalTools) { <-block; return func(*terminalTools) { ran <- "stale" } })
	for _, q := range []string{"R", "Ro", "Row 1", `Row 12\d45 `} {
		a.query = q
		a.runSearch() // does not wait for the work under way
		tt.Frame()
	}
	if !a.working() || len(a.matches) != 0 {
		t.Fatal("the search ran in the frame")
	}
	close(block)
	settleSearch(t, tt, a)
	if len(ran) != 0 || len(a.matches) != 10 {
		t.Fatalf("stale answers %d, %d matches", len(ran), len(a.matches))
	}
	if st := term.SearchStatus(); st.Text != "Row 12945 " || st.Selected != 1 {
		t.Fatalf("%+v", st)
	}
	// Far up among many that say the same.
	a.query = "abcdefgh"
	a.runSearch()
	settleSearch(t, tt, a)
	a.step(-1)
	settleSearch(t, tt, a)
	if st := term.SearchStatus(); st.Selected != st.Total || st.Total < 40000 {
		t.Fatalf("%+v of %d", st, len(a.matches))
	}
}

func TestHistoryTerminalCloses(t *testing.T) {
	s := &Shell{}
	before := runtime.NumGoroutine()
	var terms []*vterm.Terminal
	for range 20 {
		ts := &termState{}
		ts.hist = s.historyTerminal(&wsView{}, &taskView{}, "", []byte("old\r\n"))
		if ts.hist == nil {
			t.Fatal("no history")
		}
		terms = append(terms, ts.hist)
		ts.closeHistory()
		if ts.hist != nil {
			t.Fatal("kept")
		}
	}
	for _, term := range terms {
		select {
		case <-term.Done():
		case <-time.After(5 * time.Second):
			t.Fatal("the replay still waits")
		}
	}
	for deadline := time.Now().Add(5 * time.Second); runtime.NumGoroutine() > before+5; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d goroutines, %d before", runtime.NumGoroutine(), before)
		}
	}
}

func TestPrintedWindowsPaths(t *testing.T) {
	for _, tt := range []struct {
		text, link string
		cols, at   int
		want       string
	}{
		{`C:\src\a.go:14:6: bad`, "a.go:14:6", 80, 7, `C:\src\a.go:14:6`},
		{`at (C:/src/a.go:14:6)`, "/src/a.go:14:6", 80, 6, `C:/src/a.go:14:6`},
		{`"\\box\share\x\a.go:3"`, "a.go:3", 80, -1, `\\box\share\x\a.go:3`},
		{`{"f":"C:\\src\\a.go"}`, "a.go", 80, -1, `C:\\src\\a.go`},
		{`pkg\sub\a.go:2 ok`, "a.go:2", 80, -1, `pkg\sub\a.go:2`},
		{`--- file=pkg\a.go:2`, "a.go:2", 80, -1, `pkg\a.go:2`},
		{`C:\src.d\a.go:14:6`, "src.d", 80, -1, `C:\src.d\a.go:14:6`},
		{`src\.eslintrc.js`, "eslintrc.js", 80, -1, `src\.eslintrc.js`},
		{"plain a.go:1\nC:\\src\\a.go:1", "a.go:1", 80, 6, "a.go:1"},
		{"plain a.go:1\nC:\\src\\a.go:1", "a.go:1", 80, 7, `C:\src\a.go:1`},
		{"C:\\one\\a.go:1\nC:\\two\\a.go:1", "a.go:1", 80, 7, `C:\one\a.go:1|C:\two\a.go:1`},
		{"data.go:1 a.go:14 a.go:1", "a.go:1", 80, -1, "a.go:1"},
		// A row's end cuts the name, or its line.
		{`C:\src\long.go:14:6`, "ng.go:14:6", 9, 0, `C:\src\long.go:14:6`},
		{`C:\src\a.go:14:6`, "a.go:1", 13, 7, `C:\src\a.go:14:6`},
	} {
		var got []string
		for _, p := range pathsAround(tt.text, tt.link, tt.cols, tt.at) {
			got = append(got, p.path)
		}
		if strings.Join(got, "|") != tt.want {
			t.Errorf("%q in %q: got %q, want %q", tt.link, tt.text, got, tt.want)
		}
	}
}

func TestWindowsFiles(t *testing.T) {
	there := []string{`C:\src\a.go`, `C:\Program Files\App\a.go`, `D:\work\a.go`, `D:\work\pkg\a.go`}
	exists := func(p string) bool { return slices.Contains(there, p) }
	for _, tt := range []struct{ text, want string }{
		{`C:\src\a.go:14:6`, `C:\src\a.go:14:6`},
		{`in C:\Program Files\App\a.go:14:6`, `C:\Program Files\App\a.go:14:6`},
		{`pkg\a.go:14:6`, `D:\work\pkg\a.go:14:6`},
		{`a.go:14:6`, `D:\work\a.go:14:6`},
		// Not the one of that name in the terminal's folder.
		{`C:\gone\a.go:14:6`, `C:\gone\a.go:14:6`},
		{"C:\\gone\\a.go:14:6\nC:\\src\\a.go:14:6", `C:\src\a.go:14:6`},
		{"C:\\src\\a.go:14:6\npkg\\a.go:14:6", `C:\src\a.go:14:6|D:\work\pkg\a.go:14:6`},
	} {
		got := windowsFiles(pathsAround(tt.text, "a.go:14:6", 80, -1), `D:\work`, exists)
		if strings.Join(got, "|") != tt.want {
			t.Errorf("%q: got %q, want %q", tt.text, got, tt.want)
		}
	}
}

// A real click: MyGo recognizes the link, and only hands over its last part.
func TestClickedWindowsPath(t *testing.T) {
	var term *vterm.Terminal
	var link string
	var paths []printedPath
	term, _, tt := shownTerminal(t, vterm.Options{OpenLink: func(l string) bool {
		link, paths = l, printedPaths(term, l)
		return true
	}}, "C:\\one\\deep\\a.go:14:6\r\nsee C:\\src\\a.go:14:6 ok\r\n")
	for y := float32(30); y < 120 && link == ""; y += 4 {
		// Only the second row has the name in this column.
		tt.HoldModifiers(ui.Cmd)
		tt.Move(100, y)
		tt.ClickAtWith(ui.Cmd, 100, y)
		tt.Frame()
		if len(paths) == 1 && paths[0].path == `C:\src\a.go:14:6` {
			return
		}
		link = ""
	}
	t.Fatalf("clicked %q, took for %+v", link, paths)
}

func TestOptionSideKeys(t *testing.T) {
	var sent []string
	left, right := false, false
	on := optionSideKeys("left", func() (bool, bool) { return left, right }, func(b []byte) { sent = append(sent, string(b)) })
	right = true
	if on(ui.Alt, ui.KeyB) || len(sent) != 0 {
		t.Fatal("the other side's key was taken from the layout")
	}
	left, right = true, false
	for _, k := range []struct {
		mods ui.Modifiers
		key  ui.Key
		want string
	}{
		{ui.Alt, ui.KeyB, "\x1bb"}, {ui.Alt | ui.Shift, ui.KeyB, "\x1bB"}, {ui.Alt | ui.Ctrl, ui.KeyB, "\x1b\x02"}, {ui.Alt, ui.KeyPeriod, "\x1b."},
		{ui.Alt | ui.Shift, ui.KeyPeriod, "\x1b>"}, {ui.Alt, ui.Key3, "\x1b3"}, {ui.Alt | ui.Shift, ui.Key3, "\x1b#"}, {ui.Alt, ui.KeyBackspace, "\x1b\x7f"},
	} {
		sent = nil
		if !on(k.mods, k.key) || len(sent) != 1 || sent[0] != k.want {
			t.Errorf("%v+%v sent %q, want %q", k.mods, k.key, sent, k.want)
		}
	}
	sent = nil
	if on(ui.Alt, ui.KeyLeft) || on(ui.Alt|ui.Super, ui.KeyB) || on(0, ui.KeyB) || len(sent) != 0 {
		t.Fatal("took a key that is not its own", sent)
	}
	p := termconfig.Default()
	p.Alt, p.AltSide = true, "right"
	s := &Shell{terminalPrefs: terminalPreferences{loaded: true, active: p}}
	var o vterm.Options
	s.configureTerminal(&o)
	if o.OptionAsAlt || (o.OnKey != nil) != (runtime.GOOS == "darwin") {
		t.Fatal("one side became both")
	}
}

// A frame without marks leaves them as they were; one with none clears them.
func TestHostFramesCarryMarks(t *testing.T) {
	var book termmarks.Book
	book.Add("$ ls", false)
	set, _ := book.Set()
	s, hs := &Shell{}, &hostScreen{watch: 2}
	s.hostFramePush(hs, mesh.TerminalFramePush{Watch: 2, Commands: &set})
	s.hostFramePush(hs, mesh.TerminalFramePush{Watch: 2})
	s.hostFramePush(hs, mesh.TerminalFramePush{Watch: 1, Commands: &termmarks.Set{}})
	if len(hs.marks.Marks) != 1 {
		t.Fatal("lost the marks")
	}
	s.hostFramePush(hs, mesh.TerminalFramePush{Watch: 2, Commands: &termmarks.Set{}})
	if len(hs.marks.Marks) != 0 {
		t.Fatal("kept cleared marks")
	}
}

func TestTerminalFilesDialog(t *testing.T) {
	s, v := &Shell{}, &wsView{}
	a := &terminalTools{files: []string{`C:\one\a.go:1`, `C:\` + strings.Repeat(`long-folder-name\`, 12) + `a.go:1`}}
	tt := ui.NewTester(func(c *ui.Context) {
		pal := useTheme(c, app.Appearance{})
		if len(a.files) > 0 {
			s.terminalFilesDialog(c, pal, v, a)
		}
	}, 800, 560)
	tt.Frame()
	for _, file := range a.files {
		if r, ok := tt.Find(file); !ok || r.X < 160 || r.X+r.W > 640 {
			t.Errorf("%q is outside the dialog: %+v", file, r)
		}
	}
	if err := tt.Click(a.files[0]); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.files != nil {
		t.Fatal("still asking")
	}
}
