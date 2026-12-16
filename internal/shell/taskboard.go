package shell

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// The task page (structure v2, multi-bot): the head filters — by state, by
// the bot that does it, by title — and a new task; the list grouped by how
// each task is going (进行中, 等你, 出错, 完成), each row naming the bot, the
// tokens it took and when it last moved; and, beside the list, the latest
// progress of the row chosen with a box to add to it. Clicking anywhere on a
// row previews it; 打开 in the preview goes to the task's workbench.

// taskRow is one task of the page: what it is, how it is going, who does it,
// the tokens it took, and a way to open it and to preview it.
type taskRow struct {
	series       *dispatchGroup
	pending      int
	firstPending string
	key          string
	id           string // original task/card ID, without the UI key's prefix
	ws           string // the workspace's ID, "" when it has none
	// loose is a request waiting on the user that no task of the page
	// carries (a plugin's reminder, a request of no task): a row of 等你
	// that opens in 待处理, so the counts and the list are one set.
	loose   bool
	title   string
	wsName  string
	handoff string
	botName string
	face    func(*ui.Context, float32) // the bot's picture, nil for none
	mark    mark
	state   string
	tokens  int
	updated time.Time
	group   int
	// A terminal session runs no executor: its row says which program it is
	// and the state it rests in, rather than the bot that has it.
	term    bool
	program string
	// v and tk are a session's own: its preview and its input draw on them.
	// card body is a bot's card's note.
	body  string
	open  func()
	bot   *app.Contact // exact recipient for a card's follow-up
	panel *app.PanelTask
	v     *wsView
	tk    *taskView
}

// taskRows is every task the page shows: the user's own sessions (Index's
// work), the bots' cards, and the plugins' tasks, each with the bot that
// does it.
func (s *Shell) taskRows() []taskRow {
	var out []taskRow

	for _, row := range s.panelBuiltinFiltered("") {
		v := s.views[row.ws]
		if v == nil {
			continue
		}
		tk := v.tasks[row.id]
		if tk == nil {
			continue
		}
		m, word := s.sessionMark(v, tk, row.term)
		title := row.title
		if title == "" {
			title = taskTitle(tk)
		}
		ws, id := row.ws, row.id
		out = append(out, taskRow{
			key: "t:" + ws + "/" + id, id: id, ws: ws, title: title, wsName: row.wsName,
			handoff: s.dispatchBy(tk), botName: s.taskWho(tk), face: s.taskFace(tk),
			mark: m, state: word, tokens: taskTokens(tk), updated: row.updated,
			group: groupOf(m, word), term: row.term, program: row.program, v: v, tk: tk,
			open: func() {
				if v := s.view(ws); v != nil {
					s.openTask(v, id)
				}
			},
		})
	}
	workspaceName := func(id string) string {
		if w := s.find(id); w != nil {
			return s.wsName(*w)
		}
		return ""
	}
	// BoardView mirrors plugin tasks, and PanelTasks mirrors workspace
	// cards. Prefer the original of each, with its own actions and owner.
	cards := make(map[string]int)
	for _, it := range s.bots.board {
		if it.Title == "" || it.Plugin != "" {
			continue
		}
		ct, found := s.boardContact(it)
		name := it.AssigneeName
		var face func(*ui.Context, float32)
		if found {
			name = ct.Name
			face = func(c *ui.Context, size float32) { s.botFace(c, ct, size) }
		}
		m := panelTaskMark(it.State)
		var open func()
		var recipient *app.Contact
		if found {
			open = func() { s.openBot(ct) }
			if !it.ReadOnly {
				recipient = &ct
			}
		}
		cards[it.ID] = len(out)
		out = append(out, taskRow{
			handoff: s.cardRoute(it), key: "b:" + it.ID, id: it.ID, ws: it.WorkspaceID, title: it.Title, botName: name, face: face, bot: recipient, wsName: workspaceName(it.WorkspaceID),
			mark: m, state: panelStateWord(it.State), tokens: cardTokens(it), updated: it.UpdatedAt,
			group: groupOf(m, panelStateWord(it.State)), body: cardNote(it), open: open,
		})
	}
	for _, t := range s.panelTaskList() {
		plugin := t.Plugin
		if i, ok := cards[t.ID]; ok && plugin == app.BoardPlugin {
			out[i].panel = &t
			continue
		}
		var face func(*ui.Context, float32)
		if plugin != "" && plugin == s.assistantPlugin() {
			face = func(c *ui.Context, size float32) { s.indexPicture(c, size) }
		} else if b := s.face(plugin); b != nil {
			face = func(c *ui.Context, size float32) { avatar(c, b, size) }
		}
		m := panelTaskMark(t.State)
		out = append(out, taskRow{
			key: "p:" + t.Plugin + "/" + t.ID, id: t.ID, title: t.Title, botName: s.pluginTitle(plugin), face: face,
			ws: t.WorkspaceID, wsName: workspaceName(t.WorkspaceID), panel: &t, updated: t.UpdatedAt,
			mark: m, state: panelStateWord(t.State), group: groupOf(m, panelStateWord(t.State)), body: t.Detail,
		})
	}
	return joinDispatches(out)
}

// sessionMark is the mark and word of a session of the user's on the board,
// and so its group: the project overview reads the same.
func (s *Shell) sessionMark(v *wsView, tk *taskView, term bool) (mark, string) {
	if term {
		return s.termStatus(v, tk)
	}
	if st, ok := s.statusOf(v, tk); ok {
		return st.mark, st.word
	}
	return markRest, ""
}

