package shell

import (
	"context"
	"errors"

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
	browser        *diffBrowser
	selOld         bool
	// since is the upstream branch the changes are shown against, "" when it
	// is the task's baseline.
	since string
	// at is the file the overlay opens on, when the rail's 改动 sent it here.
	at string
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
		d.err = tx("这个任务没在独立副本里跑，没有改动可以对比")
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
	upstream := w != nil && s.settings.Git.CompareUpstream
	since := ""
	at := d.at
	if d.browser != nil {
		at = d.browser.activePath()
	}
	go func() {
		var index *worktree.Viewer
		var err error
		if d.layerSession != "" {
			index, err = s.App.LayerViewer(context.Background(), d.layerWS, d.layerSession)
		} else if !d.terminal && !inPlace {
			info := d.info
			if upstream {
				// A branch nobody pushed has none: its baseline stays.
				if base, name, e := worktree.UpstreamBase(&info, w.Dir); e == nil {
					info.Base, since = base, name
				}
			}
			index, err = s.App.WorkspaceViewer(d.ws, info)
		} else {
			index, err = worktree.OpenViewer(d.info)
		}
		var browser *diffBrowser
		if err == nil {
			browser = s.newDiffBrowser(index, at)
		}
		s.post(func() {
			if s.diff != d {
				return
			}
			d.clearDiffSelection()
			d.loading, d.browser, d.res = false, browser, nil
			if err != nil {
				d.err = tx(err.Error())
				return
			}
			d.res, d.since = &index.Diff, since
			d.at = ""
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
					s.diff.mergeErr = tx(err.Error())
				}
			}
		})
	}()
}

// mergeTaskByID is MergeTask for a task id, for the diff overlay.
func (s *Shell) mergeTaskByID(wsID, taskID string) error {
	meta, ok := s.App.Tasks.Get(wsID, taskID)
	if !ok {
		return errors.New(tx("任务记录不存在"))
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
	pageHeader(c, pal, head{mark: func() { headIcon(c, icBranch) }, parents: []crumb{{label: d.title}}, title: tx("改动"), actions: func() {
		if d.loading {
			ui.Spinner(c).Size(13, 13).TextColor(pal.running)
		}
		if button(c, btnSecondary, tx("刷新")).Clicked() {
			s.reloadDiff()
		}
		if d.ws != "" && !d.terminal && d.plugin == "" {
			if usableButton(c, btnPrimary, tx("合并到工作区"), !d.merging).Clicked() {
				s.mergeDiff(d)
			}
		}
		if iconButton(c, pal, icClose, tx("关闭"), false).Clicked() {
			s.diff = nil
		}
	}})
	switch {
	case d.err != "":
		ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			emptyState(c, icAlert, t.Danger, tx("看不到改动"), d.err, nil)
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
	uncommitted := tx("没有未提交的改动")
	if d.res.Uncommitted {
		uncommitted = tx("有未提交的改动")
	}
	s.diffBrowserView(c, pal, d, uncommitted)
}
