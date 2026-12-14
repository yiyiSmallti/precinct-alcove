package shell

import (
	"context"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

var gtdOptions = []struct {
	status      tasks.GTDStatus
	label, tone string
}{
	{tasks.GTDAuto, "自动判断", ""},
	{tasks.GTDNext, "下一步", "accent"},
	{tasks.GTDWaiting, "等待中", "waiting"},
	{tasks.GTDLater, "以后再做", ""},
	{tasks.GTDDone, "已完成", "done"},
}

func (s *Shell) gtdMenu(m *ui.Menu, v *wsView, tk *taskView) {
	disabled := tk.gtdSaving || (s.isRemote() && (s.remote.activeRole != mesh.RoleFull || s.remote.activeClient == nil))
	m.Submenu("GTD 状态", func(sub *ui.Menu) {
		for i, opt := range gtdOptions {
			if i == 1 {
				sub.Separator()
			}
			current := tk.meta.GTD == opt.status
			if sub.Item(opt.label).Radio(current).Disabled(disabled).Chosen() && !current && !disabled {
				s.setGTD(v, tk, opt.status)
			}
		}
	})
}

func gtdTag(c *ui.Context, pal *palette, tk *taskView) {
	if tk == nil || tk.meta.GTD == tasks.GTDAuto {
		return
	}
	for _, opt := range gtdOptions {
		if opt.status == tk.meta.GTD {
			toneTag(c, pal, opt.tone, opt.label)
			return
		}
	}
}

// Pinning is applied first. Approvals and failures still surface even
// if the user deferred a session before its executor needed attention.
func (row sidebarSession) priority() int {
	rank := gtdRank(row.status)
	if rank < 2 {
		return rank
	}
	switch row.tk.meta.GTD {
	case tasks.GTDNext:
		return 2
	case tasks.GTDWaiting:
		return 5
	case tasks.GTDLater:
		return 6
	case tasks.GTDDone:
		return 7
	}
	if row.status.mark == markDone {
		return 7
	}
	return rank + 1
}

func (s *Shell) setGTD(v *wsView, tk *taskView, status tasks.GTDStatus) {
	ws, id := v.ws.ID, tk.meta.ID
	device, rc := s.remote.activeID, s.remote.activeClient
	if tk.gtdSaving || (device != "" && (rc == nil || s.remote.activeRole != mesh.RoleFull)) {
		return
	}
	tk.gtdSaving = true
	finish := func(err error) {
		s.post(func() {
			tk.gtdSaving = false
			if device != s.remote.activeID || s.views[ws] != v || v.tasks[id] != tk {
				return
			}
			if err != nil {
				s.notice = "无法保存 GTD 状态：" + describe(err)
				return
			}
			tk.meta.GTD = status
			s.syncIndexMeta(ws, tk.meta)
		})
	}
	if device != "" {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			finish(rc.Call(ctx, mesh.MethodTaskGTD, mesh.TaskGTDRequest{WorkspaceID: ws, TaskID: id, Status: status}, nil))
		}()
		return
	}
	s.saves.background(ws+"\x00"+id+"\x00gtd", s.saves.next(), func() {
		finish(s.App.Tasks.SetGTD(ws, id, status))
	})
}