// indexContact is Index among the contacts, or a stand-in named as her.
func (s *Shell) indexContact() app.Contact {
	for _, ct := range s.bots.contacts {
		if ct.ID == bots.IndexID {
			return ct
		}
	}
	return app.Contact{ID: bots.IndexID, Name: s.agentName()}
}

func idxName(s *Shell, ct app.Contact) string {
	if ct.Name != "" {
		return ct.Name
	}
	return s.agentName()
}

// taskTokens reports cumulative usage only. Context is a different metric.
func taskTokens(tk *taskView) int {
	if tk == nil {
		return 0
	}
	if n := len(tk.session.UsageLog); n > 0 {
		total := 0
		for _, e := range tk.session.UsageLog {
			total += e.Usage.Total()
		}
		return total
	}
	return 0
}

// cardTokens is a bot's card's tokens, over its runs.
func cardTokens(it app.BoardItem) int {
	total := 0
	for _, r := range it.Runs {
		total += r.Tokens
	}
	return total
}

// cardNote is a bot's card's latest word: what it is doing, or the question
// it waits on the user for.
func cardNote(it app.BoardItem) string {
	if it.Question != "" {
		return it.Question
	}
	if it.Body != "" {
		return it.Body
	}
	if n := len(it.Runs); n > 0 {
		return it.Runs[n-1].Result
	}
	return ""
}

// filterTaskRows narrows the rows to the page's filters, in group and then
// most recent order.
func (s *Shell) filterTaskRows(rows []taskRow) []taskRow {
	words := strings.Fields(strings.ToLower(s.boardSearch))
	var out []taskRow
	for _, r := range rows {
		if s.panelFilter == panelFilterTerminal {
			if !r.term {
				continue
			}
		} else if s.panelFilter != "" && taskGroups[r.group].key != s.panelFilter {
			continue
		}
		if s.boardWS != "" && r.ws != s.boardWS {
			continue
		}
		if s.botFilter != "" && r.botKey() != s.botFilter {
			continue
		}
		if len(words) > 0 && !matchesWords(words, r.title+" "+r.id+" "+r.wsName+" "+r.botName) {
			continue
		}
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].group != out[j].group {
			return out[i].group < out[j].group
		}
		return out[i].updated.After(out[j].updated)
	})
	return out
}

// botKey is the bot a row is filtered by.
func (r taskRow) botKey() string {
	if r.botName == "" {
		return ""
	}
	return r.botName
}

// The state filter is one menu, never a row of tabs: the group heads under
// it already say each state and its count, so the same words above the list
// would only say them twice.
func (s *Shell) taskStateFilters(c *ui.Context, pal *palette, rows []taskRow) {
	type filter struct {
		key, label string
	}
	n := countRows(rows)
	counts := map[string]int{"": n.all, panelFilterTerminal: n.term}
	for i, g := range taskGroups {
		counts[g.key] = n.group[i]
	}
	choices := []filter{{"", "全部"}}
	for _, g := range taskGroups {
		if counts[g.key] > 0 || s.panelFilter == g.key {
			choices = append(choices, filter{g.key, g.title})
		}
	}
	if counts[panelFilterTerminal] > 0 || s.panelFilter == panelFilterTerminal {
		choices = append(choices, filter{panelFilterTerminal, "终端会话"})
	}
	label := func(d filter) string { return fmt.Sprintf("%s %d", d.label, counts[d.key]) }
	current := choices[0]
	for _, d := range choices {
		if s.panelFilter == d.key {
			current = d
		}
	}
	b := chipButton(c, pal, "ts-menu", "按状态筛选", s.panelFilter != "").Height(btnS.h + 4)
	b.Children(func() {
		ui.Text(c, label(current)).FontSize(12).SingleLine()
		ui.Icon(c, icChevron).Size(12, 12).TextColor(pal.subtle)
	})
	b.PopoverMenuButton(func(m *ui.Menu) {
		for _, d := range choices {
			if m.Item(label(d)).Radio(s.panelFilter == d.key).Chosen() {
				s.panelFilter = d.key
			}
		}
	})
}

// botFilterMenu is the bots' filter as one dropdown: the chips wrapped onto
// a second line and pushed the search field along.
func (s *Shell) botFilterMenu(c *ui.Context, pal *palette) {
	t := c.Theme()
	text := "全部执行者"
	if s.botFilter != "" {
		text = "只看 " + s.botFilter
	}
	b := chipButton(c, pal, "bf", "按执行者筛选", s.botFilter != "")
	b.Height(btnS.h + 4).MaxWidth(140).Tooltip(text)
	b.Children(func() {
		ui.Text(c, text).FontSize(12).TextColor(t.Text).SingleLine().MinWidth(0).Shrink(1).Ellipsis("…")
		ui.Icon(c, icChevron).Size(12, 12).TextColor(pal.subtle).Shrink(0)
	})
	b.PopoverMenuButton(func(m *ui.Menu) {
		if m.Item("全部执行者").Radio(s.botFilter == "").Chosen() {
			s.botFilter = ""
		}
		seen := map[string]bool{}
		add := func(name string) {
			if name == "" || seen[name] {
				return
			}
			seen[name] = true
			if m.Item("只看 " + name).Radio(s.botFilter == name).Chosen() {
				s.botFilter = name
			}
		}
		for _, ct := range s.bots.contacts {
			add(ct.Name)
		}
		for _, r := range s.taskRows() {
			add(r.botKey())
		}
	})
}

