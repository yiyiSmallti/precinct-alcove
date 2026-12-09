package shell

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// The task panel (SPEC 3.4): everything the user runs, in one place. The
// first group is the user's own tasks across the workspaces; each
// task_source plugin then has one group per (plugin, origin), children
// under their parents ordered by order. The panel never applies an edit
// locally: buttons and plan edits go to the pushing plugin (onTaskEdit)
// and the row waits for the plugin's next upsert.

// PageTasks is the sidebar's 任务 page.
const PageTasks = "tasks"

// panelFilterTerminal shows only terminal sessions in the task panel.
const panelFilterTerminal = "terminal"

// panelExecutorLabel names an executor: the registered runtime's title, or
// the raw kind marked 未登记.
func (s *Shell) panelExecutorLabel(kind string) string {
	if kind == "" {
		return ""
	}
	return s.runtimeTitle(kind)
}

// panelActionClick sends a task's button to its plugin.
func (s *Shell) PanelActionClick(plugin, id, action string) {
	go s.App.EditPanelTask(context.Background(), plugin, id, map[string]any{"action": action})
}

// panelExecutorChange asks the plugin to run the task on kind instead.
func (s *Shell) PanelExecutorChange(plugin, id, kind string) {
	go s.App.EditPanelTask(context.Background(), plugin, id, map[string]any{"executor": kind})
}

// panelCancelClick asks the plugin to cancel the task.
func (s *Shell) PanelCancelClick(plugin, id string) {
	go s.App.EditPanelTask(context.Background(), plugin, id, map[string]any{"cancel": true})
}

// panelMoveClick asks the plugin to move the task before or after its
// neighbouring sibling (change.order is the target index).
func (s *Shell) PanelMoveClick(t *app.PanelTask, delta int) {
	sibs := s.panelSiblings(t)
	idx := -1
	for i, id := range sibs {
		if id == t.ID {
			idx = i
		}
	}
	target := idx + delta
	if idx < 0 || target < 0 || target >= len(sibs) {
		return
	}
	go s.App.EditPanelTask(context.Background(), t.Plugin, t.ID, map[string]any{"order": target})
}

// panelSiblings are the ids of the task's siblings in panel order.
func (s *Shell) panelSiblings(t *app.PanelTask) []string {
	var out []string
	for _, o := range s.App.PanelTasks() {
		if o.Plugin == t.Plugin && o.ParentID == t.ParentID {
			out = append(out, o.ID)
		}
	}
	return out
}

// panelPluginGroups groups the pushed tasks by (plugin, origin), in first
// seen order of the sorted list the host hands out.
func (s *Shell) panelPluginGroups() []panelGroup {
	type key struct{ plugin, origin string }
	var out []panelGroup
	seen := map[key]int{}
	for _, t := range s.App.PanelTasks() {
		k := key{t.Plugin, t.Origin}
		i, ok := seen[k]
		if !ok {
			out = append(out, panelGroup{plugin: t.Plugin, origin: t.Origin})
			i = len(out) - 1
			seen[k] = i
		}
		out[i].tasks = append(out[i].tasks, t)
	}
	return out
}

type panelGroup struct {
	plugin, origin string
	tasks          []app.PanelTask
}

// panelBuiltin is the user's own tasks across the workspaces, open tasks
// first, then by last activity.
func (s *Shell) panelBuiltin() []panelBuiltinRow {
	var out []panelBuiltinRow
	for _, w := range s.workspaces {
		v := s.views[w.ID]
		for _, meta := range s.index[w.ID] {
			row := panelBuiltinRow{ws: w.ID, wsName: w.Name, id: meta.ID, title: meta.Title, runtime: meta.RuntimeKind(), updated: meta.UpdatedAt}
			if meta.Worktree != nil {
				row.branch = meta.Worktree.Branch
			} else if s.layerUnmerged(w.ID, meta.ID) {
				// Marked as a worktree's branch is: changes not yet in the
				// folder (ADR 0015 「界面」).
				row.branch = "会话层未合回"
			}
			if v != nil {
				if tk := v.tasks[meta.ID]; tk != nil {
					row.running = tk.session.Running() || tk.starting
					short := endedShort(tk.session)
					switch {
					case v.waiting(tk):
						row.mark, row.state, row.waiting = markWait, "等你"+v.waitWord(tk), true
					case tk.err != "" || short != nil && short.IsError:
						row.mark, row.state = markFail, "出错"
					case short != nil && !row.running:
						row.mark, row.state = markRest, "已停止"
					}
					if tk.term != nil {
						row.term = true
						row.program = tk.meta.Terminal.Program
						row.mark, row.state = s.termStatus(v, tk)
						row.running = tk.term.term != nil
					}
				}
			}
			if s.panelFilter == panelFilterTerminal && !row.term {
				continue
			}
			row.queued = s.App.TaskQueued(w.ID, meta.ID)
			out = append(out, row)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].waiting != out[j].waiting {
			return out[i].waiting
		}
		if out[i].running != out[j].running {
			return out[i].running
		}
		return out[i].updated.After(out[j].updated)
	})
	return out
}

