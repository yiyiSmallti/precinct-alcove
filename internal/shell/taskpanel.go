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

// The task panel's filters besides 全部: terminal sessions only, tasks at
// work, and tasks waiting on the user.
const (
	panelFilterTerminal = "terminal"
	panelFilterRunning  = "running"
	panelFilterWaiting  = "waiting"
)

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
	go func() {
		if err := s.App.EditPanelTask(context.Background(), plugin, id, map[string]any{"action": action}); err != nil {
			s.post(func() { s.notice = "没送到插件：" + describe(err) })
		}
	}()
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
	return s.panelBuiltinFiltered(s.panelFilter)
}

// panelBuiltinFiltered is panelBuiltin under a filter of the panel, "" for
// the user's own tasks whatever they need.
func (s *Shell) panelBuiltinFiltered(filter string) []panelBuiltinRow {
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
					row.readOnly = s.readOnly(tk)
					if st, ok := s.statusOf(v, tk); ok && st.mark != markDone {
						row.mark, row.state, row.waiting = st.mark, st.word, st.mark == markWait
					}
					if tk.term != nil {
						row.term = true
						row.program = tk.meta.Terminal.Program
						row.mark, row.state = s.termStatus(v, tk)
						row.running = tk.term.term != nil
					}
				}
			}
			if !row.passes(filter) {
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

// passes reports whether a row shows under a filter of the panel.
func (r panelBuiltinRow) passes(filter string) bool {
	switch filter {
	case panelFilterTerminal:
		return r.term
	case panelFilterRunning:
		return r.running && !r.waiting
	case panelFilterWaiting:
		return r.waiting
	}
	return true
}

type panelBuiltinRow struct {
	ws, wsName, id, title, runtime, branch string
	running, queued, waiting               bool
	// A terminal session: its program and state.
	term           bool
	program, state string
	mark           mark
	updated        time.Time
	readOnly       bool
}

// tasksView is the panel page: the 分工全图 while anything is going, the
// filters, then the user's own tasks in three groups (等你处理, 运行中,
// 最近), the bots' cards under the bot that took them, and each plugin's
// tasks, every group a list in a box.
func (s *Shell) tasksView(c *ui.Context, pal *palette) {
	t := c.Theme()
	builtin := s.panelBuiltin()
	groups := s.panelPluginGroups()
	cards := s.botCards()
	if s.panelFilter != "" {
		// Plugins' tasks and the bots' cards are not the user's sessions:
		// a filter shows the user's own only.
		groups, cards = nil, nil
	}
	boardAgents, boardWorks := s.boardWorks()
	topBar(c, pal, func() {
		ui.Icon(c, icList).Size(15, 15).TextColor(t.TextMuted)
		ui.Text(c, "任务").FontSize(14).Bold().Grow(1)
		// The sidebar lists no workspaces (IA v2): a new task and a new
		// terminal session start from here, on the workspace new tasks go
		// to. A device the window shows but does not run gets no session.
		if v := s.view(s.curWS); v != nil {
			if button(c, btnSecondary, "新任务").Tooltip(withKey("新任务", "N")).Clicked() {
				s.newTask(v.ws.ID)
			}
			s.workspacePlus(c, pal, v)
		}
	})
	// With a filter on, its chips stay even when nothing passes it.
	if len(builtin) == 0 && len(groups) == 0 && len(cards) == 0 && s.panelFilter == "" {
		ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			emptyState(c, icList, pal.done, "还没有任务", "", func() {
				if button(c, btnPrimary, "新任务").Tooltip(withKey("新任务", "N")).Clicked() {
					s.newTaskHere()
				}
			})
		})
		return
	}
	pageColumn(c, pal, "", "", func() {
		s.taskBoard(c, pal, boardAgents, boardWorks)
		ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			for _, f := range []struct{ key, label string }{{"", "全部"}, {panelFilterWaiting, "等你处理"}, {panelFilterRunning, wordRunning}, {panelFilterTerminal, "终端会话"}} {
				shown := f.label
				if n := s.panelCount(f.key); n > 0 {
					shown += fmt.Sprintf(" %d", n)
				}
				chip := chipButton(c, pal, "pf:"+f.key, "筛选 "+f.label, s.panelFilter == f.key)
				chip.Children(func() { ui.Text(c, shown).FontSize(12) })
				if chip.Clicked() {
					s.panelFilter = f.key
				}
			}
		})
		if len(builtin) == 0 && len(groups) == 0 && len(cards) == 0 {
			ui.Text(c, "没有符合的任务。").TextColor(t.TextMuted).Padding(12, 2)
		}
		// The user's own tasks, by what they need.
		var wait, run, rest []panelBuiltinRow
		for _, row := range builtin {
			switch {
			case row.waiting:
				wait = append(wait, row)
			case row.running:
				run = append(run, row)
			default:
				rest = append(rest, row)
			}
		}
		for _, g := range []struct {
			key, title string
			rows       []panelBuiltinRow
		}{{"wait", "等你处理", wait}, {"run", wordRunning, run}, {"rest", "最近", rest}} {
			if len(g.rows) == 0 {
				continue
			}
			panelGroupBox(c, pal, g.key, func() { panelGroupTitle(c, g.title, len(g.rows), nil) }, func() {
				for _, row := range g.rows {
					s.panelBuiltinRow(c, pal, row)
				}
			})
		}
		// The bots' cards under the bot that took them, each group as its
		// plugin's is: the bot's picture and name.
		for _, g := range s.botCardGroups(cards) {
			var lead func()
			if g.face != nil {
				lead = func() { avatar(c, g.face, 16) }
			}
			panelGroupBox(c, pal, "bg:"+g.key, func() { panelGroupTitle(c, g.name, len(g.cards), lead) }, func() {
				for _, it := range g.cards {
					s.botCardRow(c, pal, it)
				}
			})
		}
		for _, g := range groups {
			label := s.pluginTitle(g.plugin)
			if g.origin != "" {
				label += " · " + g.origin
			}
			var lead func()
			if b := s.face(g.plugin); b != nil {
				// A plugin's group under its picture (Index's for her
				// assistant), as in the sidebar.
				lead = func() { avatar(c, b, 16) }
			}
			panelGroupBox(c, pal, "pg:"+g.plugin+g.origin, func() { panelGroupTitle(c, label, len(g.tasks), lead) }, func() {
				for i := range g.tasks {
					s.panelTaskRow(c, pal, &g.tasks[i])
				}
			})
		}
	})
}