// boardScope is the board's project filter, as a control that says so: the
// chosen project's name and a chevron, every project of the sidebar's scope
// in its menu. Picking one also makes it where a new task starts.
func (s *Shell) boardScope(c *ui.Context, pal *palette) {
	t := c.Theme()
	filterName := "全部项目"
	if w := s.find(s.boardWS); s.boardWS != "" && w != nil {
		filterName = s.wsName(*w)
	} else if s.boardWS != "" {
		s.boardWS = "" // a project that is gone narrows nothing
	}
	scope := ui.Row(c).Key("board-scope").Height(btnM.h).Padding(0, 8).Gap(4).AlignItems(ui.Center).Radius(radM).
		Border(1, pal.hairline).Cursor(ui.CursorPointer).Focusable().Label("按项目筛选").Tooltip("看板上只看哪个项目的任务").
		Shrink(1).MinWidth(0).MaxWidth(200).Transition(fade)
	if scope.Hovered() {
		scope.Background(pal.hover)
	}
	scope.Children(func() {
		ui.Icon(c, icFolder).Size(13, 13).TextColor(pal.subtle).Shrink(0)
		ui.Text(c, filterName).FontSize(12.5).TextColor(t.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		ui.Icon(c, icChevron).Size(11, 11).TextColor(pal.subtle).Shrink(0)
	})
	scope.PopoverMenuButton(func(m *ui.Menu) {
		if m.Item("全部项目").Radio(s.boardWS == "").Chosen() {
			s.boardWS = ""
		}
		for _, w := range s.workspaces {
			if !s.scope.includes(w) {
				continue
			}
			if m.Item(s.wsName(w)).Radio(w.ID == s.boardWS).Chosen() {
				s.boardWS = w.ID
				s.curWS = w.ID
			}
		}
	})
}

// newEntryButton is the title bar's one main action: 新任务, split, its
// chevron half the menu of who takes it — or a terminal session. Start in
// the named workspace; only an explicit choice in the menu changes the
// assignee of an existing draft. The menu drops under the button, its end
// at the button's.
func (s *Shell) newEntryButton(c *ui.Context, pal *palette, v *wsView) {
	name := s.wsName(v.ws)
	main, b := splitButton(c, "新任务", "新建")
	main.Tooltip(withKey("在「"+name+"」里新建任务", "N"))
	b.Tooltip("选择执行者或新建终端")
	if main.Clicked() {
		s.newTask(v.ws.ID)
	}
	if b.Clicked() {
		s.newMenuOpen = !s.newMenuOpen
	}
	ui.PopoverBase(c, b, &s.newMenuOpen, func(panel ui.Element) {
		floatSurface(c, pal, panel.AttachTo(b, ui.AnchorBottomEnd, ui.AnchorTopEnd).Margin(4, 0, 0, 0).Width(240).Padding(4))
		if listRow(c, pal, "new:index", "交给 "+s.agentName(), false, func() {
			ui.Text(c, "交给 "+s.agentName()).FontSize(13).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		}) {
			s.newMenuOpen = false
			v.draftBot = ""
			s.newTask(v.ws.ID)
		}
		for _, ct := range s.otherContacts() {
			ct := ct
			if listRow(c, pal, "new:"+ct.Home+"/"+ct.ID, "交给 "+ct.Name, false, func() {
				ui.Text(c, "交给 "+ct.Name).FontSize(13).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			}) {
				s.newMenuOpen = false
				v.draftBot = ct.Home + "/" + ct.ID
				s.newTask(v.ws.ID)
			}
		}
		// Terminal sessions start on this device, or on this computer's
		// resident host the window shows; another device's workspace gets
		// none from here.
		if !s.isRemote() || s.showsHost() {
			ui.Box(c).Height(1).Background(pal.hairline).Margin(4, 4)
			panelHeading(c, pal, "新终端")
			programs := []string{}
			for _, a := range s.sessionAgents() {
				programs = append(programs, a.ID)
			}
			for _, p := range append(programs, termsess.Shell) {
				p := p
				if listRow(c, pal, "term:"+p, sessionItem(p), false, func() {
					ui.Text(c, sessionItem(p)).FontSize(13).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				}) {
					s.newMenuOpen = false
					s.newTerminal(v, p, s.newTaskWorktree(v), "")
				}
			}
		}
	})
}

// splitButton is a main action with a menu of its ways beside it: one
// filled button, the chevron its own half past a hairline, so the two read
// as one control and not as a button and a stray arrow.
func splitButton(c *ui.Context, label, more string) (main, menu ui.Element) {
	f := accentFill(c.Theme())
	half := func(name string, padL, padR float32, body func()) ui.Element {
		b := ui.ButtonBase(c).Height(btnM.h).Padding(0, padR, 0, padL).Label(name).Cursor(ui.CursorPointer).AlignItems(ui.Center).Transition(fade)
		switch {
		case b.Pressed():
			b.Background(f.press)
		case b.Hovered():
			b.Background(f.hover)
		}
		b.TextColor(f.fg).Children(body)
		return b
	}
	ui.Row(c).Key("split:" + label).Height(btnM.h).Radius(btnM.r).Clip().Background(f.bg).AlignItems(ui.Center).Shrink(0).Children(func() {
		main = half(label, btnM.padX, btnM.padX-2, func() { ui.Text(c, label).FontSize(btnM.font).SingleLine() })
		ui.Box(c).Width(1).Height(14).Background(f.fg.Alpha(0.35)).Shrink(0)
		menu = half(more, 6, 7, func() { ui.Icon(c, icChevron).Size(12, 12) })
	})
	return main, menu
}

// boardRows is every row 看板 lists: the tasks, each marked with what of it
// waits in 待处理, and, as rows of 等你 of their own, the requests no task
// carries. The chips, the group heads and the project overview all count
// this one list (countRows), so no number can name a set the list does not
// show.
func (s *Shell) boardRows() []taskRow {
	rows := s.taskRows()
	return append(rows, markBoardPending(rows, s.inboxEntries())...)
}

// Match by the original session or plugin and task ID, never by title.
// Requests without a task row become rows of their own.
func markBoardPending(rows []taskRow, entries []inboxEntry) []taskRow {
	if len(entries) == 0 {
		return nil
	}
	sessions := map[*taskView]*taskRow{}
	panels := map[[2]string]*taskRow{}
	for i := range rows {
		r := &rows[i]
		if r.tk != nil {
			sessions[r.tk] = r
			// Keep a historical failure attached to its ticket rather than
			// reintroducing the old title as a separate pending row.
			if g := r.series; g != nil && g.primary == r.tk {
				for _, run := range g.runs {
					if !g.visible(run.tk) {
						sessions[run.tk] = r
					}
				}
			}
		}
		if p := r.panel; p != nil {
			panels[[2]string{p.Plugin, p.ID}] = r
		}
	}
	var loose []taskRow
	for _, e := range entries {
		r := sessions[e.session]
		if p := e.panel; p != nil {
			r = panels[[2]string{p.Plugin, p.ID}]
		}
		if r == nil {
			// A reminder's title is its kind (提醒); what it reminds of is
			// its line.
			title := e.title
			if e.clock && e.sum != "" && e.sum != title {
				title += " · " + clip(strings.Join(strings.Fields(e.sum), " "), 80)
			}
			loose = append(loose, taskRow{
				key: "pending:" + e.key, title: title, botName: e.who, face: e.face,
				mark: markWait, state: wordWaits, group: groupWait, updated: e.at,
				pending: 1, firstPending: e.key, loose: true,
			})
			continue
		}
		if r.pending == 0 {
			r.firstPending = e.key
		}
		r.pending++
	}
	return loose
}

// rowCounts is how many rows there are in all, in each of taskGroups and
// among the terminal sessions.
type rowCounts struct {
	all, term int
	group     [groupDone + 1]int
}

// countRows is the one count of a list of rows: the board's chips and group
// heads and the project overview's bar all read it. 等你 counts the pending
// things the rows carry, not the rows: one task can wait on two answers.
// A failed run is in 待处理 too, but its row is 出错's and is counted there
// once: with 等你 the two make the sidebar's badge and the 待处理 tab's
// count (inboxEntries).
func countRows(rows []taskRow) rowCounts {
	var n rowCounts
	for _, r := range rows {
		n.all++
		if r.group == groupWait {
			n.group[groupWait] += max(r.pending, 1)
		} else {
			n.group[r.group]++
			// A row of another group can still carry a pending request;
			// its count belongs to 等你 so the total stays the badge's.
			if r.pending > 0 && r.group != groupFail {
				n.group[groupWait] += r.pending
			}
		}
		if r.term {
			n.term++
		}
	}
	return n
}

func (s *Shell) openPending(key string) {
	s.showWaiting()
	s.inboxSel = key
}

// pendingAction is a row's way into what of it waits in 待处理: an action,
// not another word for the state, which the row's mark and its group say.
func pendingAction(c *ui.Context, pal *palette, n int) {
	label := "去处理"
	if n > 1 {
		label += fmt.Sprintf(" %d", n)
	}
	ui.Text(c, label).FontSize(12).FontWeight(500).FontFeatures("tnum").TextColor(c.Theme().Accent).SingleLine()
}

// taskList is the left column: the rows grouped by how they are going, each
// group collapsible when no filter narrows the view. A group's head counts
// what it lists, as the chips count the same rows — 等你 in things pending,
// the rest in rows (countRows).
func (s *Shell) taskList(c *ui.Context, pal *palette, rows []taskRow, width float32) {
	t := c.Theme()
	if len(rows) == 0 {
		ui.Column(c).Grow(1).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Text(c, "没有符合的任务。").FontSize(13).TextColor(t.TextMuted)
			if s.taskFiltersActive() && button(c, btnSecondary, "清除全部筛选").Clicked() {
				s.panelFilter, s.botFilter, s.boardWS, s.boardSearch = "", "", "", ""
			}
		})
		return
	}
	filtering := s.taskFiltersActive()
	counts := countRows(rows)
	// A column that says the same on every row says nothing: the executor
	// shows only when the rows have more than one between them.
	executors := boardExecutors(rows)
	ui.Scroll(c).Grow(1).Children(func() {
		ui.Column(c).Padding(4, 0, 32).Children(func() {
			for gi, g := range taskGroups {
				n := counts.group[gi]
				if n == 0 {
					continue
				}
				folded := !filtering && s.taskFold[g.key]
				head := ui.Row(c).Key("tg:"+g.key).Height(32).Padding(0, 16).Gap(8).AlignItems(ui.Center).Label(g.title).Transition(fade)
				if !filtering {
					head.Cursor(ui.CursorPointer).Focusable()
				}
				if !filtering && head.Hovered() {
					head.Background(pal.hover)
				}
				head.Children(func() {
					ui.Row(c).Size(16, 16).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						if filtering {
							return
						}
						ic := ui.Icon(c, icChevron).Size(12, 12).TextColor(pal.subtle)
						if folded {
							ic.Rotate(-90)
						}
					})
					dot(c, markColor(c, pal, g.m))
					ui.Text(c, g.title).FontSize(12).FontWeight(600).TextColor(t.TextMuted).Shrink(0)
					ui.Text(c, fmt.Sprint(n)).FontSize(11.5).TextColor(pal.subtle).FontFeatures("tnum").Shrink(0)
				})
				if head.Clicked() && !filtering {
					if s.taskFold == nil {
						s.taskFold = map[string]bool{}
					}
					s.taskFold[g.key] = !s.taskFold[g.key]
				}
				if folded {
					continue
				}
				for _, r := range rows {
					if r.group == gi {
						s.taskRowView(c, pal, r, width, executors)
					}
				}
			}
		})
	})
}

