package shell

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

type desktopMirror struct {
	change       *desktopChange
	retry        int
	reconnecting bool
	offlineDraft map[*wsView]offlinePrompt
	uploading    map[*string]bool
	webError     string
}

type desktopChange struct {
	rc              *mesh.RemoteClient
	v               *wsView
	tk              *taskView
	remove, discard bool
}

func (s *Shell) canControlDesktop() bool {
	return !s.isRemote() || (s.remote.activeRole == mesh.RoleFull && clientAlive(s.remote.activeClient))
}

// RemoteTerminalStart launches in the receiving window's local workspace
// without switching the host user's current task, even while mirroring.
func (s *Shell) RemoteTerminalStart(ctx context.Context, req mesh.TerminalStartRequest) (string, error) {
	if _, ok := agents.Get(req.Program); !ok && req.Program != termsess.Shell {
		return "", errors.New("未支持的终端程序")
	}
	if why := s.App.TerminalCheck(ctx, req.WorkspaceID, req.Program); why != "" {
		return "", errors.New(why)
	}
	if req.Program != termsess.Shell && termsess.Find(ctx, req.Program) == "" {
		return "", errors.New("目标设备找不到 " + req.Program)
	}
	// The task's own worktree, read here: never a path the controller sent.
	var wt *worktree.Info
	if req.WorktreeTaskID != "" {
		parent, ok := s.App.Tasks.Get(req.WorkspaceID, req.WorktreeTaskID)
		if req.Program != termsess.Shell || !ok || parent.Worktree == nil {
			return "", errors.New("找不到当前任务的独立副本，无法打开终端")
		}
		wt = parent.Worktree
	}
	var tk *taskView
	s.now(func() {
		s.withLocalState(func() {
			if s.find(req.WorkspaceID) == nil && !s.hiddenWS[req.WorkspaceID] {
				if w, err := s.App.Workspaces.Find(req.WorkspaceID); err == nil {
					s.workspaces = append(s.workspaces, *w)
				}
			}
			if v := s.view(req.WorkspaceID); v != nil && !s.quitting.Load() {
				tk = s.startDeviceTerminal(v, req.Program, false, wt, "", "", req.First, &req.Options, nil)
			}
		})
	})
	if tk == nil {
		return "", errors.New("工作区不可用")
	}
	return s.waitDesktopTerminal(ctx, req.WorkspaceID, tk)
}

func (s *Shell) waitDesktopTerminal(ctx context.Context, ws string, tk *taskView) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	tick := time.NewTicker(40 * time.Millisecond)
	defer tick.Stop()
	for {
		s.mu.Lock()
		id, starting, alive, why := tk.meta.ID, tk.term.launching, tk.term.alive(), tk.term.err
		s.mu.Unlock()
		if !starting {
			if alive {
				// The controller immediately fetches the task list after the RPC.
				// Wait for the initial async metadata write to become visible.
				if _, ok := s.App.Tasks.Get(ws, id); ok {
					return id, nil
				}
				select {
				case <-ctx.Done():
					return "", ctx.Err()
				case <-tick.C:
					continue
				}
			}
			if why == "" {
				why = "终端未能启动"
			}
			return "", errors.New(why)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-tick.C:
		}
	}
}

func (s *Shell) RemoteTerminalText(ws, id string) (string, bool) {
	var text string
	var found bool
	s.mu.Lock()
	defer s.mu.Unlock()
	s.withLocalState(func() {
		if v := s.views[ws]; v != nil {
			if t := v.tasks[id]; t != nil && t.term != nil && t.term.term != nil {
				text = t.term.term.Text()
				found = true
			}
		}
	})
	return text, found
}