// panelGroupBox is a group of the task panel: its title over a box whose
// rows are divided by hairlines.
func panelGroupBox(c *ui.Context, pal *palette, key string, head, rows func()) {
	ui.Column(c).Key(key).Gap(8).Padding(8, 0, 0).Children(func() {
		head()
		cardBox(c, pal, cardPlain).Clip().Children(func() {
			// The last row's hairline goes under the box's own edge.
			ui.Column(c).Margin(0, 0, -1, 0).Children(rows)
		})
	})
}

// panelStateWord is a plugin's task state in the window's words: the two
// states statusOf also names (运行中, 已完成) keep that vocabulary, and the
// rest are the plugin's own labels (排队, 待确认, 失败).
func panelStateWord(state string) string {
	// The states a task_source plugin pushes; the same keys sidecar validates.
	switch state {
	case "running":
		return wordRunning
	case "done":
		return wordDone
	case "failed":
		return wordFailed
	case "queued":
		return wordQueued
	}
	if w := sidecar.PanelTaskStates[state]; w != "" {
		return w
	}
	return state
}

// panelGroupTitle is a group's title: its picture, if any, its name and
// how many it holds.
func panelGroupTitle(c *ui.Context, title string, n int, lead func()) {
	t := c.Theme()
	ui.Row(c).Gap(6).AlignItems(ui.Center).Padding(0, 4).Children(func() {
		if lead != nil {
			lead()
		}
		ui.Text(c, title).FontSize(13).FontWeight(600)
		ui.Text(c, fmt.Sprint(n)).FontSize(12).FontFeatures("tnum").TextColor(t.TextMuted)
	})
}

// botCards are the bots' cards that no workspace holds: a workspace's
// show with the plugins' tasks, as the board's panel rows.
func (s *Shell) botCards() []app.BoardItem {
	var out []app.BoardItem
	for _, it := range s.bots.board {
		if !it.ReadOnly && it.WorkspaceID == "" {
			out = append(out, it)
		}
	}
	return out
}

// botCardGroup is the cards of one bot, for the panel's group of them under
// the bot's picture.
type botCardGroup struct {
	key, name string
	face      *ui.Bitmap
	cards     []app.BoardItem
}

// botCardGroups groups the bots' cards by the bot that took them, in the
// order the cards came.
func (s *Shell) botCardGroups(cards []app.BoardItem) []botCardGroup {
	var out []botCardGroup
	at := map[string]int{}
	for _, it := range cards {
		key := it.Home + "/" + it.Assignee
		i, ok := at[key]
		if !ok {
			g := botCardGroup{key: key, name: it.AssigneeName}
			if ct, found := s.boardContact(it); found {
				g.name, g.face = ct.Name, s.botAvatar(ct)
			}
			out = append(out, g)
			i = len(out) - 1
			at[key] = i
		}
		out[i].cards = append(out[i].cards, it)
	}
	return out
}