type panelBuiltinRow struct {
	ws, wsName, id, title, runtime, branch string
	running, queued, waiting               bool
	// A terminal session: its program and state.
	term           bool
	program, state string
	mark           mark
	updated        time.Time
}

// tasksView is the panel page.
func (s *Shell) tasksView(c *ui.Context, pal *palette) {
	t := c.Theme()
	topBar(c, pal, func() {
		ui.Icon(c, icList).Size(15, 15).TextColor(t.TextMuted)
		ui.Text(c, "任务").FontSize(14).Bold().Grow(1)
	})
	builtin := s.panelBuiltin()
	groups := s.panelPluginGroups()
	if s.panelFilter == panelFilterTerminal {
		groups = nil // plugins' tasks are not terminal sessions
	}
	// With a filter on, its chips stay even when nothing passes it.
	if len(builtin) == 0 && len(groups) == 0 && s.panelFilter == "" {
		ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			emptyState(c, icList, pal.done, "还没有任务", "你开的任务、助手和云端 bot 的计划会出现在这里。", func() {
				if ui.PrimaryButton(c, "新任务").Tooltip(withKey("新任务", "N")).Clicked() {
					s.newTaskHere()
				}
			})
		})
		return
	}
	pageColumn(c, pal, "", "", func() {
		ui.Row(c).Gap(6).Children(func() {
			for _, f := range []struct{ key, label string }{{"", "全部"}, {panelFilterTerminal, "终端会话"}} {
				shown := f.label
				if n := s.panelCount(f.key); n > 0 {
					shown += fmt.Sprintf(" %d", n)
				}
				chip := ui.Row(c).Key("pf:"+f.key).Height(26).Padding(0, 12).AlignItems(ui.Center).Radius(13).Border(1, pal.hairline).Cursor(ui.CursorPointer).Focusable().Label("筛选 " + f.label)
				if s.panelFilter == f.key {
					chip.Background(pal.selected)
				} else if chip.Hovered() {
					chip.Background(pal.hover)
				}
				chip.Children(func() { ui.Text(c, shown).FontSize(12) })
				if chip.Clicked() {
					s.panelFilter = f.key
				}
			}
		})
		if len(builtin) == 0 && len(groups) == 0 {
			ui.Text(c, "还没有终端会话。").TextColor(c.Theme().TextMuted)
		}
		if len(builtin) > 0 {
			sectionLabel(c, "我开的任务")
			for _, row := range builtin {
				s.panelBuiltinRow(c, pal, row)
			}
		}
		for _, g := range groups {
			label := s.pluginTitle(g.plugin)
			if g.origin != "" {
				label += " · " + g.origin
			}
			if b := s.face(g.plugin); b != nil {
				// A plugin's group under its picture (Index's for her
				// assistant), as in the sidebar.
				ui.Row(c).Padding(14, 8, 4).Gap(6).AlignItems(ui.Center).Children(func() {
					avatar(c, b, 16)
					ui.Text(c, label).FontSize(11.5).FontWeight(600).TextColor(t.TextMuted)
				})
			} else {
				sectionLabel(c, label)
			}
			for i := range g.tasks {
				s.panelTaskRow(c, pal, &g.tasks[i])
			}
		}
	})
}