// The list's columns, the same on every row: the state's mark, the title
// with its project, one action (去处理 or 查看改动), the executor, then the
// time — the last column, right-aligned to the list's edge. A cell a row
// has nothing for stays empty at its width, so nothing after it moves.
const (
	colMark     float32 = 16
	colAction   float32 = 72
	colExecutor float32 = 120
	colTime     float32 = 56
)

// taskRowView is one row on the list's columns. A click anywhere on the row
// selects it for the preview (a request with no task opens in 待处理); the
// task's own menu is on the row and its title, and 打开 is in the preview,
// so the row carries no buttons of its own and the time ends at the edge.
func (s *Shell) taskRowView(c *ui.Context, pal *palette, r taskRow, width float32, executors bool) {
	t := c.Theme()
	if r.tk != nil && s.renameOnBoard && s.renamingWS == r.v.ws.ID && s.renamingID == r.id {
		ui.Row(c).Key("rename:"+r.key).Height(40).Padding(0, 16).AlignItems(ui.Center).Children(func() {
			s.taskRenameField(c, r.v, r.tk)
		})
		return
	}
	sel := s.taskSel == r.key
	selectFromTitle := false
	actionTaken := false
	row := ui.Row(c).Key("tr:"+r.key).Height(40).Padding(0, 16).Gap(8).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().Transition(fade)
	if r.loose {
		row.Label("处理：" + r.title)
	} else {
		// The sidebar lists the same task by its bare title; the row's
		// name says it is a task so the two stay distinct.
		row.Label("任务：" + r.title)
	}
	switch {
	case sel:
		row.Background(pal.selected)
	case row.Hovered():
		row.Background(pal.hover)
	}
	row.Children(func() {
		// The group says the state in words; the mark says it on hover and
		// to a screen reader.
		ui.Row(c).Size(colMark, colMark).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			stateMarkTip(c, pal, r.mark, r.state)
		})
		ui.Row(c).Grow(1).MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
			title := ui.Text(c, r.title).FontSize(13).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…").Label(r.title).Tooltip(r.title).Cursor(ui.CursorPointer)
			if r.open != nil {
				title.PopoverMenu(func(m *ui.Menu) {
					if r.tk != nil && r.v != nil {
						s.taskContextMenu(m, r.v, r.tk, true)
						return
					}
					if m.Item("打开任务").Chosen() {
						r.open()
					}
				})
			}
			if title.Clicked() {
				selectFromTitle = true
			}
			if r.panel != nil && r.tk == nil {
				ui.Text(c, "派单").FontSize(11.5).TextColor(pal.subtle).Shrink(0).Tooltip(r.panel.Plugin + " · " + r.panel.ID)
			}
			if r.series != nil {
				ui.Text(c, r.series.label(r.tk)).FontSize(11.5).TextColor(pal.subtle).Shrink(0)
			}
			if r.handoff != "" && width >= 680 {
				ui.Text(c, r.handoff).FontSize(11.5).TextColor(pal.subtle).SingleLine().MaxWidth(144).Ellipsis("…").Tooltip(r.handoff)
			}
			if r.wsName != "" {
				ui.Text(c, r.wsName).FontSize(11.5).TextColor(pal.subtle).SingleLine().Shrink(1).MaxWidth(120).Ellipsis("…")
			}
		})
		// The row's one action: what of it waits in 待处理, else, for a
		// task with its own worktree or session layer, its diff.
		ui.Row(c).Width(colAction).Shrink(0).AlignItems(ui.Center).Justify(ui.End).Children(func() {
			switch {
			case r.pending > 0 && r.loose:
				pendingAction(c, pal, r.pending)
			case r.pending > 0:
				b := ui.Row(c).Height(28).Padding(0, 4).Radius(radS).Shrink(0).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().Label("处理：" + r.title).Tooltip("打开待处理事项")
				if b.Hovered() {
					b.Background(pal.hover)
				}
				b.Children(func() { pendingAction(c, pal, r.pending) })
				if b.Clicked() {
					actionTaken = true
					s.openPending(r.firstPending)
				}
			case width >= 560 && r.v != nil && r.tk != nil && s.canShowChanges(r.v, r.tk):
				ws, id := r.v.ws.ID, r.tk.meta.ID
				if smallButton(c, btnGhost, "查看改动").Clicked() {
					actionTaken = true
					s.openTaskDiff(ws, id)
				}
			}
		})
		if width >= 560 && executors {
			ui.Row(c).Width(colExecutor).Shrink(0).Gap(4).AlignItems(ui.Center).Children(func() {
				if r.face != nil {
					ui.Row(c).Size(16, 16).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						r.face(c, 16)
					})
				}
				ui.Text(c, r.botName).Tooltip(r.botName).FontSize(11.5).TextColor(t.TextMuted).SingleLine().MinWidth(0).Shrink(1).Ellipsis("…")
			})
		}
		if width >= 400 {
			// One rule down the column (when): today's time, else the date.
			// A row whose source gave no time says so with a dash, so the
			// column has no holes.
			ui.Row(c).Width(colTime).Shrink(0).AlignItems(ui.Center).Justify(ui.End).Children(func() {
				at := "—"
				if !r.updated.IsZero() {
					at = when(r.updated)
				}
				ui.Text(c, at).FontSize(11).FontFeatures("tnum").TextColor(pal.subtle).SingleLine()
			})
		}
	})
	// A session's row carries the menu the sidebar used to: rename, pin,
	// unread, copy, reveal, open in the terminal, leave the list.
	if r.tk != nil && r.v != nil {
		v, tk := r.v, r.tk
		row.PopoverMenu(func(m *ui.Menu) { s.taskContextMenu(m, v, tk, true) })
	}
	if actionTaken {
		return
	}
	if selectFromTitle || row.Clicked() {
		if r.loose {
			s.openPending(r.firstPending)
			return
		}
		s.taskSel = r.key
	}
}

