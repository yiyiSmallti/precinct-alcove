package shell

import (
	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

// The line an agent left about where it is (`alcove task note`): the
// sidebar's second line or its tooltip, and the board row beside the title.

// taskProgress is the agent's latest line about tk, if it left one.
func (s *Shell) taskProgress(v *wsView, tk *taskView) (app.TaskProgress, bool) {
	if s.App == nil || v == nil || tk == nil {
		return app.TaskProgress{}, false
	}
	return s.App.TaskProgress(v.ws.ID, tk.meta.ID)
}

// progressText is the line with its stage before it.
func progressText(p app.TaskProgress) string {
	if p.Stage == "" {
		return p.Note
	}
	return p.Stage + " · " + p.Note
}

// progressTip is the line whole, and when it was written.
func progressTip(p app.TaskProgress) string {
	return progressText(p) + "\n" + tx("更新于 ") + when(p.At)
}

// sideDetail is a sidebar row's second line: the agent's line when it left
// one, else the state and branch.
func (s *Shell) sideDetail(v *wsView, tk *taskView, st taskStatus) string {
	if p, ok := s.taskProgress(v, tk); ok {
		return progressText(p) + " · " + when(p.At)
	}
	return taskDetail(tk, st)
}

// sideProgressTip puts the agent's line in a sidebar row's tooltip, when the
// row has no second line to show it, under what the tooltip said before.
func (s *Shell) sideProgressTip(r ui.Element, v *wsView, tk *taskView, title string) {
	p, ok := s.taskProgress(v, tk)
	if !ok {
		return
	}
	tip := progressTip(p)
	if s.settings.SidebarGTD {
		tip = s.wsName(v.ws) + " · " + title + "\n" + tip
	}
	r.Tooltip(tip)
}

// boardProgress is the agent's line on a board row, after its title.
func (s *Shell) boardProgress(c *ui.Context, pal *palette, r taskRow, width float32) {
	p, ok := s.taskProgress(r.v, r.tk)
	if !ok || width < 480 {
		return
	}
	line := progressText(p) + " · " + when(p.At)
	ui.Text(c, line).FontSize(11.5).TextColor(pal.subtle).SingleLine().Shrink(1).MinWidth(0).
		MaxWidth(max(120, width*0.4)).Ellipsis("…").Tooltip(progressTip(p)).Label(tx("进度：") + line)
}
