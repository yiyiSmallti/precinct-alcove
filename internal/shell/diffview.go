package shell

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/review"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

// The diff view (SPEC 3.4): what a worktree task changed, read-only. It is
// one overlay for the window, opened from the task's menu or a panel row;
// the diff is computed off the UI thread, 刷新 recomputes it, and merging
// into the workspace is reachable from its header.

type diffState struct {
	ws, taskID string // the task's identity, for merging
	// layerWS and layerSession name a session layer whose changes are
	// shown against its folder (ADR 0015); merged at each turn's end.
	layerWS, layerSession string
	title                 string
	info                  worktree.Info
	res                   *worktree.Diff
	err                   string
	loading               bool
	merging               bool
	mergeErr              string
	// plugin and panelID name a plugin's panel task (its diff opened from
	// the panel); its comments go to the plugin as onTaskEdit{review}.
	plugin, panelID string
	// terminal is set for a terminal session's folder, diffed against its
	// HEAD: comments go into its TUI, and there is nothing to merge.
	terminal bool
	// The review (ADR 0018 决定 4): the task's comments, the lines picked
	// in a file (selFrom–selTo, 0 when none) and the comment being written.
	comments       []review.Comment
	selFile        string
	selFrom, selTo int
	draft          string
	reviewErr      string
	reviewLoaded   bool
}

// diffStatusLabels are the file statuses in the file list.
var diffStatusLabels = map[string]string{
	"added":    "新增",
	"modified": "修改",
	"deleted":  "删除",
	"renamed":  "重命名",
}

// OpenTaskDiff opens the diff of a task that has a worktree; one without
// says so instead of a diff.
func (s *Shell) OpenTaskDiff(wsID, taskID string) {
	s.post(func() { s.openTaskDiff(wsID, taskID) })
}

func (s *Shell) openTaskDiff(wsID, taskID string) {
	meta, ok := s.App.Tasks.Get(wsID, taskID)
	if !ok {
		return
	}
	d := &diffState{ws: wsID, taskID: taskID, title: meta.Title}
	s.diff = d
	if meta.Worktree == nil {
		d.err = "这个任务没在独立副本里跑，没有改动可以对比"
		return
	}
	d.info = *meta.Worktree
	s.reloadDiff()
}

// openTerminalDiff shows a terminal session's uncommitted changes, for
// comments sent into its TUI (ADR 0018 决定 4).
func (s *Shell) openTerminalDiff(v *wsView, tk *taskView) {
	if tk.meta.Worktree != nil {
		s.openTaskDiff(v.ws.ID, tk.meta.ID)
		return
	}
	s.diff = &diffState{ws: v.ws.ID, taskID: tk.meta.ID, title: taskTitle(tk), terminal: true,
		info: worktree.Info{Path: tk.term.dir, Base: "HEAD"}}
	s.reloadDiff()
}

func (s *Shell) openPanelDiff(title string, wt *worktree.Info, plugin, id string) {
	s.diff = &diffState{title: title, info: *wt, plugin: plugin, panelID: id}
	s.reloadDiff()
}

// reloadDiff starts one read for the open overlay. The caller holds s.mu.
func (s *Shell) reloadDiff() {
	d := s.diff
	if d == nil || d.info.Path == "" && d.layerSession == "" || d.loading {
		return
	}
	d.loading, d.err = true, ""
	go func() {
		var res *worktree.Diff
		var err error
		if d.layerSession != "" {
			res, err = s.App.LayerDiff(context.Background(), d.layerWS, d.layerSession)
		} else {
			res, err = worktree.DiffWorktree(&d.info)
		}
		s.post(func() {
			if s.diff != d {
				return
			}
			d.loading, d.res = false, res
			if err != nil {
				d.err = err.Error()
			}
			s.loadReview(d)
		})
	}()
}

// mergeDiff merges the shown branch into the workspace, like the task
// menu's 合并到工作区.
func (s *Shell) mergeDiff(d *diffState) {
	wsID, taskID := d.ws, d.taskID
	d.merging, d.mergeErr = true, ""
	go func() {
		err := s.mergeTaskByID(wsID, taskID)
		s.post(func() {
			if s.diff != nil {
				s.diff.merging = false
				if err != nil {
					s.diff.mergeErr = err.Error()
				}
			}
		})
	}()
}

// mergeTaskByID is MergeTask for a task id, for the diff overlay.
func (s *Shell) mergeTaskByID(wsID, taskID string) error {
	meta, ok := s.App.Tasks.Get(wsID, taskID)
	if !ok {
		return fmt.Errorf("任务记录不存在")
	}
	w, err := s.App.Workspaces.Find(wsID)
	if err != nil {
		return err
	}
	return s.App.MergeTask(w, &meta)
}

