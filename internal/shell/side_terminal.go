package shell

import (
	vterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

func (s *Shell) newSideTerminal(v *wsView, tk *taskView, side *sideState) {
	if tk != nil && tk.meta.Worktree == nil && tk.meta.PendingWorktree != nil {
		s.notice = "任务的独立副本还没准备好，请稍后再开终端"
		return
	}
	if s.isRemote() {
		var source string
		if tk != nil && tk.meta.Worktree != nil {
			source = tk.meta.ID
		}
		s.startHostWithOptions(v, termsess.Shell, "", termsess.Options{}, side, source)
		return
	}
	var wt *worktree.Info
	if tk != nil {
		wt = tk.meta.Worktree
	}
	s.startTerminal(v, termsess.Shell, false, wt, "", "", "", side)
}

// Keep a delayed host reply in the column that requested the shell.
func (s *Shell) showSideTerminal(v *wsView, side *sideState, id string) {
	tab := sideTab{kind: tabTerminal, id: tabIDTerminal(id), task: id}
	if s.sideOf(v) == side {
		s.sideOpen(v, tab)
	} else {
		side.tab(tab)
	}
}

// MyGo measures one grid per terminal. Never let two views compete to
// resize the same PTY or receive its keystrokes.
func (s *Shell) terminalInSide(v *wsView, tk *taskView) bool {
	front := tk.side.front()
	return front != nil && front.kind == tabTerminal && front.task == tk.meta.ID && s.sideShown(v)
}

func (s *Shell) terminalOverview(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
		ui.Row(c).Padding(8, 16).AlignItems(ui.Center).Gap(8).Children(func() {
			heading(c, "任务概览", headingCard)
			ui.Spacer(c)
			if smallButton(c, btnSecondary, "将终端移回主区域").Clicked() {
				tk.side.closeTab(tabIDTerminal(tk.meta.ID))
			}
		})
		s.overviewContent(c, pal, v, tk, changes{})
	})
}

func (s *Shell) sideTerminal(c *ui.Context, pal *palette, v *wsView, taskID string) {
	tk := v.tasks[taskID]
	ui.Column(c).Key("side-terminal:" + taskID).Grow(1).MinHeight(0).Children(func() {
		switch {
		case v.desk.terminalVisible(taskID):
			if smallButton(c, btnSecondary, tx("前往终端标签")).Clicked() {
				v.desk.focusTerminal(taskID)
			}
			return
		case !tk.isTerminal() || tk.term == nil && !s.isRemote():
			ui.Text(c, tx("这个终端没有连接")).FontSize(12.5).TextColor(pal.subtle).Padding(12, 16)
			return
		case v.current != taskID && v.desk.screenVisible(tk):
			// Its own page draws it, in another split or window.
			ui.Text(c, tx("终端正在页面上显示")).FontSize(12.5).TextColor(pal.subtle).Padding(12, 16)
			if smallButton(c, btnSecondary, tx("前往终端标签")).Clicked() {
				v.desk.focusKey(deskTask(taskID).Key())
			}
			return
		case tk.term != nil:
			s.terminalPane(c, pal, v, tk)
		default:
			hs := s.hostScreenFor(v, tk)
			switch {
			case hs.err != "":
				ui.Text(c, tx("看不到宿主上的终端：")+hs.err).FontSize(12.5).TextColor(c.Theme().Danger).Padding(12, 16)
			case hs.term != nil:
				ui.Column(c).Key("side-hostterm:"+taskID).Grow(1).MinHeight(0).Padding(4, 8).Children(func() {
					// Host frames address absolute cells. A narrower grid loses
					// the ends of lines when the next frame moves the cursor.
					// Allow room for the default 13-point monospace cells.
					ui.ScrollBoth(c).Grow(1).MinHeight(0).Children(func() {
						el := vterm.View(c, hs.term).Fill().MinWidth(float32(hs.cols)*9 + 16).MinHeight(float32(hs.rows)*18 + 8)
						v.desk.focusScreen(el, taskID)
					})
				})
			}
		}
		if tk.meta.Terminal.Program == termsess.Shell && tk.meta.Terminal.Exited && v.current != taskID {
			if tk.term == nil {
				if s.canControlDesktop() && smallButton(c, btnSecondary, tx("继续")).Clicked() {
					s.resumeHostTerminal(v, tk)
				}
			} else if !tk.term.launching && tk.term.term == nil && smallButton(c, btnSecondary, tx("继续")).Clicked() {
				s.launchTerminal(v, tk, false, false, "")
			}
		}
	})
}

// A replay's reader waits for Close even after all bytes have been drawn.
// An install in progress borrows hist for its live PTY.
func (ts *termState) closeHistory() {
	if ts != nil && ts.hist != nil && !ts.installing {
		_ = ts.hist.Close()
		ts.hist = nil
	}
}