// botCardRow is a bot's card: its title, who has it and its state; it
// opens the bot's conversation.
func (s *Shell) botCardRow(c *ui.Context, pal *palette, it app.BoardItem) {
	t := c.Theme()
	row := ui.Row(c).Key("bc:"+it.ID).Padding(10, 14).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Cursor(ui.CursorPointer).Focusable().Label(it.Title).Transition(fade)
	if row.Hovered() {
		row.Background(pal.hover)
	}
	row.Children(func() {
		ui.Column(c).Gap(2).Grow(1).MinWidth(0).Children(func() {
			ui.Text(c, it.Title).FontSize(13).FontWeight(500).SingleLine()
			meta := "交给 " + it.AssigneeName
			if it.DeviceLabel != "" {
				meta += " · " + it.DeviceLabel
			}
			ui.Text(c, meta).FontSize(11.5).TextColor(t.TextMuted).SingleLine()
		})
		state := panelStateWord(it.State)
		statusTag(c, pal, panelTaskMark(it.State), state)
	})
	if row.Clicked() {
		if ct, found := s.boardContact(it); found {
			s.openBot(ct)
		}
	}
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
	// The task's own menu (rename, pin, unread, copy, remove) lives on its
	// row here: the sidebar no longer lists sessions.
	v, tk := s.view(row.ws), (*taskView)(nil)
	if v != nil {
		tk = v.tasks[row.id]
	}
	renaming := tk != nil && s.renamingWS == row.ws && s.renamingID == row.id
	card := ui.Row(c).Key("pb:"+row.ws+row.id).Padding(10, 14).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Cursor(ui.CursorPointer).Focusable().Label(row.title).Transition(fade)
	if card.Hovered() {
		card.Background(pal.hover)
	}
	card.Children(func() {
		if row.term && row.program != termsess.Shell {
			agentMark(c, row.program, 18)
		} else if row.term {
			ui.Icon(c, icTerminal).Size(15, 15).TextColor(t.TextMuted).Shrink(0)
		}
		ui.Column(c).Gap(2).Grow(1).MinWidth(0).Children(func() {
			if renaming {
				s.taskRenameField(c, v, tk)
			} else {
				ui.Text(c, row.title).FontSize(13).FontWeight(500).SingleLine()
			}
			meta := row.wsName + " · " + s.panelExecutorLabel(row.runtime) + " · " + when(row.updated)
			if row.term {
				meta = row.wsName + " · 终端会话 · " + termsess.Title(row.program) + " · " + when(row.updated)
			}
			if row.branch != "" {
				meta += " · " + row.branch
			}
			ui.Text(c, meta).FontSize(11.5).TextColor(t.TextMuted).SingleLine()
		})
		if row.branch != "" && smallButton(c, btnGhost, "查看改动").Clicked() {
			s.openTaskDiff(row.ws, row.id)
		}
		switch {
		case row.term, row.waiting:
			statusTag(c, pal, row.mark, row.state)
		case row.queued:
			statusTag(c, pal, markRest, wordQueued)
		case row.running:
			statusTag(c, pal, markRun, wordRunning)
		case row.state != "":
			statusTag(c, pal, row.mark, row.state)
		}
		if row.readOnly {
			tag(c, pal, wordReadOnly)
		}
	})
	if !renaming {
		if v != nil && tk != nil {
			card.PopoverMenu(func(m *ui.Menu) { s.taskContextMenu(m, v, tk, false) })
		}
		if card.Clicked() {
			if v := s.view(row.ws); v != nil {
				s.openTask(v, row.id)
			}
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
	row := ui.Column(c).Key("pt:"+task.Plugin+task.ID).Padding(10, 14, 10, float32(14+depth*18)).Gap(6).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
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
			state := panelStateWord(task.State)
			if wt := s.App.PanelTaskWorktree(task.Plugin, task.WorkspaceID, task.Worktree); wt != nil {
				if smallButton(c, btnGhost, "查看改动").Clicked() {
					s.openPanelDiff(task.Title, wt, task.Plugin, task.ID)
				}
			}
			statusTag(c, pal, panelTaskMark(task.State), state)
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
				if task.Deliverable.URL != "" && smallButton(c, btnGhost, "打开链接").Clicked() {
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
					if rowButton(c, style, a.Label, true).Clicked() {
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
			if smallButton(c, btnGhost, label).Clicked() {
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
		chip := chipButton(c, pal, "ex:"+task.Plugin+task.ID, "执行者", false)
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
		if smallButton(c, btnSecondary, "取消").Clicked() {
			s.PanelCancelClick(task.Plugin, task.ID)
		}
		if smallButton(c, btnGhost, "上移").Clicked() {
			s.PanelMoveClick(task, -1)
		}
		if smallButton(c, btnGhost, "下移").Clicked() {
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

// taskPanelUI is the task panel's state kept on Shell.
type taskPanelUI struct {
	panelDetails map[string]bool // expandable task details open in the task panel
	panelFilter  string          // the task panel's filter: "" all, panelFilterTerminal
}
