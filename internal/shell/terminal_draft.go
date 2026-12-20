package shell

import (
	"slices"

	vterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/progstatus"
	"github.com/yiyiSmallti/precinct-alcove/internal/termdaemon"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// What the user typed into an agent's terminal and did not send: mail that
// arrives by itself waits for it (RemoteTerminalSend).

// tappedMarked lets d see input written through a MarkedConn without
// replacing the marks it keeps.
type tappedMarked struct {
	*app.MarkedConn
	in *termsess.Draft
}

func (t tappedMarked) Write(p []byte) (int, error) {
	t.in.Write(p)
	return t.MarkedConn.Write(p)
}

func (t tappedMarked) Read(p []byte) (int, error) {
	n, err := t.MarkedConn.Read(p)
	if n > 0 {
		t.in.Output(p[:n])
	}
	return n, err
}

// tappedLink lets d see input written through the daemon's Link without
// losing its resize and theme methods.
type tappedLink struct {
	*termdaemon.Link
	in *termsess.Draft
}

func (t tappedLink) Write(p []byte) (int, error) {
	t.in.Write(p)
	return t.Link.Write(p)
}

// watchDraft has d follow what reaches the program. Where Alcove runs the
// pseudo-terminal or the daemon holds it, all of it passes opts.Conn; MyGo's
// own, on Windows, shows only the keys and the pastes: text an input method
// commits is not seen there.
func watchDraft(opts *vterm.Options, conn terminalConn, d *termsess.Draft) {
	if conn == nil {
		typed := opts.OnKey
		opts.OnKey = func(mods ui.Modifiers, key ui.Key) bool {
			if typed != nil && typed(mods, key) {
				return true
			}
			d.Write(keyBytes(mods, key))
			return false
		}
		opts.OnPaste = func(transfer.Data) bool {
			d.Write([]byte("\x1b[200~.\x1b[201~"))
			return false
		}
		return
	}
	switch c := opts.Conn.(type) {
	case *app.MarkedConn:
		opts.Conn = tappedMarked{MarkedConn: c, in: d}
	case *termdaemon.Link:
		c.Output = d.Output
		opts.Conn = tappedLink{Link: c, in: d}
	case *progstatus.Conn:
		opts.Conn = progstatus.Tapped{Conn: c, In: d}
	}
}

// sentApart tells d of input sent without the view's keys, where no conn
// shows it (seen says whether opts.Conn carries the program's input).
func sentApart(d *termsess.Draft, data []byte, seen bool) {
	if !seen {
		d.Write(data)
	}
}

// mailTerms are the terminal sessions whose program runs, for mail drawn
// while mu is held.
func (s *Shell) mailTerms() app.TerminalStates {
	out := app.TerminalStates{}
	s.withLocalState(func() {
		for _, v := range s.views {
			for _, tk := range v.tasks {
				if tk.isTerminal() && tk.term != nil && tk.term.term != nil {
					out.Add(s.termRemoteInfo(v, tk))
				}
			}
		}
	})
	return out
}

var symbolKeys = []ui.Key{ui.KeyMinus, ui.KeyEqual, ui.KeyComma, ui.KeyPeriod, ui.KeySlash, ui.KeySemicolon, ui.KeyQuote,
	ui.KeyBracketLeft, ui.KeyBracketRight, ui.KeyBackslash, ui.KeyBackquote}

// keyBytes is a key as far as a draft cares.
func keyBytes(mods ui.Modifiers, key ui.Key) []byte {
	switch {
	case key == ui.KeyEscape:
		return []byte{0x1b}
	case key == ui.KeyEnter && mods == 0:
		return []byte("\r")
	case key == ui.KeyEnter:
		return []byte("\x1b\r")
	case key == ui.KeyBackspace:
		return []byte{0x7f}
	case key == ui.KeyTab && mods == 0:
		return []byte("\t")
	case key == ui.KeyUp:
		return []byte("\x1b[A")
	case key == ui.KeyDown:
		return []byte("\x1b[B")
	case key == ui.KeyRight:
		return []byte("\x1b[C")
	case key == ui.KeyLeft:
		return []byte("\x1b[D")
	case mods == ui.Ctrl && key == ui.KeyC:
		return nil // copies while something is selected: unknown here
	case mods == ui.Ctrl && key >= ui.KeyA && key <= ui.KeyZ:
		return []byte{byte(key-ui.KeyA) + 1}
	case mods&(ui.Ctrl|ui.Super) != 0:
		return nil
	case key >= ui.Key0 && key <= ui.Key9 && mods == 0:
		return []byte{'0' + byte(key-ui.Key0)}
	case key >= ui.KeyA && key <= ui.KeyZ:
		return []byte{'a' + byte(key-ui.KeyA)}
	case key == ui.KeyBackslash && mods == 0:
		return []byte("\\")
	case key == ui.KeySpace || key >= ui.Key0 && key <= ui.Key9 || slices.Contains(symbolKeys, key):
		return []byte(" ")
	}
	return nil
}
