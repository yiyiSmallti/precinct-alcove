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
			row := panelBuiltinRow{ws: w.ID, wsName: s.wsName(w), id: meta.ID, title: meta.Title, runtime: meta.RuntimeKind(), updated: meta.UpdatedAt}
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

// tasksView is the task page (structure v2, multi-bot): the head's filters
// — by state, by the bot that does it, by title — and a new task; the list
// grouped by how each task is going, each row naming the bot; and, beside
// it, the latest progress of the row chosen, with a box to add to it.
func (s *Shell) tasksView(c *ui.Context, pal *palette) {
	rows := s.boardRows()
	hasRows := len(rows) > 0 || s.taskFiltersActive()
	visible := s.filterTaskRows(rows)
	r, preview := s.selectedTaskRow(visible)
	listW, previewW := s.sheetW(c), float32(0)
	if preview {
		previewW = min(400, listW*0.54)
		listW -= previewW
	}
	// The filters stand in the title bar when it has the room, between the
	// view switch and the search; else they get a row of their own under it.
	// The executors' filter shows once the rows have more than one.
	executors := s.botFilter != "" || boardExecutors(rows)
	need := float32(760)
	if executors {
		need += 100
	}
	inline := hasRows && s.sheetW(c) >= need
	filters := func() {
		s.taskStateFilters(c, pal, rows)
		if executors {
			s.botFilterMenu(c, pal)
		}
		s.boardScope(c, pal)
	}
	var submitted bool
	pageHeader(c, pal, head{mark: func() { headIcon(c, icList) }, title: "看板", actions: func() {
		s.boardTabs(c, pal)
		if inline {
			filters()
		}
		if hasRows {
			field := ui.SearchField(c.Key("board-search"), &s.boardSearch).Width(200).Shrink(1).MinWidth(120).
				Label("搜索编号或标题").Placeholder("搜索任务、项目或执行者…").Tooltip(withKey("搜索编号、标题、项目或执行者", "F"))
			if c.Shortcut(ui.Cmd, ui.KeyF) {
				field.Focus()
			}
			submitted = field.Submitted()
		}
		if v := s.view(s.curWS); v != nil {
			s.newEntryButton(c, pal, v)
		} else if !s.preparing && button(c, btnPrimary, "添加工作区…").Clicked() {
			s.createWorkspace()
		}
	}})
	if !hasRows {
		ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			emptyState(c, icList, pal.done, "还没有任务", "从右上角开始，或点项目旁的加号。", nil)
		})
		return
	}
	if !inline {
		ui.Row(c).Padding(8, 16).Gap(8).AlignItems(ui.Center).
			BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(filters)
	}
	if submitted && strings.TrimSpace(s.boardSearch) != "" && len(visible) == 1 {
		if r := visible[0]; r.open != nil {
			r.open()
		} else {
			s.taskSel = r.key
		}
	}
	ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() { s.taskList(c, pal, visible, listW) })
		if preview {
			ui.Column(c).Key("task-preview").Width(previewW).Shrink(0).MinHeight(0).Background(pal.content).
				BorderWidth(0, 0, 0, 1).BorderColor(pal.hairline).Children(func() { s.taskPreview(c, pal, r) })
		}
	})
}

// boardExecutors reports whether the rows are done by more than one
// executor (a terminal session counts as one of its own).
func boardExecutors(rows []taskRow) bool {
	for _, r := range rows {
		if r.term || r.botKey() != rows[0].botKey() {
			return true
		}
	}
	return false
}

// boardTabs are 看板's two views, in its title bar: what waits on the user
// (待处理) and every task (任务). The sidebar's 看板 and the page's title are
// the same word; which view is open is said by the tab, not by another name
// for the page.
func (s *Shell) boardTabs(c *ui.Context, pal *palette) {
	segmentTrack(c, pal, "board-tabs", func() {
		// The same count as the sidebar's badge on 看板: one number for one thing.
		text := "待处理"
		if n := s.waitingTotal(); n > 0 {
			text = fmt.Sprintf("待处理 %d", n)
		}
		if segment(c, pal, "board:waiting", "看板 · 待处理", text, s.page == PageWaiting) {
			s.page = PageWaiting
		}
		if segment(c, pal, "board:tasks", "看板 · 任务", "任务", s.page == PageTasks) {
			s.page = PageTasks
		}
	})
}

