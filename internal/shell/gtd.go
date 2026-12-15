package shell

import (
	"context"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

var gtdOptions = []struct {
	status tasks.GTDStatus
	label  string
}{
	{tasks.GTDAuto, "自动判断"},
	{tasks.GTDNext, "下一步"},
	{tasks.GTDWaiting, "等待中"},
	{tasks.GTDLater, "以后再做"},
	{tasks.GTDDone, wordDone},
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

// gtdTag is the GTD category the user gave a task, as a quiet tag: a plan
// (下一步, 以后再做) is not a state, so it carries no state's color, and 等待中
// (waiting on others) never takes 等你's amber.
func gtdTag(c *ui.Context, pal *palette, tk *taskView) {
	if tk == nil || tk.meta.GTD == tasks.GTDAuto {
		return
	}
	for _, opt := range gtdOptions {
		if opt.status == tk.meta.GTD {
			tag(c, pal, opt.label)
			return
		}
	}
}

// Pinning is applied first. Approvals and failures still surface even
// if the user deferred a session before its executor needed attention.
func (row sidebarSession) priority() int {
	switch row.status.mark {
	case markWait:
		return gtdAttention
	case markFail:
		return gtdError
	case markRun:
		return gtdRunning
	}
	if row.status.word == wordWaitRuntime || row.status.word == wordQueued {
		return gtdWaiting
	}
	// A live turn temporarily supersedes the plan without modifying it.
	switch row.tk.meta.GTD {
	case tasks.GTDNext:
		return gtdNext
	case tasks.GTDWaiting:
		return gtdWaiting
	case tasks.GTDLater:
		return gtdLater
	case tasks.GTDDone:
		return gtdDone
	}
	if row.status.mark == markDone && row.tk.term == nil {
		return gtdDone
	}
	if row.status.mark == markRest && row.tk.term == nil && row.status.word == "" {
		return gtdNext
	}
	return gtdReady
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

const (
	gtdAttention = iota
	gtdError
	gtdNext
	gtdReady
	gtdRunning
	gtdWaiting
	gtdLater
	gtdDone
	gtdPinned
	gtdGroupCount
)

var gtdTitles = [gtdGroupCount]string{
	gtdPinned: "置顶", gtdAttention: wordWaits, gtdError: wordFailed, gtdNext: "下一步", gtdReady: "可继续",
	gtdRunning: wordRunning, gtdWaiting: "等待中", gtdLater: "以后再做", gtdDone: wordDone,
}

func (row sidebarSession) gtdGroup() int {
	if row.tk.meta.Pinned {
		return gtdPinned
	}
	return row.priority()
}

func (s *Shell) gtdCollapsed(group int) bool {
	return (group == gtdDone) != s.gtdToggled[group]
}

func (s *Shell) gtdSection(c *ui.Context, pal *palette, group int, rows []sidebarSession) {
	title := gtdTitles[group]
	folded := s.gtdCollapsed(group)
	head := ui.Row(c).Key("gtd:"+title).Height(26).Margin(4, 0, 0, 0).Padding(0, 8).Gap(4).AlignItems(ui.Center).Radius(radM).Cursor(ui.CursorPointer).Focusable().Label("GTD 分组：" + title)
	if head.Hovered() {
		head.Background(pal.hover)
	}
	head.Children(func() {
		arrow := ui.Icon(c, icChevron).Size(12, 12).TextColor(pal.subtle)
		if folded {
			arrow.Rotate(-90)
		}
		// Only what needs the user is colored: 等你 in its amber, 出错 in red.
		// A plan or a state that needs nothing is a quiet head.
		color := c.Theme().TextMuted
		switch group {
		case gtdAttention:
			color = tagInk(c.Theme(), pal, markColor(c, pal, markWait))
		case gtdError:
			color = c.Theme().Danger
		}
		ui.Text(c, title).FontSize(12).FontWeight(600).TextColor(color)
		ui.Text(c, strconv.Itoa(len(rows))).FontSize(11.5).TextColor(pal.subtle)
	})
	if head.Clicked() {
		s.gtdToggled[group] = !s.gtdToggled[group]
		folded = !folded
	}
	if !folded {
		for _, row := range rows {
			s.taskRow(c, pal, row)
		}
	}
}