// panelCount is how many of the user's own tasks a filter of the panel
// shows.
func (s *Shell) panelCount(filter string) int {
	saved := s.panelFilter
	s.panelFilter = filter
	n := len(s.panelBuiltin())
	s.panelFilter = saved
	return n
}

// panelBuiltinRow is one of the user's own tasks.
func (s *Shell) panelBuiltinRow(c *ui.Context, pal *palette, row panelBuiltinRow) {
	t := c.Theme()
	card := ui.Row(c).Key("pb:"+row.ws+row.id).Padding(8, 10).Gap(8).AlignItems(ui.Center).Radius(10).Cursor(ui.CursorPointer).Focusable().Label(row.title).Transition(fade)
	if card.Hovered() {
		card.Background(pal.hover).Border(1, pal.hairline.Alpha(1.6))
	} else {
		card.Background(pal.content.Alpha(0.6)).Border(1, pal.hairline)
	}
	card.Children(func() {
		if row.term && row.program != termsess.Shell {
			agentMark(c, row.program, 18)
		} else if row.term {
			ui.Icon(c, icTerminal).Size(15, 15).TextColor(t.TextMuted).Shrink(0)
		}
		ui.Column(c).Gap(2).Grow(1).MinWidth(0).Children(func() {
			ui.Text(c, row.title).FontSize(13).FontWeight(500).SingleLine()
			meta := row.wsName + " · " + s.panelExecutorLabel(row.runtime) + " · " + when(row.updated)
			if row.term {
				meta = row.wsName + " · 终端会话 · " + termsess.Title(row.program) + " · " + when(row.updated)
			}
			if row.branch != "" {
				meta += " · " + row.branch
			}
			ui.Text(c, meta).FontSize(11.5).TextColor(t.TextMuted).SingleLine()
		})
		if row.branch != "" && flatButton(c, "查看改动").Clicked() {
			s.openTaskDiff(row.ws, row.id)
		}
		switch {
		case row.term, row.waiting:
			statusPill(c, pal, row.mark, row.state)
		case row.queued:
			statusPill(c, pal, markRest, "排队中")
		case row.running:
			statusPill(c, pal, markRun, "进行中")
		case row.state != "":
			statusPill(c, pal, row.mark, row.state)
		}
	})
	if card.Clicked() {
		if v := s.view(row.ws); v != nil {
			s.openTask(v, row.id)
		}
	}
}