// taskFiltersActive reports whether the page is narrowed by any filter.
func (s *Shell) taskFiltersActive() bool {
	return s.panelFilter != "" || s.botFilter != "" || s.boardWS != "" || strings.TrimSpace(s.boardSearch) != ""
}

// panelGroupBox is a group of the task panel: its title over a box whose
// rows are divided by hairlines.
func panelGroupBox(c *ui.Context, pal *palette, key string, head, rows func()) {
	ui.Column(c).Key(key).Gap(8).Padding(8, 0, 0).Children(func() {
		head()
		cardBox(c, pal, cardPlain).Clip().Children(func() {
			// The last row's hairline goes under the box's own edge.
			ui.Column(c).Margin(0, 0, 0, 0).Children(rows)
		})
	})
}

// panelStateWord is a plugin's task state in the window's words: the states
// statusOf also names (进行中, 等你, 出错, 已完成) keep that vocabulary, and
// the rest are the plugin's own labels (排队, 待确认, 已取消).
func panelStateWord(state string) string {
	// The states a task_source plugin pushes; the same keys sidecar validates.
	switch state {
	case "running":
		return wordRunning
	case "done":
		return wordDone
	case "waiting":
		return wordWaits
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
	ui.Row(c).Gap(4).AlignItems(ui.Center).Padding(0, 4).Children(func() {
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
	row := ui.Row(c).Key("bc:"+it.ID).Padding(8, 12).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Cursor(ui.CursorPointer).Focusable().Label(it.Title).Transition(fade)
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
	renaming := tk != nil && s.renameOnBoard && s.renamingWS == row.ws && s.renamingID == row.id
	card := ui.Row(c).Key("pb:"+row.ws+row.id).Padding(8, 12).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Cursor(ui.CursorPointer).Focusable().Label(row.title).Transition(fade)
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
		// The group the row sits in already says how it is going, with the
		// row's own state mark beside it; only 只读 is said here, because the
		// task keeps the state it ended in.
		if row.readOnly {
			tag(c, pal, wordReadOnly)
		}
	})
	if !renaming {
		if v != nil && tk != nil {
			card.PopoverMenu(func(m *ui.Menu) { s.taskContextMenu(m, v, tk, true) })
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
	row := ui.Column(c).Key("pt:"+task.Plugin+task.ID).Padding(8, 12, 8, float32(14+depth*18)).Gap(4).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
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
			if wt := s.App.PanelTaskWorktree(task.Plugin, task.WorkspaceID, task.Worktree); wt != nil {
				if smallButton(c, btnGhost, "查看改动").Clicked() {
					s.openPanelDiff(task.Title, wt, task.Plugin, task.ID)
				}
			}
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
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Text(c, task.Deliverable.Summary).FontSize(12).TextColor(th.Text).Grow(1).MinWidth(0)
				if task.Deliverable.URL != "" && smallButton(c, btnGhost, "打开链接").Clicked() {
					openURL(task.Deliverable.URL)
				}
			})
		}
		if len(task.Actions) > 0 && !task.Offline {
			ui.Row(c).Gap(4).Children(func() {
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
			if disclosureButton(c, "详情", open).Clicked() {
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
	ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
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

// openURL opens an http/https deliverable in the system browser. A var, for
// the tests to keep the browser shut.
var openURL = func(raw string) {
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
	case "cancelled":
		return markStop
	}
	return markRest
}

// taskPanelUI is the task panel's state kept on Shell.
type taskPanelUI struct {
	panelDetails  map[string]bool    // expandable task details open in the task panel
	panelFilter   string             // the head's state filter: "" all, run, wait, stuck
	botFilter     string             // narrow to one bot, by name; "" all
	boardWS       string             // narrow the board to one project, by workspace ID; "" all
	boardSearch   string             // words in a task's title, ID, workspace or assignee
	taskSel       string             // the row the preview shows, by key
	previewDrafts map[string]*string // the preview's boxes, their words by row key
	taskFold      map[string]bool    // folded status groups on the task page
	newMenuOpen   bool               // the 新建 chevron's popover is open

	// previewScroll is where the preview of row previewFor is scrolled: it
	// follows its foot, where the newest lines and what waits on the user
	// (an approval's 允许) are.
	previewScroll ui.ScrollState
	previewFor    string
	previewSig    string // the row (and its card) previewSkip was found for
	previewSkip   int    // the oldest lines left out so the preview starts at a whole one
}