// selectedTaskRow is the row the preview shows, if it is still listed.
func (s *Shell) selectedTaskRow(rows []taskRow) (taskRow, bool) {
	for _, r := range rows {
		if r.key == s.taskSel {
			return r, true
		}
	}
	return taskRow{}, false
}

// taskPreview is the right column: the row's pending approvals/questions,
// latest progress, and a box to add to it, with quick actions to open or stop.
func (s *Shell) taskPreview(c *ui.Context, pal *palette, r taskRow) {
	t := c.Theme()
	// The head is where the row stands and its buttons; the title is a line
	// of its own under it, whole. The new task's menu drops from the title
	// bar over this head, never over the title. The crumb (state · project ·
	// who · when) gets a line of its own below the buttons' row, so a narrow
	// pane ellipsizes one quiet line instead of cutting the state's words.
	ui.Column(c).Height(48).Shrink(0).Padding(0, 12, 0, 16).Justify(ui.Center).Gap(2).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Size(16, 16).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				stateMark(c, pal, r.mark)
			})
			ui.Text(c, r.headWord()).FontSize(11.5).FontWeight(500).TextColor(markColor(c, pal, r.mark)).Shrink(0).SingleLine()
			ui.Spacer(c)
			// A task whose detail has its box stops from the box's own
			// stop; one that takes no text keeps the way to stop it here.
			if !r.term && r.v != nil && r.tk != nil && r.tk.session.Running() && !s.previewTakesText(r) {
				if smallButton(c, btnGhost, "停止").Clicked() {
					s.stop(r.v, r.tk)
				}
			}
			if r.open != nil {
				if smallButton(c, btnSecondary, "打开").Clicked() {
					r.open()
				}
			}
			if iconButton(c, pal, icClose, "关闭预览", false).Clicked() {
				s.taskSel = ""
			}
		})
		var meta []string
		if r.wsName != "" {
			meta = append(meta, r.wsName)
		}
		if r.botName != "" {
			meta = append(meta, r.botName)
		}
		if !r.updated.IsZero() {
			meta = append(meta, when(r.updated))
		}
		if len(meta) > 0 {
			ui.Row(c).Padding(0, 0, 0, 24).Gap(4).AlignItems(ui.Center).Children(func() {
				if r.face != nil {
					r.face(c, 14)
				}
				ui.Text(c, strings.Join(meta, " · ")).FontSize(11.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			})
		}
	})
	// In the order they came: what was said, then what waits on the user
	// now. A title taken from the first message is that message: the list's
	// selected row names the task, and the preview says it once, in the
	// message's own bubble.
	lines := s.previewLines(r)
	// Following the foot, the preview starts at a whole line: while what it
	// holds runs past the top, the oldest line goes, one a frame, rather
	// than a pale half of it showing under the head.
	// A row shown afresh, or a card that came or went, starts again with
	// all its lines.
	sig := fmt.Sprintf("%s|%t", r.key, s.previewHasPending(r))
	if s.previewSig != sig {
		s.previewSig, s.previewSkip = sig, 0
		c.Invalidate()
	}
	if sc := &s.previewScroll; s.previewFor != r.key || sc.Y >= sc.MaxY-1 {
		if s.previewFor == r.key && sc.MaxY > 0 && s.previewSkip < len(lines)-1 {
			s.previewSkip++
			c.Invalidate()
		}
		s.previewFor = r.key
		sc.Y = math.MaxFloat32
	}
	lines = lines[min(s.previewSkip, max(len(lines)-1, 0)):]
	titled := len(lines) > 0 && lines[0].user && strings.HasPrefix(strings.TrimSpace(lines[0].text), strings.TrimSuffix(r.title, "…"))
	if !titled || r.tokens > 0 {
		ui.Column(c).Shrink(0).Padding(0, 16, 12).Gap(4).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			if !titled {
				ui.Text(c, r.title).FontSize(15).FontWeight(600).MaxLines(2).Ellipsis("…").Tooltip(r.title)
			}
			if r.tokens > 0 {
				ui.Text(c, "累计用量 "+tokens(r.tokens)+" tokens").FontSize(11.5).FontFeatures("tnum").TextColor(pal.subtle)
			}
		})
	} else {
		ui.Box(c).Height(1).Shrink(0).Background(pal.hairline)
	}
	// The newest lines and what waits on the user stand at the foot: the
	// preview opens there and stays there, as the conversation does, so a
	// card's 允许 is in sight under however much came before it.
	scrollFading(c, pal, &s.previewScroll, func() {
		ui.Column(c).Padding(12, 16, 24).Gap(12).Children(func() {
			if r.handoff != "" && r.tk == nil {
				ui.Text(c, r.handoff).FontSize(12).TextColor(pal.subtle)
			}
			if r.tk != nil && r.tk.meta.Source != "" {
				ui.Text(c, "由 "+s.dispatchSource(r.v, r.tk)+" 派发").FontSize(12).TextColor(pal.subtle)
			}
			if r.term {
				if len(lines) == 0 {
					terminalFallback(c, pal, r.tk)
				}
				ui.Text(c, "终端会话 · 打开后可输入或停止本轮").FontSize(12).TextColor(pal.subtle)
			}
			if r.series != nil {
				for i := len(r.series.runs) - 1; i >= 0; i-- {
					old := r.series.runs[i]
					if old.tk != r.tk && smallButton(c, btnGhost, "查看"+executionLabel(i+1, old)).Key("attempt:"+old.tk.meta.ID).Clicked() {
						s.openTask(r.v, old.tk.meta.ID)
					}
				}
			}
			if !r.term && len(lines) == 0 && r.panel == nil && !s.previewHasPending(r) {
				ui.Text(c, "暂无会话记录").FontSize(12.5).TextColor(pal.subtle)
			}
			// The words render as the conversation renders them: Markdown,
			// not its source; the user's own in their bubble.
			for i, ln := range lines {
				ln := ln
				if ln.step {
					fadeBlock(ui.Text(c, ln.text).FontSize(12).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Tooltip(ln.text))
					continue
				}
				if ln.user {
					ui.Row(c).Key(fmt.Sprintf("preview:%d", i)).Justify(ui.End).Children(func() {
						fadeBlock(ui.Column(c).MaxWidthPercent(85).Padding(8, 12).Radius(radL).Background(pal.hover)).Children(func() {
							markdown.View(c, ln.text, pal.md)
						})
					})
					continue
				}
				fadeBlock(ui.Column(c).Key(fmt.Sprintf("preview:%d", i))).Children(func() {
					markdown.View(c, ln.text, pal.md)
				})
			}
			s.previewEnding(c, pal, r)
			s.taskPreviewPending(c, pal, r)
			if task := r.panel; task != nil {
				switch {
				case task.Offline:
					ui.Text(c, "来源离线").FontSize(12).TextColor(t.TextMuted)
				case task.Restored:
					ui.Text(c, "等待插件确认").FontSize(12).TextColor(t.TextMuted)
				case taskWaitsForChoice(task):
					s.panelChoices(c, pal, task)
				case len(lines) == 0:
					ui.Text(c, "暂无执行回报 · "+s.pluginTitle(task.Plugin)).FontSize(12.5).TextColor(pal.subtle)
					ui.Text(c, "派单编号 "+task.ID).FontSize(12).Selectable()
					if !task.UpdatedAt.IsZero() {
						ui.Text(c, "最后更新 "+when(task.UpdatedAt)).FontSize(12)
					}
					if smallButton(c, btnSecondary, "查看派单来源").Clicked() {
						s.page = pageInbox + task.Plugin
					}
				}
			}
		})
	})
	// A plugin, a missing contact and a read-only task cannot accept text.
	// Never clear a draft for a send that would immediately be ignored.
	if !s.previewTakesText(r) {
		return
	}
	var chat *botChat
	if r.bot != nil {
		chat = s.botChatState(botPage(r.bot.Home, r.bot.ID))
	}
	in := s.previewDraft(r.key)
	// The page's own box in its compact cut: the same ＋, 交给, settings,
	// model and send or stop as the task's or the bot's page, in that order.
	// Each row keeps its own words, so what was written for one task is not
	// in the box of the next one shown.
	ui.Column(c).Shrink(0).Padding(8, 12, 12).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
		if chat != nil {
			s.botComposer(c, pal, *r.bot, chat, in, "preview:"+r.key, "追问，发给 "+r.botName, true)
			return
		}
		v, tk := r.v, r.tk
		var stop func()
		if tk.session.Running() && !tk.stopping {
			stop = func() { s.stop(v, tk) }
		}
		placeholder := "追问，发给 " + r.botName
		if tk.session.Running() {
			placeholder = runningPlaceholder(v.pending(tk))
		}
		s.composerRunning(c, pal, v, tk, in, "preview:"+r.key, placeholder, 1, false,
			func(text string) { s.queueMessage(v, tk, text) }, nil, stop, true)
	})
}