// panelTaskRow is one pushed task: title, state, executor and worktree,
// its buttons, deliverable and detail, and the plan-edit controls of an
// editable task.
func (s *Shell) panelTaskRow(c *ui.Context, pal *palette, task *app.PanelTask) {
	th := c.Theme()
	depth := 0
	if task.ParentID != "" {
		depth = 1
	}
	row := ui.Column(c).Key("pt:"+task.Plugin+task.ID).Padding(8, float32(10+depth*18), 8, 10).Gap(6).Radius(10)
	row.Background(pal.content.Alpha(0.6)).Border(1, pal.hairline)
	if task.Offline {
		row.Opacity(0.55)
	}
	row.Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Gap(2).Grow(1).MinWidth(0).Children(func() {
				ui.Text(c, task.Title).FontSize(13).FontWeight(500).SingleLine()
				var meta []string
				if task.Executor != "" {
					meta = append(meta, s.panelExecutorLabel(task.Executor))
				}
				if task.Worktree != "" {
					meta = append(meta, task.Worktree)
				}
				if len(meta) > 0 {
					ui.Text(c, strings.Join(meta, " · ")).FontSize(11.5).TextColor(th.TextMuted).SingleLine()
				}
			})
			state := sidecar.PanelTaskStates[task.State]
			if state == "" {
				state = task.State
			}
			if wt := s.App.PanelTaskWorktree(task.Plugin, task.WorkspaceID, task.Worktree); wt != nil {
				if flatButton(c, "查看改动").Clicked() {
					s.openPanelDiff(task.Title, wt, task.Plugin, task.ID)
				}
			}
			statusPill(c, pal, panelTaskMark(task.State), state)
		})
		if task.Offline || task.Restored {
			label := "来源离线"
			if task.Restored {
				label = "等待插件确认"
			}
			ui.Row(c).Children(func() {
				ui.Text(c, label).FontSize(11.5).TextColor(th.TextMuted)
			})
		}
		if task.PendingEdit {
			ui.Row(c).Children(func() {
				ui.Text(c, "已提交，等待采纳").FontSize(11.5).TextColor(pal.waiting)
			})
		}
		if task.EditTimedOut {
			ui.Row(c).Children(func() {
				ui.Text(c, "引擎尚未确认这项改动").FontSize(11.5).TextColor(th.Danger)
			})
		}
		if task.EditRefused != "" {
			ui.Row(c).Children(func() {
				ui.Text(c, "未采纳："+task.EditRefused).FontSize(11.5).TextColor(th.Danger)
			})
		}
		if task.Deliverable != nil {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, task.Deliverable.Summary).FontSize(12).TextColor(th.Text).Grow(1).MinWidth(0)
				if task.Deliverable.URL != "" && flatButton(c, "打开链接").Clicked() {
					openURL(task.Deliverable.URL)
				}
			})
		}
		if len(task.Actions) > 0 && !task.Offline {
			ui.Row(c).Gap(6).Children(func() {
				for _, a := range task.Actions {
					a := a
					style := a.Style
					if style == "" {
						style = "default"
					}
					if styledButton(c, a.Label, style).Clicked() {
						s.PanelActionClick(task.Plugin, task.ID, a.ID)
					}
				}
			})
		}
		if task.Editable && !task.Offline {
			s.panelEditControls(c, pal, task)
		}
		if task.Detail != "" {
			key := "dt:" + task.Plugin + task.ID
			open := s.panelDetails[key]
			label := "详情 ▸"
			if open {
				label = "详情 ▾"
			}
			if flatButton(c, label).Clicked() {
				s.panelDetails[key] = !open
			}
			if open {
				ui.Text(c, task.Detail).FontSize(12).TextColor(th.TextMuted).Selectable()
			}
		}
	})
}

// panelEditControls are the plan edits of an editable task: the executor
// dropdown, 取消 and moving among its siblings.
func (s *Shell) panelEditControls(c *ui.Context, pal *palette, task *app.PanelTask) {
	th := c.Theme()
	ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "执行者").FontSize(11.5).TextColor(th.TextMuted)
		cur := task.Executor
		chip := ui.Row(c).Key("ex:"+task.Plugin+task.ID).Height(24).Padding(0, 7, 0, 9).Gap(4).AlignItems(ui.Center).Radius(12).
			Cursor(ui.CursorPointer).Focusable().Label("执行者").Shrink(0)
		chip.Background(pal.code).Border(1, pal.hairline)
		chip.Children(func() {
			ui.Text(c, s.panelExecutorLabel(cur)).FontSize(11.5).FontWeight(500).TextColor(th.Text).SingleLine()
			ui.Icon(c, icChevron).Size(10, 10).TextColor(pal.subtle).Shrink(0)
		})
		chip.PopoverMenuButton(func(mn *ui.Menu) {
			for _, rt := range s.readyRuntimes() {
				kind := rt.Kind
				if mn.Item(rt.Title).Radio(kind == cur).Chosen() {
					s.PanelExecutorChange(task.Plugin, task.ID, kind)
				}
			}
		})
		if flatButton(c, "取消").Clicked() {
			s.PanelCancelClick(task.Plugin, task.ID)
		}
		if flatButton(c, "上移").Clicked() {
			s.PanelMoveClick(task, -1)
		}
		if flatButton(c, "下移").Clicked() {
			s.PanelMoveClick(task, +1)
		}
	})
}

// openURL opens an http/https deliverable in the system browser.
func openURL(raw string) {
	if !strings.HasPrefix(raw, "http://") && !strings.HasPrefix(raw, "https://") {
		return
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", raw)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", raw)
	default:
		cmd = exec.Command("xdg-open", raw)
	}
	_ = cmd.Start()
}

// panelTaskMark is the mark of a panel task's state.
func panelTaskMark(state string) mark {
	switch state {
	case "running", "planning":
		return markRun
	case "waiting", "awaiting_start":
		return markWait
	case "done":
		return markDone
	case "failed":
		return markFail
	}
	return markRest
}
