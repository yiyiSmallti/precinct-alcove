package shell

import (
	"github.com/egoist/mygo/ui"
	tabs "github.com/yiyiSmallti/precinct-alcove/internal/core/tablayout"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// A plain shell has only one surface. A rich CLI can show its transcript
// beside the same live PTY, without starting a second process.
func deskTerminal(v *wsView, id string) tabs.Tab {
	if tk := v.tasks[id]; tk.isTerminal() && termsess.Rich(tk.meta.Terminal.Program) {
		return tabs.Tab{Kind: tabs.Terminal, TaskID: id}
	}
	return deskTask(id)
}

func (d *workspaceDesk) terminalVisible(id string) bool {
	if d.layout == nil {
		return false
	}
	key := tabs.Tab{Kind: tabs.Terminal, TaskID: id}.Key()
	if d.windows[key] != nil {
		return true
	}
	g, _ := d.layout.Find(key)
	return g != nil && g.Active == key && (!d.layout.Zoom || d.layout.Focus == g.ID)
}

// screenVisible reports whether a split or a window of its own draws the
// session's screen as a task tab: one terminal is never drawn twice.
func (d *workspaceDesk) screenVisible(tk *taskView) bool {
	if d.layout == nil || !tk.isTerminal() {
		return false
	}
	if tk.term != nil && termView(tk) != viewTerminal || tk.term == nil && termsess.Rich(tk.meta.Terminal.Program) && !tk.hostScreenOn {
		return false
	}
	key := deskTask(tk.meta.ID).Key()
	if d.windows[key] != nil {
		return true
	}
	g, _ := d.layout.Find(key)
	return g != nil && g.Active == key && (!d.layout.Zoom || d.layout.Focus == g.ID)
}

// inactiveScreen reports whether the session's screen is in a split other
// than the one in use.
func (d *workspaceDesk) inactiveScreen(id string) bool {
	if d.layout == nil || d.secondary {
		return false
	}
	for _, t := range []tabs.Tab{{Kind: tabs.Terminal, TaskID: id}, deskTask(id)} {
		if g, _ := d.layout.Find(t.Key()); g != nil && g.Active == t.Key() {
			return g.ID != d.layout.Focus
		}
	}
	return false
}

func (d *workspaceDesk) focusTerminal(id string) {
	d.focusKey(tabs.Tab{Kind: tabs.Terminal, TaskID: id}.Key())
}

// focusKey brings the open tab with key to the front, in its split or in
// the window of its own.
func (d *workspaceDesk) focusKey(key string) {
	if w := d.windows[key]; w != nil {
		w.focus()
		return
	}
	g, _ := d.layout.Find(key)
	d.layout.Select(g, key)
	d.dirty = true
}

func (s *Shell) deskTerminalPane(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	switch {
	case tk.isTerminal() && tk.term != nil:
		s.terminalPane(c, pal, v, tk)
	case tk.isTerminal() && s.isRemote():
		hs := s.hostScreenFor(v, tk)
		if hs.err != "" {
			ui.Text(c, tx("看不到宿主上的终端：")+tx(hs.err)).FontSize(13).TextColor(c.Theme().Danger)
		} else if hs.term != nil {
			s.terminalGrid(c, pal, v, tk, hs.term, !tk.meta.Terminal.Exited && s.canControlDesktop(), true)
		}
	default:
		ui.Text(c, tx("这个终端没有连接")).FontSize(13).TextColor(pal.subtle).Padding(12, 16)
	}
}

func (d *workspaceDesk) focusScreen(el ui.Element, id string) {
	if d.layout == nil || d.secondary {
		el.AutoFocus()
		return
	}
	if t := d.selected(); t != nil && t.TaskID == id && (t.Kind == tabs.Terminal || t.Kind == tabs.Task && !d.terminalVisible(id)) {
		if d.transfer {
			el.Focus()
		} else {
			el.AutoFocus()
		}
	}
}

func (d *workspaceDesk) showHostScreen(tk *taskView) {
	if d.terminalVisible(tk.meta.ID) {
		d.focusTerminal(tk.meta.ID)
		return
	}
	tk.hostScreenOn = true
}