// headWord is the state a row's detail says over it: the group's word, and
// for a task waiting on the user what it waits for (等你确认), the word its
// own page says (statusOf).
func (r taskRow) headWord() string {
	if r.group == groupWait && r.state != "" {
		return r.state
	}
	return taskGroups[r.group].title
}

// previewEnding is how a task that is not running ended, with the way on
// its own page offers: a send that did not go and a failed turn get the
// error card and its actions, a turn the user stopped its bar with 继续.
func (s *Shell) previewEnding(c *ui.Context, pal *palette, r taskRow) {
	v, tk := r.v, r.tk
	if r.term || v == nil || tk == nil || tk.session.Running() || tk.starting {
		return
	}
	if tk.err != "" {
		if !s.envBlocks(tk) {
			s.errorCard(c, pal, "err:"+tk.meta.ID, failureOf(tk.err), func() {
				tk.err = ""
				s.send(v, tk, "继续")
			})
		}
		return
	}
	es := displayEntries(tk)
	if len(es) == 0 || es[len(es)-1].Kind != events.Notice {
		return
	}
	e := es[len(es)-1]
	var resume func()
	if stoppedByUser(e) && s.previewTakesText(r) {
		resume = func() { s.send(v, tk, "继续") }
	}
	s.noticeRow(c, pal, v, tk, e, resume)
}

