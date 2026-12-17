package shell

import (
	"context"
	"fmt"
	"strconv"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/linediff"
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
	// shown holds what the reader opened in the diffs: the gaps between
	// their hunks and the lines past a fold.
	shown map[string]bool
	// at is the file the overlay opens on, when the rail's 改动 sent it here.
	at string
}

// expanded is what the reader opened in this overlay's diffs, made on the
// first click in one.
func (d *diffState) expanded() map[string]bool {
	if d.shown == nil {
		d.shown = map[string]bool{}
	}
	return d.shown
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

func (s *Shell) openPanelDiff(ws, title string, wt *worktree.Info, plugin, id string) {
	s.diff = &diffState{ws: ws, title: title, info: *wt, plugin: plugin, panelID: id}
	s.reloadDiff()
}

// reloadDiff starts one read for the open overlay. The caller holds s.mu.
func (s *Shell) reloadDiff() {
	d := s.diff
	if d == nil || d.info.Path == "" && d.layerSession == "" || d.loading {
		return
	}
	d.loading, d.err = true, ""
	// An in-place HEAD comparison reads the workspace itself. Only the
	// exact host-side directory qualifies, never a checkout alias.
	w := s.find(d.ws)
	inPlace := w != nil && w.Dir == d.info.Path && d.info.Base == "HEAD"
	go func() {
		var res *worktree.Diff
		var err error
		if d.layerSession != "" {
			res, err = s.App.LayerDiff(context.Background(), d.layerWS, d.layerSession)
		} else if !d.terminal && !inPlace {
			res, err = s.App.WorkspaceDiff(d.ws, &d.info)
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
			if s.diff == d {
				s.diff.merging = false
				if s.reviewMergeError(wsID, taskID, err) {
					s.diff = nil
					return
				}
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
	pageHeader(c, pal, head{mark: func() { headIcon(c, icBranch) }, parents: []crumb{{label: d.title}}, title: "改动", actions: func() {
		if d.loading {
			ui.Spinner(c).Size(13, 13).TextColor(pal.running)
		}
		if button(c, btnSecondary, "刷新").Clicked() {
			s.reloadDiff()
		}
		if d.ws != "" && !d.terminal && d.plugin == "" {
			if usableButton(c, btnPrimary, "合并到工作区", !d.merging).Clicked() {
				s.mergeDiff(d)
			}
		}
		if iconButton(c, pal, icClose, "关闭", false).Clicked() {
			s.diff = nil
		}
	}})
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
		ui.Row(c).Padding(4, 12).Children(func() {
			ui.Text(c, d.mergeErr).FontSize(12).TextColor(t.Danger).Selectable()
		})
	}
	uncommitted := "没有未提交的改动"
	if d.res.Uncommitted {
		uncommitted = "有未提交的改动"
	}
	ui.Scroll(c).Grow(1).Children(func() {
		ui.Column(c).Padding(16, 20, 24).Gap(12).Children(func() {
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
						ui.Text(c, path).FontSize(12.5).SingleLine().Grow(1).MinWidth(0)
						changeStat(c, pal, pal.content, f.Added, f.Removed)
					})
				}
			})
			// Per-file diffs, each under the head naming its file.
			for _, f := range d.res.Files {
				f := f
				col := ui.Column(c).Key("d:" + f.Path).Gap(4)
				if d.at == f.Path {
					col.ScrollIntoView()
					d.at = ""
				}
				col.Children(func() {
					switch {
					case f.Binary:
						nameDiffFile(c, pal, f.Path)
						ui.Text(c, "二进制文件").FontSize(12).TextColor(t.TextMuted)
					case f.TooBig:
						nameDiffFile(c, pal, f.Path)
						ui.Text(c, "文件太大，未显示").FontSize(12).TextColor(t.TextMuted)
					default:
						s.diffText(c, pal, d, f.Path, f.Text)
					}
				})
			}
		})
	})
}

// nameDiffFile names a file whose diff is not drawn.
func nameDiffFile(c *ui.Context, pal *palette, path string) {
	ui.Text(c, path).FontSize(12.5).FontWeight(600)
}

// diffText draws one file's diff the one way every diff is drawn, its
// lines in two columns of numbers, the added on the done tone and the
// removed on danger, the words that changed within them deeper still. A
// click on a line picks it, a second one in the same file the range to it,
// for a comment (ADR 0018); picked and commented lines are tinted, and the
// box a comment is written in opens under the last of them.
func (s *Shell) diffText(c *ui.Context, pal *palette, d *diffState, file, text string) {
	t := c.Theme()
	s.drawDiff(c, pal, diffDraw{
		lines: linediff.Patch(text),
		path:  file,
		dir:   d.info.Path,
		ws:    d.ws,
		key:   "diff:" + file,
		open:  d.expanded(),
		pick:  func(l linediff.Line) { pickLine(d, file, l.Number()) },
		label: func(l linediff.Line) string { return file + ":" + strconv.Itoa(l.Number()) },
		ground: func(l linediff.Line) ui.Color {
			n := l.Number()
			switch {
			case n > 0 && d.selFile == file && n >= d.selFrom && n <= d.selTo:
				return t.Accent.Alpha(0.18)
			case n > 0 && commented(d, file, n):
				return pal.waiting.Alpha(0.14)
			}
			return ui.Transparent
		},
		afterAll: func() {
			if d.selFile == file {
				s.commentBox(c, pal, d, text)
			}
		},
	})
}