// diffOverlay renders the diff viewer in place of the page.
func (s *Shell) diffOverlay(c *ui.Context, pal *palette, d *diffState) {
	t := c.Theme()
	topBar(c, pal, func() {
		ui.Text(c, "改动 · "+d.title).FontSize(14).Bold().Grow(1).SingleLine().MinWidth(0)
		if d.loading {
			ui.Spinner(c).Size(13, 13).TextColor(pal.running)
		}
		if button(c, btnSecondary, "刷新").Clicked() {
			s.reloadDiff()
		}
		if d.ws != "" && !d.terminal {
			if usableButton(c, btnPrimary, "合并到工作区", !d.merging).Clicked() {
				s.mergeDiff(d)
			}
		}
		if iconButton(c, pal, icClose, "关闭", false).Clicked() {
			s.diff = nil
		}
	})
	switch {
	case d.err != "":
		ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			emptyState(c, icAlert, t.Danger, "看不到改动", d.err, nil)
		})
		return
	case d.res == nil:
		ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Spinner(c).Size(15, 15).TextColor(pal.running)
		})
		return
	}
	if d.mergeErr != "" {
		ui.Row(c).Padding(6, 12).Children(func() {
			ui.Text(c, d.mergeErr).FontSize(12).TextColor(t.Danger).Selectable()
		})
	}
	uncommitted := "没有未提交的改动"
	if d.res.Uncommitted {
		uncommitted = "有未提交的改动"
	}
	ui.Scroll(c).Grow(1).Children(func() {
		ui.Column(c).Padding(16, 20, 24).Gap(14).Children(func() {
			s.reviewPanel(c, pal, d)
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				tag(c, pal, d.info.Branch)
				ui.Text(c, "基线 "+d.res.BaseShort+" · "+uncommitted).FontSize(12).TextColor(t.TextMuted)
			})
			if len(d.res.Files) == 0 {
				ui.Text(c, "没有改动").FontSize(13).TextColor(t.TextMuted)
			}
			// The file list.
			ui.Column(c).Gap(2).Children(func() {
				for _, f := range d.res.Files {
					f := f
					ui.Row(c).Key("f:" + f.Path).Height(24).Gap(8).AlignItems(ui.Center).Children(func() {
						label := diffStatusLabels[f.Status]
						if label == "" {
							label = f.Status
						}
						tag(c, pal, label)
						path := f.Path
						if f.OldPath != "" {
							path = f.OldPath + " → " + f.Path
						}
						ui.Text(c, path).FontSize(12.5).Font(pal.mono).SingleLine().Grow(1).MinWidth(0)
						ui.Text(c, fmt.Sprintf("+%d -%d", f.Added, f.Removed)).FontSize(11.5).TextColor(t.TextMuted)
					})
				}
			})
			// Per-file diffs.
			for _, f := range d.res.Files {
				f := f
				ui.Column(c).Key("d:" + f.Path).Gap(4).Children(func() {
					ui.Text(c, f.Path).FontSize(12.5).FontWeight(600).Font(pal.mono)
					switch {
					case f.Binary:
						ui.Text(c, "二进制文件").FontSize(12).TextColor(t.TextMuted)
					case f.TooBig:
						ui.Text(c, "文件太大，未显示").FontSize(12).TextColor(t.TextMuted)
					default:
						s.diffText(c, pal, d, f.Path, f.Text)
					}
				})
			}
		})
	})
}

// diffText renders one file's unified diff, added lines in the done tone
// and removed in danger, headers muted. A click on a line picks it, a
// second one in the same file the range to it, for a comment (ADR 0018);
// picked and commented lines are tinted.
func (s *Shell) diffText(c *ui.Context, pal *palette, d *diffState, file, text string) {
	t := c.Theme()
	ui.Column(c).Gap(0).Radius(8).Background(pal.code).Padding(8, 10).Children(func() {
		for i, l := range review.Lines(text) {
			n := l.Number()
			row := ui.Row(c).Key(i).Padding(0, 4).Radius(3)
			switch {
			case n > 0 && d.selFile == file && n >= d.selFrom && n <= d.selTo:
				row.Background(t.Accent.Alpha(0.18))
			case n > 0 && commented(d, file, n):
				row.Background(pal.waiting.Alpha(0.14))
			}
			if n > 0 {
				row.Cursor(ui.CursorPointer).Focusable().Label(file + ":" + strconv.Itoa(n))
				if row.Clicked() {
					pickLine(d, file, n)
				}
			}
			row.Children(func() {
				// A numbered line is picked with a click, so only the
				// headers select as text.
				txt := ui.Text(c, l.Text).FontSize(11.5).Font(pal.mono)
				if n == 0 {
					txt.Selectable()
				}
				switch {
				case strings.HasPrefix(l.Text, "+") && !strings.HasPrefix(l.Text, "+++"):
					txt.TextColor(pal.done)
				case strings.HasPrefix(l.Text, "-") && !strings.HasPrefix(l.Text, "---"):
					txt.TextColor(t.Danger)
				case strings.HasPrefix(l.Text, "@@"):
					txt.TextColor(t.Accent)
				default:
					txt.TextColor(t.TextMuted)
				}
			})
			if d.selFile == file && n > 0 && n == d.selTo {
				s.commentBox(c, pal, d, text)
			}
		}
	})
}