// previewTakesText reports whether the row's detail has a box: a bot's card
// does, and a task that can take a message now; a plugin's, a read-only task
// and one held in a terminal or handed over do not.
func (s *Shell) previewTakesText(r taskRow) bool {
	if r.bot != nil {
		return true
	}
	return !r.term && r.tk != nil && r.v != nil && !s.readOnly(r.tk) && r.tk.meta.HeldBy == "" && r.tk.meta.HandedTo == ""
}

// previewDraft is the preview's box for a row: each row keeps its own words,
// so a message written for one task is not left in the box of the next.
func (s *Shell) previewDraft(key string) *string {
	if s.previewDrafts == nil {
		s.previewDrafts = map[string]*string{}
	}
	if in := s.previewDrafts[key]; in != nil {
		return in
	}
	in := new(string)
	s.previewDrafts[key] = in
	return in
}

// previewHasPending reports whether the preview shows an approval or a
// question of the row.
func (s *Shell) previewHasPending(r taskRow) bool {
	if r.v == nil || r.tk == nil {
		return false
	}
	id := r.tk.meta.ID
	for _, a := range r.v.approvals {
		if owner, _, ok := r.v.owner(a.req.SessionID); ok && !a.answered && owner.meta.ID == id {
			return true
		}
	}
	for _, q := range r.v.questions {
		if owner, _, ok := r.v.owner(q.req.SessionID); ok && !q.answered && owner.meta.ID == id {
			return true
		}
	}
	return false
}

