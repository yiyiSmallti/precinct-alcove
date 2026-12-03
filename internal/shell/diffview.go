package shell

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

// The diff view (SPEC 3.4): what a worktree task changed, read-only. It is
// one overlay for the window, opened from the task's menu or a panel row;
// the diff is computed off the UI thread, 刷新 recomputes it, and merging
// into the workspace is reachable from its header.

type diffState struct {
	ws, taskID string // the task's identity, for merging
	title      string
	info       worktree.Info
	res        *worktree.Diff
	err        string
	loading    bool
	merging    bool
	mergeErr   string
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
	meta, ok := s.App.Tasks.Get(wsID, taskID)
	if !ok {
		return
	}
	s.post(func() {
		if meta.Worktree == nil {
			s.diff = &diffState{ws: wsID, taskID: taskID, title: meta.Title, err: "这个任务没有独立 worktree，看不到 diff"}
			return
		}
		s.diff = &diffState{ws: wsID, taskID: taskID, title: meta.Title, info: *meta.Worktree}
	})
	s.reloadDiff()
}

// OpenPanelDiff opens the diff of a panel row's worktree, when the plugin's
// worktree name resolves in that workspace.
func (s *Shell) OpenPanelDiff(plugin, id string) {
	var wt *worktree.Info
	title := id
	for _, t := range s.App.PanelTasks() {
		if t.Plugin == plugin && t.ID == id {
			title = t.Title
			wt = s.App.PanelTaskWorktree(plugin, t.WorkspaceID, t.Worktree)
		}
	}
	if wt == nil {
		return
	}
	s.post(func() {
		s.diff = &diffState{title: title, info: *wt}
	})
	s.reloadDiff()
}

// CloseDiff closes the overlay.
func (s *Shell) CloseDiff() {
	s.post(func() { s.diff = nil })
}

// RefreshDiff recomputes the open diff.
func (s *Shell) RefreshDiff() { s.reloadDiff() }

// DiffOpen reports whether the diff overlay is up (tests).
func (s *Shell) DiffOpen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.diff != nil
}

// reloadDiff computes the open diff off the UI thread.
func (s *Shell) reloadDiff() {
	s.mu.Lock()
	d := s.diff
	if d == nil || d.err != "" {
		s.mu.Unlock()
		return
	}
	d.loading = true
	info := d.info
	s.mu.Unlock()
	go func() {
		res, err := worktree.DiffWorktree(&info)
		s.post(func() {
			if s.diff == nil || s.diff.info.Path != info.Path {
				return
			}
			s.diff.loading = false
			if err != nil {
				s.diff.err = err.Error()
				s.diff.res = nil
			} else {
				s.diff.res = res
			}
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
		if ui.Button(c, "刷新").Clicked() {
			s.RefreshDiff()
		}
		if d.ws != "" {
			if ui.Button(c, "合并到工作区").Disabled(d.merging).Clicked() {
				s.mergeDiff(d)
			}
		}
		if iconButton(c, pal, icClose, "关闭", false).Clicked() {
			s.CloseDiff()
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
					ui.Row(c).Key("f:"+f.Path).Height(24).Gap(8).AlignItems(ui.Center).Children(func() {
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
				ui.Column(c).Key("d:"+f.Path).Gap(4).Children(func() {
					ui.Text(c, f.Path).FontSize(12.5).FontWeight(600).Font(pal.mono)
					switch {
					case f.Binary:
						ui.Text(c, "二进制文件").FontSize(12).TextColor(t.TextMuted)
					case f.TooBig:
						ui.Text(c, "文件太大，未显示").FontSize(12).TextColor(t.TextMuted)
					default:
						s.diffText(c, pal, f.Text)
					}
				})
			}
		})
	})
}

// diffText renders one file's unified diff, added lines in the done tone
// and removed in danger, headers muted.
func (s *Shell) diffText(c *ui.Context, pal *palette, text string) {
	ui.Column(c).Gap(0).Radius(8).Background(pal.code).Padding(8, 10).Children(func() {
		for _, l := range strings.Split(text, "\n") {
			l := l
			row := ui.Text(c, l).FontSize(11.5).Font(pal.mono).Selectable()
			switch {
			case strings.HasPrefix(l, "+") && !strings.HasPrefix(l, "+++"):
				row.TextColor(pal.done)
			case strings.HasPrefix(l, "-") && !strings.HasPrefix(l, "---"):
				row.TextColor(c.Theme().Danger)
			case strings.HasPrefix(l, "@@"):
				row.TextColor(c.Theme().Accent)
			default:
				row.TextColor(c.Theme().TextMuted)
			}
		}
	})
}
