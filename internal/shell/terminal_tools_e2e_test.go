//go:build e2e && !windows

package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	vterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/termconfig"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/termmarks"
	"github.com/yiyiSmallti/precinct-alcove/internal/progstatus"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// markedRows are the commands marked in what term shows, the newest first.
func markedRows(b *termmarks.Book, term *vterm.Terminal) (rows []string) {
	set, _ := b.Set()
	text := term.Text()
	for _, r := range set.Find(text) {
		rows = append(rows, text[r.Start:r.End])
	}
	return rows
}

func TestTerminalToolsPTY(t *testing.T) {
	conn, err := progstatus.NewConn([]string{"/bin/sh", "-c", `printf '$ first\n\033]133;C\007one\n$ second\n\033]133;C\033\\two\n';read -r line;echo "received=$line";read -r end`}, t.TempDir(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	m := &app.MarkedConn{Conn: conn, Book: &termmarks.Book{}}
	term, err := vterm.New(vterm.Options{Conn: m})
	if err != nil {
		conn.Close()
		t.Fatal(err)
	}
	m.Attach(term)
	defer term.Close()
	tk := &taskView{term: &termState{term: term, marks: m.Book}}
	s := &Shell{}
	v := &wsView{}
	tt := ui.NewTester(func(c *ui.Context) { s.terminalGrid(c, useTheme(c, app.Appearance{}), v, tk, term, true, true) }, 720, 480)
	wait := func(text string) {
		t.Helper()
		for i := 0; i < 150; i++ {
			tt.Frame()
			if strings.Contains(term.Text(), text) {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("missing %q in %q", text, term.Text())
	}
	settle := func() { t.Helper(); settleSearch(t, tt, &tk.termTools) }
	wait("two")
	if got := markedRows(m.Book, term); len(got) != 2 || got[1] != "$ first" {
		t.Fatal(got)
	}
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Frame()
	tt.Frame()
	tt.Type("$ ")
	tt.Frame()
	tt.Frame()
	if st := term.SearchStatus(); st.Total != 2 || st.Selected != 1 {
		t.Fatalf("search: %+v, open=%v query=%q", st, tk.termTools.find, tk.termTools.query)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	tt.Frame()
	if st := term.SearchStatus(); st.Selected != 2 {
		t.Fatal(st)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Frame()
	if tk.termTools.find || term.SearchStatus().Total != 0 {
		t.Fatal("search still open")
	}
	if err := tt.Click("上一命令"); err != nil {
		t.Fatal(err)
	}
	settle()
	if st := term.SearchStatus(); st.Text != "$ second" || st.Total != 1 {
		t.Fatal(st)
	}
	a := &tk.termTools
	a.query = "f.rst|second"
	a.regex = true
	a.runSearch()
	settle()
	if len(a.matches) != 2 || term.SearchStatus().Text != "second" {
		t.Fatal(term.SearchStatus())
	}
	a.step(1)
	settle()
	if term.SearchStatus().Text != "first" {
		t.Fatal(term.SearchStatus())
	}
	a.closeSearch()
	a.quick = quickEditor(termconfig.Command{Label: "回显", Text: "hello", Enter: true})
	a.quick.run = true
	tt.Frame()
	tt.Frame()
	if err := tt.Click("确认执行"); err != nil {
		t.Fatal(err)
	}
	wait("received=hello")
}

func TestTerminalZshMarkers(t *testing.T) {
	if _, err := os.Stat("/bin/zsh"); err != nil {
		t.Skip("zsh unavailable")
	}
	dir := t.TempDir()
	sub := "folder %20"
	if err := os.Mkdir(filepath.Join(dir, sub), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", dir)
	t.Setenv("SHELL_SESSIONS_DISABLE", "1")
	t.Setenv("ZDOTDIR", dir)
	if err := os.WriteFile(filepath.Join(dir, ".zshrc"), []byte("PROMPT='ready> '\n"), 0600); err != nil {
		t.Fatal(err)
	}
	l := termsess.Launch{Program: termsess.Shell, SettingsFile: filepath.Join(dir, "session", "settings.json")}
	p := termconfig.Default()
	p.Shell = "/bin/zsh"
	conn, err := progstatus.NewConn(app.TerminalCommand(l, p), dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	m := &app.MarkedConn{Conn: conn, Book: &termmarks.Book{}}
	term, err := vterm.New(vterm.Options{Conn: m})
	if err != nil {
		conn.Close()
		t.Fatal(err)
	}
	// Close hangs up the PTY asynchronously. Wait for zsh to finish
	// writing its login session before TempDir cleans up HOME.
	defer func() {
		term.Close()
		select {
		case <-conn.Exited():
		case <-time.After(5 * time.Second):
			t.Error("zsh did not exit")
		}
	}()
	m.Attach(term)
	sent := false
	for i := 0; i < 200; i++ {
		if !sent && strings.Contains(term.Text(), "ready>") {
			term.Send([]byte("cd 'folder %20' && echo 42\r"))
			sent = true
		}
		if got := markedRows(m.Book, term); len(got) > 0 && strings.Contains(got[0], "echo 42") && filepath.Base(term.Dir()) == sub {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("missing command marker or working directory, prompt seen=%v dir=%q", sent, filepath.Base(term.Dir()))
}