// taskPreviewPending renders unanswered approvals and questions for the
// selected task directly inside the preview pane so users can act without
// leaving the task list.
func (s *Shell) taskPreviewPending(c *ui.Context, pal *palette, r taskRow) {
	if r.v == nil || r.tk == nil {
		return
	}
	id := r.tk.meta.ID
	for _, a := range r.v.approvals {
		if a.answered {
			continue
		}
		if owner, _, ok := r.v.owner(a.req.SessionID); ok && owner.meta.ID == id {
			a := a
			ui.Column(c).Key("tp-ap:" + a.req.RequestID).Children(func() {
				s.approvalCard(c, pal, r.v, a, nil)
			})
		}
	}
	for _, q := range r.v.questions {
		if q.answered {
			continue
		}
		if owner, _, ok := r.v.owner(q.req.SessionID); ok && owner.meta.ID == id {
			q := q
			ui.Column(c).Key("tp-q:" + q.req.RequestID).Children(func() {
				s.questionCard(c, pal, r.v, q, nil)
			})
		}
	}
}

// previewLine is a line of a row's preview, and whether the user said it.
type previewLine struct {
	step bool
	text string
	user bool
}

// previewLines are a row's latest progress: the last few words of a session,
// in order, else a card's note. The request the title was made of is the
// title already, so it is not said twice.
func (s *Shell) previewLines(r taskRow) []previewLine {
	if r.tk == nil {
		if r.body != "" && r.body != r.title {
			return []previewLine{{text: r.body}}
		}
		return nil
	}
	var lines []previewLine
	es := displayEntries(r.tk)
	for i := len(es) - 1; i >= 0 && len(lines) < 6; i-- {
		e := es[i]
		if e.Kind == events.Tool {
			brief := toolVerb(e.ToolName)
			if commandTool(e.ToolName) {
				brief, _ = stepBrief(e)
			}
			if brief == "" || sensitiveTerminalLine.MatchString(brief) {
				brief = "执行工具"
			}
			// A step still open says how its task is going, as the head
			// does: one waiting on the user is not 进行中.
			word := stepStatus(e)
			if e.Busy() && r.group != groupRun {
				word = r.headWord()
			}
			lines = append(lines, previewLine{text: word + " · " + brief, step: true})
			continue
		}
		if e.Kind != events.User && e.Kind != events.Assistant {
			continue
		}
		text := strings.TrimSpace(e.Text)
		if text == "" || e.Kind == events.User && text == strings.TrimSpace(r.title) {
			continue
		}
		if d, ok := dispatchFor(r.tk, e); ok {
			text = d.requirement()
		}
		lines = append(lines, previewLine{text: text, user: e.Kind == events.User})
	}
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	return lines
}

// onIndex reports whether a task runs on Index herself, as the window names
// her.
func onIndex(tk *taskView) bool {
	if tk == nil {
		return false
	}
	kind := tk.meta.RuntimeKind()
	return kind == "dsh" || alrt.NormalizeKind(kind) == alrt.KindIndex
}

// boardContact is the contact of a bot's card.
func (s *Shell) boardContact(it app.BoardItem) (app.Contact, bool) {
	for _, ct := range s.bots.contacts {
		if ct.ID == it.Assignee && (it.Home == "" || ct.Home == it.Home) {
			return ct, true
		}
	}
	return app.Contact{}, false
}