func (s *Shell) RemoteTaskChange(r mesh.TaskMutation, remove bool, perform func() error) error {
	var gen uint64
	var busy bool
	s.now(func() {
		s.withLocalState(func() {
			if v := s.views[r.WorkspaceID]; v != nil {
				if t := v.tasks[r.TaskID]; t != nil {
					busy = t.starting || t.copyCancel != nil || t.session.Running() || t.merging || t.run != nil || (t.term != nil && (t.term.launching || t.term.alive()))
				}
			}
			gen = s.saves.next()
		})
	})
	if busy {
		return errors.New("任务仍在运行，请先停止")
	}
	if !remove {
		return perform()
	}
	key := r.WorkspaceID + "\x00" + r.TaskID
	if err := s.saves.remove([]string{draftKey(r.WorkspaceID, r.TaskID), key, key + "\x00meta"}, gen, perform); err != nil {
		return err
	}
	s.now(func() {
		s.withLocalState(func() {
			s.detachSpaceChildren(tasks.Ref{Workspace: r.WorkspaceID, ID: r.TaskID})
			v := s.views[r.WorkspaceID]
			if v != nil && v.tasks[r.TaskID] != nil {
				s.removeTaskView(v, v.tasks[r.TaskID])
				return
			}
			// The host may never have opened the deleted task.
			index := s.index[r.WorkspaceID]
			for i, m := range index {
				if m.ID == r.TaskID {
					s.index[r.WorkspaceID] = append(index[:i], index[i+1:]...)
					break
				}
			}
		})
	})
	return nil
}

func (s *Shell) askRemoteChange(v *wsView, t *taskView, remove, discard bool) {
	if !s.canControlDesktop() {
		s.notice = tx("请确认连接正常且拥有完全控制权限")
		return
	}
	if s.remote.activeSnap == nil || s.remote.activeSnap.DesktopEpoch == "" {
		s.notice = tx("请先更新目标设备上的 Alcove")
		return
	}
	s.remote.change = &desktopChange{s.remote.activeClient, v, t, remove, discard}
}

func (s *Shell) remoteChangeDialog(c *ui.Context, pal *palette) {
	d := s.remote.change
	if d == nil {
		return
	}
	v, t := d.v, d.tk
	if !s.canControlDesktop() || s.remote.activeClient != d.rc || s.views[v.ws.ID] != v || v.tasks[t.meta.ID] != t {
		s.remote.change = nil
		return
	}
	action, method := tx("合并到工作区"), mesh.MethodTaskMerge
	if d.remove {
		action, method = tx("删除远端任务"), mesh.MethodTaskDelete
	}
	if d.discard {
		action = tx("丢弃未合并的改动并删除")
	}
	open := true
	ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.28)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		panel.Key("remote-task-confirm").Width(440).MaxWidthPercent(92).Radius(radL).Background(pal.content).Padding(20).Gap(12)
		heading(c, action, headingCard)
		ui.Text(c, fmt.Sprintf(tx("目标设备「%s」 · %s\n%s"), s.remote.activeName, s.wsName(v.ws), clipRunes(taskTitle(t), 100))).FontSize(13)
		if d.remove {
			ui.Text(c, tx("此操作无法撤销。")).FontSize(13).TextColor(c.Theme().Danger)
		}
		ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
			if button(c, btnSecondary, tx("取消")).Clicked() {
				open = false
			}
			if button(c, btnPrimary, action).Disabled(t.merging || t.session.Running()).Clicked() {
				open = false
				t.merging = true
				r := mesh.TaskMutation{WorkspaceID: v.ws.ID, TaskID: t.meta.ID, Discard: d.discard, Confirmed: true}
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
					defer cancel()
					err := d.rc.Call(ctx, method, r, nil)
					s.post(func() {
						t.merging = false
						if s.views[r.WorkspaceID] != v {
							return
						}
						if err != nil {
							t.err = describe(err)
							s.notice = fmt.Sprintf(tx("%s失败："), action) + t.err
							t.confirmDiscard = d.remove && !d.discard && clientAlive(d.rc) && (strings.Contains(err.Error(), "合并的改动") || strings.Contains(err.Error(), "合回的改动"))
							return
						}
						if d.remove {
							s.removeTaskView(v, t)
							s.detachSpaceChildren(spaceRef(v, t))
						}
						s.notice = fmt.Sprintf(tx("%s成功"), action)
						s.refreshActiveRemote()
					})
				}()
			}
		})
	})
	if !open {
		s.remote.change = nil
	}
}
