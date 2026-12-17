//go:build darwin || linux

package termdaemon

import (
	"os"
	"strings"
	"testing"
	"time"

	vterm "github.com/egoist/mygo/plugins/terminal"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/termmarks"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// What the window decides of a start reaches the daemon, and what only the
// daemon sees of the output (commands, working directory) reaches every
// window that shows the terminal.
func TestProgramMarksAndDirectory(t *testing.T) {
	data, err := os.MkdirTemp("", "td")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(data)
	m := &Manager{Data: data}
	done := make(chan error, 1)
	go func() { done <- Serve(data, "1") }()
	await := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(8 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal(what)
			}
		}
	}
	await("start", func() bool { st, _ := m.Status(); return st.PID != 0 })
	defer func() {
		if err := m.Stop(); err != nil {
			t.Error(err)
		}
		<-done
	}()
	l := termsess.Launch{ID: "term-marks", Program: termsess.Shell, Dir: data}
	p := Program{Command: []string{"/bin/sh", "-c", `printf '\033]7;file:///tmp/a%%20b%%25\007$ first\n\033]133;C\007%s\n' "$GIVEN"; read -r end`}, Env: []string{"GIVEN=from-window"}}
	show := func(link *Link) (*vterm.Terminal, *termmarks.Book) {
		book := &termmarks.Book{}
		link.Marks = book
		opts := vterm.Options{Conn: link, ResizeByConn: true}
		term, err := vterm.New(opts)
		if err != nil {
			t.Fatal(err)
		}
		go link.Follow(term, opts, nil)
		await("marks, directory and output", func() bool {
			set, _ := book.Set()
			rows := set.Find(term.Text())
			return len(rows) == 1 && term.Dir() == "/tmp/a b%" && strings.Contains(term.Text(), "from-window")
		})
		select {
		case <-link.Started():
		case <-time.After(8 * time.Second):
			t.Fatal("the program's process was never told")
		}
		if pid := link.Pid(); pid <= 0 || pid == os.Getpid() {
			t.Fatalf("process %d", pid)
		}
		return term, book
	}
	link, err := m.OpenProgram("w", l, p, nil)
	if err != nil {
		t.Fatal(err)
	}
	term, _ := show(link)
	link.Detach()
	term.Close()
	if link, err = m.Open("w", l, true); err != nil {
		t.Fatal(err)
	}
	term, book := show(link)
	defer term.Close()
	link.Clear(vterm.ClearScreen)
	await("marks cleared with the screen", func() bool { return book.Len() == 0 })
	link.Detach()
}
