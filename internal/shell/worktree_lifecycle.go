package shell

import (
	"context"
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

// A long deletion reserves only its own keys. On failure, queued writes
// resume normally. On success, the tombstones reject earlier snapshots.
func (ts *transcriptSaves) lockAvailable(keys []string) {
	ts.mu.Lock()
	for {
		var wait chan struct{}
		for _, k := range keys {
			if wait = ts.removing[k]; wait != nil {
				break
			}
		}
		if wait == nil {
			return
		}
		ts.mu.Unlock()
		<-wait
		ts.mu.Lock()
	}
}

func (o *projectOptions) pending() *app.WorktreeDraft {
	d := o.take()
	if d.Base == "" {
		d.Base = o.defaultBase
	}
	if d.Base == "" {
		d.Base = "HEAD"
	}
	return &d
}

// beginCopy counts the checkout in the saves Alcove waits for before it
// quits: a cancelled setup is stopped and its checkout recorded first.
// done may be called more than once.
func (s *Shell) beginCopy(t *taskView) (ctx context.Context, done func()) {
	ctx = context.Background()
	if t.meta.PendingWorktree == nil {
		return ctx, func() {}
	}
	ctx, t.copyCancel = context.WithCancel(ctx)
	s.saves.pending.Add(1)
	return ctx, sync.OnceFunc(s.saves.pending.Done)
}

// Publish even a partially initialized checkout before allowing removal.
// The user can inspect its files and explicitly choose what to discard.
func (s *Shell) finishCopy(v *wsView, t *taskView, ctx context.Context, wt *worktree.Info, err error) error {
	s.now(func() {
		s.withLocalState(func() {
			if ctx.Err() != nil || v.tasks[t.meta.ID] != t || s.quitting.Load() {
				err = context.Canceled
			}
			if t.copyCancel != nil {
				t.copyCancel()
				t.copyCancel = nil
			}
			if wt != nil && v.tasks[t.meta.ID] == t {
				t.meta.Worktree, t.meta.PendingWorktree = wt, nil
				s.saveTask(v, t)
			}
		})
	})
	return err
}

func (s *Shell) finishCopyRemoval(v *wsView, t *taskView) {
	if t.removeOnStop {
		t.removeOnStop = false
		if !s.isRemote() && v.tasks[t.meta.ID] == t {
			s.removeTask(v, t)
		}
	}
}

func (s *Shell) askWorkspaceRemoval(v *wsView) bool {
	if !s.isRemote() {
		for _, t := range v.tasks {
			if t.copyCancel != nil {
				s.notice = "正在创建独立副本，请先停止任务再移除工作区"
				return true
			}
		}
		for _, m := range s.index[v.ws.ID] {
			if m.Worktree != nil {
				s.workspaceRemoval = v
				return true
			}
		}
	}
	return false
}

func (s *Shell) workspaceRemovalDialog(c *ui.Context, pal *palette) {
	v := s.workspaceRemoval
	open := !s.isRemote()
	ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.28)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		panel.Key("workspace-copy-remove").Width(480).MaxWidthPercent(92).Radius(radL).Background(pal.content).Border(1, pal.hairline).Clip()
		ui.Column(c).Padding(16, 20).Gap(12).Children(func() {
			heading(c, "确认移除工作区？", headingCard)
			ui.Text(c, "将移除「"+v.ws.Name+"」和任务记录。原工作区文件夹会保留。").FontSize(13)
			ui.Text(c, "将执行经你确认的归档脚本，并删除干净且已合并的独立副本及其本地分支。其他副本保留在磁盘上。").FontSize(13).TextColor(c.Theme().Danger)
			ui.Row(c).Gap(8).Children(func() {
				ui.Spacer(c)
				if button(c, btnSecondary, "取消").Clicked() {
					open = false
				}
				if button(c, btnDanger, "确认移除工作区").Clicked() {
					open = false
					if !s.isRemote() && s.views[v.ws.ID] == v {
						s.workspaceRemovalAccepted = true
						s.removeWorkspaceUndoable(v)
						s.workspaceRemovalAccepted = false
					}
				}
			})
		})
	})
	if !open {
		s.workspaceRemoval = nil
	}
}
