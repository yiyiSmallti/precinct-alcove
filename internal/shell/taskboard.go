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
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// The task page (structure v2, multi-bot): the head's view switch, its one
// filter (project, state, bot), the search and a new task; the list in the
// order of how urgent each task is (等你, 出错, 进行中, …), each row naming
// its project, the bot and how long ago it last moved; and, beside the list,
// the latest progress of the row chosen with a box to add to it. Clicking anywhere on a
// row previews it; 打开 in the preview goes to the task's workbench.

// taskRow is one task of the page: what it is, how it is going, who does it,
// and a way to open it and to preview it.
type taskRow struct {
	match        string
	series       *dispatchGroup
	pending      int
	firstPending string
	key          string
	id           string // original task/card ID, without the UI key's prefix
	ws           string // the workspace's ID, "" when it has none
	// loose is a request waiting on the user that no task of the page
	// carries (a plugin's reminder, a request of no task): a row of 等你
	// that opens in 待处理, so the counts and the list are one set.
	loose    bool
	title    string
	wsName   string
	handoff  string
	botName  string
	executor string
	face     func(*ui.Context, float32) // the bot's picture, nil for none
	mark     mark
	state    string
	updated  time.Time
	group    int
	// A terminal session runs no executor: its row says which program it is
	// and the state it rests in, rather than the bot that has it.
	term    bool
	program string
	// v and tk are a session's own: its preview and its input draw on them.
	// card body is a bot's card's note.
	body string
	open func()
	bot  *app.Contact // exact recipient for a card's follow-up
	// card is set on a bot's card's row: its head offers 删除.
	card  bool
	orch  bool // orchestration card: only its own actions, never generic card ones
	panel *app.PanelTask
	v     *wsView
	tk    *taskView
	// device is where the row's work runs (markRowDevices), deviceName
	// how the board names it.
	device, deviceName string
}

// taskRows is every task the page shows: the user's own sessions (Index's
// work), the bots' cards, and the plugins' tasks, each with the bot that
// does it.
func (s *Shell) taskRows() []taskRow {
	var out []taskRow

	// A bot's card is one row, as a dispatch's runs are (joinDispatches):
	// the executors of its hand work and wait under it, so one decision is
	// one 等你 and what they ask is the card's 去处理, under the bot.
	hands, handWS := s.handSessions(), map[string]string{}
	for _, row := range s.panelBuiltinFiltered("") {
		v := s.views[row.ws]
		if v == nil {
			continue
		}
		tk := v.tasks[row.id]
		if tk == nil {
			continue
		}
		if it := hands[[2]string{row.ws, row.id}]; it != nil {
			if handWS[it.ID] == "" {
				handWS[it.ID] = row.ws
			}
			continue
		}
		who, face := s.taskWho(tk), s.taskFace(tk)
		if o, ok := s.ownerOf(v, tk); ok && o.card != nil && o.ofBot() {
			who, face = o.ct.Name, s.ownerFace(o)
		}
		m, word := s.sessionMark(v, tk, row.term)
		title := row.title
		if title == "" {
			title = taskTitle(tk)
		}
		ws, id := row.ws, row.id
		if row.queued {
			word = queueText(s.App.TaskQueueLabel(ws, id))
		}
		out = append(out, taskRow{
			key: "t:" + ws + "/" + id, id: id, ws: ws, title: title, wsName: row.wsName,
			handoff: s.dispatchBy(tk), botName: who, face: face,
			mark: m, state: word, updated: row.updated,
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
	// An organisation Issue's Ticket (Index's row) and the card its bot
	// works it on are one piece of work: the card's row stands for both.
	tickets, gone := map[string]bool{}, map[string]bool{}
	adopted := map[string]bool{}
	for _, it := range s.boardItems() {
		if it.Title == "" || it.Plugin != "" {
			continue
		}
		if p := it.Project; p != nil && p.TicketID != "" {
			tickets[p.TicketID] = true
		}
		if it.AdoptKey != "" {
			adopted[it.AdoptKey], adopted[it.ID] = true, true
		}
		if s.cardWorkGone(it) {
			gone[it.ID] = true
			continue
		}
		ct, found := s.boardContact(it)
		name := it.AssigneeName
		var face func(*ui.Context, float32)
		if found {
			name = ct.Name
			face = func(c *ui.Context, size float32) { s.botFace(c, ct, size) }
		}
		m, word := s.itemMark(it)
		state := word
		if it.Review {
			state = wordRunning
		}
		if it.QueueLabel != "" {
			word = queueText(it.QueueLabel)
		}
		var open func()
		var recipient *app.Contact
		if found {
			open = func() { s.openBot(ct) }
			if !it.ReadOnly {
				recipient = &ct
			}
		}
		// A card bound to no workspace is in the one its executors work in.
		ws := it.WorkspaceID
		if ws == "" {
			ws = handWS[it.ID]
		}
		cards[it.ID] = len(out)
		executor := ""
		if it.Executor != "" {
			executor = s.panelExecutorLabel(it.Executor)
		}
		out = append(out, taskRow{
			handoff: s.cardRoute(it), key: "b:" + it.ID, id: it.ID, ws: ws, title: it.Title, botName: name, executor: executor, face: face, bot: recipient, card: true, orch: isOrchCard(it), wsName: workspaceName(ws),
			mark: m, state: word, updated: it.UpdatedAt,
			group: groupOf(m, state), body: s.cardNote(it), open: open,
		})
	}
	for _, t := range s.panelTaskList() {
		plugin := t.Plugin
		if i, ok := cards[t.ID]; ok && (plugin == app.BoardPlugin || plugin == app.OrchestrationPlugin) {
			out[i].panel = &t
			continue
		}
		if adopted[t.ID] && plugin != app.BoardPlugin {
			continue // an older read-only row of an adopted card
		}
		if plugin == app.BoardPlugin && gone[t.ID] {
			continue
		}
		if tickets[t.ID] && (plugin == dailySource || plugin == s.assistantPlugin()) {
			continue
		}
		var face func(*ui.Context, float32)
		if plugin != "" && plugin == s.assistantPlugin() {
			face = func(c *ui.Context, size float32) { s.indexPicture(c, size) }
		} else if b := s.face(plugin); b != nil {
			face = func(c *ui.Context, size float32) { avatar(c, b, size) }
		}
		name := s.pluginTitle(plugin)
		// A plugin's task a bot runs (executor bot:<id>) is the bot's row.
		if o, ok := s.panelBot(&t); ok {
			name, face = o.ct.Name, s.ownerFace(o)
		}
		m := panelTaskMark(t.State)
		out = append(out, taskRow{
			key: "p:" + t.Plugin + "/" + t.ID, id: t.ID, title: t.Title, botName: name, face: face,
			ws: t.WorkspaceID, wsName: workspaceName(t.WorkspaceID), panel: &t, updated: t.UpdatedAt,
			mark: m, state: panelStateWord(t.State), group: groupOf(m, panelStateWord(t.State)), body: t.Detail,
		})
	}
	return joinDispatches(out)
}

// itemMark is a board item's mark and word: its state's; a card waiting
// for its checker says who is checking; a card waiting on its pull
// request's review is under way (wordInReview): the review is done on the
// forge, nothing waits in Alcove.
func (s *Shell) itemMark(it app.BoardItem) (mark, string) {
	if it.AwaitingCheck() {
		return markRun, fmt.Sprintf(tx("%s 验收中"), s.checkerName(it.Checker))
	}
	if it.Review {
		return markRun, wordInReview
	}
	// A card waiting for cards it handed on in its group is under way:
	// it gives up its place, not its owner's attention.
	if it.AwaitingHand() {
		return markRun, wordHandWait
	}
	return panelTaskMark(it.State), panelStateWord(it.State)
}

// itemMark is the context-free part of itemMark, kept for callers with no
// shell contacts.
func itemMark(it app.BoardItem) (mark, string) {
	if it.AwaitingHand() {
		return markRun, wordHandWait
	}
	if it.Review {
		return markRun, wordInReview
	}
	return panelTaskMark(it.State), panelStateWord(it.State)
}

// cardWorkGone reports whether a card's work is gone from here: it ended
// (stopped, failed or done), and none of the sessions its executors ran in
// here is left, for the user deleted them. The board has nothing of it to
// open and lists it no more; the card stays the bot's record. A card that
// never ran (a failure to start), or ran where this window cannot look,
// still shows.
func (s *Shell) cardWorkGone(it app.BoardItem) bool {
	switch panelTaskMark(it.State) {
	case markStop, markFail, markDone:
	default:
		return false
	}
	ran := cardSessions(&it)
	if len(ran) == 0 {
		return false
	}
	for _, e := range ran {
		if v := s.views[e.WorkspaceID]; v == nil || v.tasks[e.SessionID] != nil {
			return false
		}
	}
	return true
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

// cardNote is a bot's card's latest word: what it is doing, or the question
// it waits on the user for.
func cardNote(it app.BoardItem) string {
	if it.QueueLabel != "" {
		return queueText(it.QueueLabel)
	}
	if it.State == board.Waiting && it.Question == "" && it.Note != "" {
		return schedulerNote(it.Note)
	}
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
	rows = s.boardMatches(rows)
	s.syncBoardFilters()
	words := strings.Fields(strings.ToLower(s.boardSearch))
	var out []taskRow
	for _, r := range rows {
		if !s.boardSel.passes(r) {
			continue
		}
		if len(words) > 0 && r.match == "" && !matchesWords(words, r.title+" "+r.id+" "+r.wsName+" "+r.botName+" "+r.body) {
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

// boardPad is the margin 看板's lists keep from the sheet's edge, the title
// bar's own.
const boardPad float32 = 20

// boardBar is the line under 看板's title bar: its views, and at the right
// what narrows the one shown.
func (s *Shell) boardBar(c *ui.Context, pal *palette, tools func()) {
	ui.Row(c).Key("board-bar").Height(paneHeadH).Shrink(0).Padding(0, 12, 0, boardPad).Gap(12).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		// The tabs stand on the bar's hairline, so the line under the one
		// shown lies on it.
		ui.Column(c).Height(paneHeadH).Justify(ui.End).Shrink(0).Children(func() { s.boardTabs(c, pal) })
		ui.Row(c).Grow(1).Basis(0).MinWidth(0).Gap(8).AlignItems(ui.Center).Justify(ui.End).Children(tools)
	})
}

// boardFind is what narrows 任务: the one filter and the search. It reports
// whether the search was submitted.
func (s *Shell) boardFind(c *ui.Context, pal *palette, rows []taskRow, shown int) bool {
	s.boardFilter(c, pal, rows, shown)
	// On a narrow sheet the search gives way, so the filter still says what
	// it narrows to.
	w := float32(200)
	if s.sheetW(c) < 560 {
		w = 88
	}
	field := ui.SearchField(c.Key("board-search"), &s.boardSearch).Width(w).Shrink(1).MinWidth(88).
		Label(tx("搜索编号或标题")).Placeholder(tx("搜索任务")).Tooltip(s.shortcutTip(tx("搜索编号、标题、文件夹、执行者或对话正文"), "find"))
	if s.boardFocus {
		field.Focus()
	}
	return field.Submitted()
}

// boardNew is the title bar's action: 新任务, or the folder to add before
// there can be one.
func (s *Shell) boardNew(c *ui.Context, pal *palette) {
	if v := s.view(s.curWS); v != nil {
		s.newEntryButton(c, pal, v)
	} else if !s.preparing && button(c, btnPrimary, tx("添加项目…")).Clicked() {
		s.createWorkspace()
	}
}

// newEntryButton is the title bar's one main action: 新任务, split, its
// chevron half the menu of the runtime that drives it — or a terminal session. Start in
// the named workspace; only an explicit choice in the menu changes the
// runtime of an existing draft. The menu drops under the button, its end
// at the button's; on 看板 with a task's detail open it moves left by the
// detail's width, so it ends at the list's edge and never covers the
// detail's title (it cut it mid-word when it hung over it).
func (s *Shell) newEntryButton(c *ui.Context, pal *palette, v *wsView) {
	name := s.wsName(v.ws)
	main, b := splitButton(c, tx("新任务"), tx("新建"))
	main.Tooltip(s.shortcutTip(fmt.Sprintf(tx("在「%s」里新建任务"), name), "new"))
	b.Tooltip(tx("选择运行时，或新建终端任务"))
	if main.Clicked() {
		s.newTask(v.ws.ID)
	}
	if b.Clicked() {
		s.newMenuOpen = !s.newMenuOpen
	}
	ui.PopoverBase(c, b, &s.newMenuOpen, func(panel ui.Element) {
		panel.AttachTo(b, ui.AnchorBottomEnd, ui.AnchorTopEnd)
		if s.page == PageTasks && s.boardDetailW > 0 {
			panel.Right(s.boardDetailW)
		}
		floatSurface(c, pal, panel.Margin(4, 0, 0, 0).Width(240).Padding(4))
		// Two kinds of start, each under its word: 交给 a runtime, which
		// does the task, or a new terminal task, where the user works the
		// program themselves. A terminal row says what it is (终端 · Claude
		// Code) and how it differs (在终端里自己操作).
		panelHeading(c, pal, tx("交给"))
		for _, rt := range s.runtimeChoices(v) {
			if rt.why != "" {
				continue // the new-task page's menu says why
			}
			if listRow(c, pal, "new:"+rt.kind, tx("交给 ")+s.runtimeTitle(rt.kind), false, func() {
				s.executorMark(c, rt.kind, 18)
				ui.Text(c, rt.label).FontSize(13).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			}) {
				s.newMenuOpen = false
				s.pickRuntime(v, rt.kind)
				s.newTask(v.ws.ID)
			}
		}
		if s.canControlDesktop() {
			ui.Box(c).Height(1).Background(pal.hairline).Margin(4, 4)
			panelHeading(c, pal, tx("新终端任务"))
			programs := []string{}
			for _, a := range s.sessionAgents() {
				programs = append(programs, a.ID)
			}
			for _, p := range append(programs, termsess.Shell) {
				p := p
				title, sub := tx("终端 · ")+termsess.Title(p), tx("在终端里自己操作")
				if p == termsess.Shell {
					title, sub = termsess.Title(p), tx("空的命令行，自己输命令")
				}
				r := ui.Row(c).Key("term:"+p).Padding(4, 8).Gap(8).AlignItems(ui.Center).Radius(radL).Cursor(ui.CursorPointer).
					Focusable().Label(sessionItem(p)).Tooltip(title + " · " + sub).Transition(fade)
				if r.Hovered() {
					r.Background(pal.hover)
				}
				r.Children(func() {
					if p == termsess.Shell {
						ui.Row(c).Size(18, 18).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
							ui.Icon(c, icTerminal).Size(15, 15).TextColor(c.Theme().TextMuted)
						})
					} else {
						s.agentFace(c, p, 18)
					}
					ui.Column(c).Grow(1).MinWidth(0).Children(func() {
						ui.Text(c, title).FontSize(13).SingleLine().Ellipsis("…")
						ui.Text(c, sub).FontSize(11.5).TextColor(pal.subtle).SingleLine().Ellipsis("…")
					})
				})
				if r.Clicked() {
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
// carries. The chips and the project overview count this one list
// (countRows), and the group heads the rows of it they list, so no number
// can name a set the list does not show.
func (s *Shell) boardRows() []taskRow {
	rows := s.taskRows()
	rows = append(rows, markBoardPending(rows, s.inboxEntries())...)
	s.markRowDevices(rows)
	return rows
}

// Match by the original session or plugin and task ID, never by title.
// Requests without a task row become rows of their own.
func markBoardPending(rows []taskRow, entries []inboxEntry) []taskRow {
	if len(entries) == 0 {
		return nil
	}
	sessions := map[*taskView]*taskRow{}
	panels := map[[2]string]*taskRow{}
	cards := map[string]*taskRow{}
	for i := range rows {
		r := &rows[i]
		if strings.HasPrefix(r.key, "b:") {
			cards[r.id] = r
		}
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
		// A request of an executor whose task the board does not list is
		// its card's.
		if o := e.owner; r == nil && o != nil && o.card != nil {
			r = cards[o.card.ID]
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

// countRows is the one count of a list of rows: the board's chips and the
// project overview's bar read it. 等你 counts the pending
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

// taskList is the left column: the rows in the order of taskGroups, most
// urgent first, each group a section with its word and how many rows it
// lists at the left, folding while no filter narrows the view. A group of
// one has its head as much as a group of five, or its row would read as one
// more of the group above. What of a row waits in 待处理 is its own button's
// count (去处理 2), not the head's.
func (s *Shell) taskList(c *ui.Context, pal *palette, rows []taskRow, width float32) {
	t := c.Theme()
	s.taskPicks.begin(pickBoard)
	if len(rows) == 0 {
		ui.Column(c).Grow(1).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Text(c, tx("没有符合的任务。")).FontSize(13).TextColor(t.TextMuted)
			if s.taskFiltersActive() && button(c, btnSecondary, tx("清除全部筛选")).Clicked() {
				s.clearBoardFilters()
				s.boardSearch = ""
			}
		})
		return
	}
	filtering := s.taskFiltersActive()
	per := [groupDone + 1]int{}
	for _, r := range rows {
		per[r.group]++
	}
	// The rows' own width: the section's, less the column of its name where
	// splitSection sets that beside them.
	width -= 2 * boardPad
	if width >= splitMin {
		width -= splitLabelW + 20
	}
	cols := boardColumns{
		width: width,
		// A column that says the same on every row says nothing: the
		// executor shows only when the rows have more than one between them,
		// the project only when they come from more than one.
		executors: boardExecutors(rows),
		projects:  len(s.boardSel.WS) != 1 && boardProjects(rows),
		devices:   boardDevices(rows),
	}
	ui.Scroll(c).Grow(1).Children(func() {
		ui.Column(c).Padding(0, boardPad, 32).Children(func() {
			for gi, g := range taskGroups {
				if per[gi] == 0 {
					continue
				}
				folded := !filtering && s.taskFold[g.key]
				sec := splitSection(c, pal, "tg:"+g.key, tx(g.title), per[gi], func() {
					if folded {
						return
					}
					first := true
					for _, r := range rows {
						if r.group == gi {
							s.taskRowView(c, pal, r, cols, first)
							first = false
						}
					}
				})
				if !filtering {
					sec.Children(func() { s.groupFold(c, pal, g.key, tx(g.title), folded) })
				}
			}
		})
	})
}

// groupFold folds a group from its name: the whole of the name's column
// takes the click, with the arrow at its end.
func (s *Shell) groupFold(c *ui.Context, pal *palette, key, title string, folded bool) {
	b := ui.Row(c).Key("fold:"+key).Absolute().Left(0).Top(12).Size(splitLabelW, pal.boardRowH).Padding(0, 8, 0, 0).Radius(radM).
		AlignItems(ui.Center).Justify(ui.End).Cursor(ui.CursorPointer).Focusable().Label(title).Expanded(!folded)
	b.Children(func() {
		ink := pal.subtle
		if b.Hovered() {
			ink = c.Theme().Text
		}
		ic := ui.Icon(c, icChevron).Size(12, 12).TextColor(ink)
		if folded {
			ic.Rotate(-90)
		}
	})
	if b.Clicked() {
		if s.taskFold == nil {
			s.taskFold = map[string]bool{}
		}
		s.taskFold[key] = !folded
	}
}

// The list's columns, the same on every row: the state, the title with its
// tags, one action (去处理 or 查看改动), the project, the executor, then the
// time, right-aligned to the list's edge. A cell a row has nothing for stays
// empty at its width, so nothing after it moves.
const (
	colStatus   float32 = 16
	colProject  float32 = 104
	colExecutor float32 = 112
	colAction   float32 = 72
	colTime     float32 = 72
)

// boardColumns is what the list's rows show: their width and the columns
// that say something on this list.
type boardColumns struct {
	width                        float32
	executors, projects, devices bool
}

// boardProjects reports whether the rows come from more than one project.
func boardProjects(rows []taskRow) bool {
	for _, r := range rows {
		if r.wsName != rows[0].wsName {
			return true
		}
	}
	return false
}

// taskRowView is one row on the list's columns. A click anywhere on the row
// selects it for the preview (a request with no task opens in 待处理); the
// task's own menu is on the row, and 打开 is in the preview.
func (s *Shell) taskRowView(c *ui.Context, pal *palette, r taskRow, cols boardColumns, first bool) {
	t := c.Theme()
	width := cols.width
	if r.tk != nil && s.renameOnBoard && s.renamingWS == r.v.ws.ID && s.renamingID == r.id {
		ui.Row(c).Key("rename:"+r.key).Height(pal.boardRowH).Padding(0, 8).AlignItems(ui.Center).Children(func() {
			s.taskRenameField(c, r.v, r.tk)
		})
		return
	}
	sel := s.taskSel == r.key
	actionTaken := false
	row := lineRow(c, pal, "tr:"+r.key, first).Cursor(ui.CursorPointer).Focusable()
	if r.loose {
		row.Label(tx("处理：") + r.title)
	} else {
		// The sidebar lists the same task by its bare title; the row's
		// name says it is a task so the two stay distinct.
		row.Label(tx("任务：") + r.title)
	}
	picked := false
	if r.tk != nil && r.v != nil {
		s.taskPicks.seen(pickBoard, spaceRef(r.v, r.tk))
		picked = s.taskPicks.has(spaceRef(r.v, r.tk))
	}
	if sel || picked {
		row.Background(pal.selected)
	}
	row.Children(func() {
		// Every row says its state the one way, in the one column: the
		// mark alone. The group's head over it says the word; a row says a
		// word of its own only where it is not the head's (子代理在跑 under
		// 进行中, 需要更新 under 已停止), after its title.
		ui.Row(c).Width(colStatus).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			stateMarkTip(c, pal, r.mark, stateTip(r.tk, tx(r.state)))
		})
		ui.Row(c).Grow(1).MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, r.title).FontSize(13).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…").Label(r.title).Tooltip(r.title)
			if r.panel != nil && r.tk == nil && r.panel.Plugin != app.BoardPlugin {
				ui.Text(c, tx("来自 ")+s.pluginTitle(r.panel.Plugin)).FontSize(11.5).TextColor(pal.subtle).Shrink(0).Tooltip(r.panel.Plugin + " · " + r.panel.ID)
			}
			if w := r.state; w != "" && w != taskGroups[r.group].title && !(r.term && w == wordTermRun) {
				ui.Text(c, tx(w)).FontSize(11.5).TextColor(markColor(c, pal, r.mark)).SingleLine().Shrink(0).MaxWidth(max(96, width*0.35)).Ellipsis("…").Tooltip(tx(w))
			}
			if r.series != nil {
				ui.Text(c, r.series.label(r.tk)).FontSize(11.5).TextColor(pal.subtle).Shrink(0)
			}
			rowDeviceTag(c, pal, r, cols)
			s.boardProgress(c, pal, r, width)
			if r.executor != "" && width >= 560 {
				ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Text(c, tx("执行者：")).FontSize(11.5).TextColor(pal.subtle).SingleLine()
					ui.Text(c, r.executor).FontSize(11.5).TextColor(pal.subtle).SingleLine().MaxWidth(100).Ellipsis("…").Tooltip(r.executor)
				})
			}
			if r.handoff != "" && width >= 700 {
				ui.Text(c, r.handoff).FontSize(11.5).TextColor(pal.subtle).SingleLine().MaxWidth(144).Ellipsis("…").Tooltip(r.handoff)
			}
		})
		// The row's one action, a small button in its own column: what of
		// it waits in 待处理, else, for a task with its own worktree or
		// session layer, its diff. The row keeps it when its detail is open:
		// a row's action does not come and go with the selection.
		ui.Row(c).Width(colAction).Shrink(0).AlignItems(ui.Center).Justify(ui.End).Children(func() {
			switch {
			case r.pending > 0:
				label := tx("去处理")
				if r.pending > 1 {
					label = fmt.Sprintf(tx("去处理 %d"), r.pending)
				}
				b := smallButton(c, btnSecondary, label).Label(tx("处理：") + r.title).Tooltip(tx("打开待处理事项"))
				if b.Clicked() {
					actionTaken = true
					s.openPending(r.firstPending)
				}
			case width >= 400 && r.v != nil && r.tk != nil && s.canShowChanges(r.v, r.tk):
				ws, id := r.v.ws.ID, r.tk.meta.ID
				if smallButton(c, btnGhost, tx("查看改动")).Clicked() {
					actionTaken = true
					s.openTaskDiff(ws, id)
				}
			}
		})
		if cols.projects && width >= 480 {
			ui.Text(c, r.wsName).Width(colProject).Shrink(0).FontSize(12).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Tooltip(r.wsName)
		}
		if cols.executors && width >= 480 {
			// Where the names have no room, the picture says who.
			named, w := width >= 560, colExecutor
			if !named {
				w = colStatus
			}
			ui.Row(c).Width(w).Shrink(0).Gap(4).AlignItems(ui.Center).Children(func() {
				if r.face != nil {
					ui.Row(c).Size(16, 16).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						r.face(c, 16)
					}).Label(r.botName).Tooltip(r.botName)
				}
				if !named {
					return
				}
				ui.Text(c, r.botName).Tooltip(r.botName).FontSize(12).TextColor(t.TextMuted).SingleLine().MinWidth(0).Shrink(1).Ellipsis("…")
			})
		}
		if width >= 360 {
			// How long ago it last moved, by one rule down the column
			// (when). A row whose source gave no time says so with a
			// dash, so the column has no holes.
			ui.Row(c).Width(colTime).Shrink(0).AlignItems(ui.Center).Justify(ui.End).Children(func() {
				at := "—"
				if !r.updated.IsZero() {
					at = when(r.updated)
				}
				ui.Text(c, at).FontSize(11.5).FontFeatures("tnum").TextColor(pal.subtle).SingleLine()
			})
		}
	})
	// A session's row carries the menu the sidebar used to: rename, pin,
	// unread, copy, reveal, open in the terminal, leave the list.
	switch {
	case r.tk != nil && r.v != nil:
		row.PopoverMenu(func(m *ui.Menu) { s.taskContextMenu(m, r.v, r.tk, true) })
	case r.open != nil:
		row.PopoverMenu(func(m *ui.Menu) {
			if m.Item(tx("打开任务")).Chosen() {
				r.open()
			}
		})
	}
	if actionTaken {
		return
	}
	if row.Clicked() {
		if r.tk != nil && r.v != nil && s.pickClick(pickBoard, r.v, r.tk, row.ClickModifiers()) {
			return
		}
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
	// In the order they came: what was said, then what waits on the user
	// now. A title taken from the first message is that message: the list's
	// selected row names the task, and the preview says it once, in the
	// message's own bubble.
	lines := s.previewLines(r)
	if r.match != "" && r.open != nil {
		if smallButton(c, btnGhost, tx("定位对话 · ")+clipRunes(r.match, 36)).MaxWidthPercent(100).Clicked() {
			r.open()
		}
	}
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
	// The head: where the row stands and its buttons, the title whole under
	// it, then where it is and who has it — the three on one left edge, the
	// mark standing in it as the meta line's picture does. What the task
	// cost in tokens is the task's overview's, not the head's. The new
	// task's menu drops left of this pane, never over its title.
	ui.Column(c).Shrink(0).Padding(8, 12, 12, 16).Gap(4).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Height(pal.rowSmallH).Gap(8).AlignItems(ui.Center).Children(func() {
			stateMark(c, pal, r.mark)
			ui.Text(c, tx(r.headWord())).FontSize(12).FontWeight(500).TextColor(markColor(c, pal, r.mark)).Shrink(0).SingleLine()
			ui.Spacer(c)
			// A task whose detail has its box stops from the box's own
			// stop; one that takes no text keeps the way to stop it here.
			if !r.term && r.v != nil && r.tk != nil && r.tk.session.Running() && !s.previewTakesText(r) {
				if smallButton(c, btnGhost, tx("停止")).Clicked() {
					s.stop(r.v, r.tk)
				}
			}
			if r.card && !r.orch {
				// 删除 asks once: nothing brings the card back.
				key := "card-delete:" + r.id
				if s.danger.waiting(key) {
					if smallButton(c, btnGhost, tx("返回")).Key("card-delete-back").Clicked() {
						s.danger.close()
					}
					if smallButton(c, btnDanger, tx("确认删除")).Label(tx("确认删除 ")+r.title).Clicked() && s.danger.press(key) {
						s.deleteCard(r.id)
					}
				} else if smallButton(c, btnGhost, tx("删除")).Label(tx("删除卡片 ") + r.title).Clicked() {
					s.danger.press(key)
				}
			}
			if r.open != nil {
				if smallButton(c, btnSecondary, tx("打开")).Clicked() {
					r.open()
				}
			}
			if iconButton(c, pal, icClose, tx("关闭预览"), false).Clicked() {
				s.taskSel = ""
			}
		})
		if !titled {
			ui.Text(c, r.title).FontSize(15).FontWeight(600).MaxLines(2).Ellipsis("…").Tooltip(r.title)
		}
		var meta []string
		if r.wsName != "" && len(s.boardSel.WS) != 1 {
			meta = append(meta, r.wsName)
		}
		if r.botName != "" {
			meta = append(meta, r.botName)
		}
		if r.executor != "" {
			meta = append(meta, fmt.Sprintf(tx("执行者：%s"), r.executor))
		}
		if !r.updated.IsZero() {
			meta = append(meta, when(r.updated))
		}
		if len(meta) > 0 {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if r.face != nil {
					ui.Row(c).Size(12, 12).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() { r.face(c, 14) })
				}
				ui.Text(c, strings.Join(meta, " · ")).FontSize(12).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			})
		}
	})
	// The newest lines and what waits on the user stand at the foot: the
	// preview opens there and stays there, as the conversation does, so a
	// card's 允许 is in sight under however much came before it.
	scrollFading(c, pal, &s.previewScroll, func() {
		ui.Column(c).Padding(12, 16, 24).Gap(12).Children(func() {
			if r.handoff != "" && r.tk == nil {
				ui.Text(c, r.handoff).FontSize(12).TextColor(pal.subtle)
			}
			if r.tk != nil && r.tk.meta.Source != "" {
				ui.Text(c, fmt.Sprintf(tx("由 %s 派发"), s.dispatchSource(r.v, r.tk))).FontSize(12).TextColor(pal.subtle)
			}
			if r.term {
				if len(lines) == 0 {
					terminalFallback(c, pal, r.tk)
				}
				ui.Text(c, tx("终端会话 · 打开后可输入或停止本轮")).FontSize(12).TextColor(pal.subtle)
			}
			if r.series != nil {
				for i := len(r.series.runs) - 1; i >= 0; i-- {
					old := r.series.runs[i]
					if old.tk != r.tk && smallButton(c, btnGhost, fmt.Sprintf(tx("查看%s"), executionLabel(i+1, old))).Key("attempt:"+old.tk.meta.ID).Clicked() {
						s.openTask(r.v, old.tk.meta.ID)
					}
				}
			}
			if !r.term && len(lines) == 0 && r.panel == nil && !s.previewHasPending(r) {
				ui.Text(c, tx("还没有进展")).FontSize(12.5).TextColor(pal.subtle)
			}
			s.previewTranscript(c, pal, r, lines)
			if r.card {
				if it, ok := s.boardCardByID(r.id); ok {
					s.cardResultsBlock(c, pal, &it)
				}
			}
			s.openCardDiscussion(c, pal, r)
			s.previewEnding(c, pal, r)
			s.taskPreviewPending(c, pal, r)
			s.rowMail(c, pal, r)
			if task := r.panel; task != nil {
				switch {
				case task.Offline:
					ui.Text(c, tx("来源离线")).FontSize(12).TextColor(t.TextMuted)
				case task.Restored:
					ui.Text(c, tx("等待插件确认")).FontSize(12).TextColor(t.TextMuted)
				case taskWaitsForChoice(task):
					s.panelChoices(c, pal, task)
				case len(lines) == 0:
					ui.Text(c, tx("暂无执行回报 · ")+s.pluginTitle(task.Plugin)).FontSize(12.5).TextColor(pal.subtle)
					ui.Text(c, tx("编号 ")+task.ID).FontSize(12).Selectable()
					if !task.UpdatedAt.IsZero() {
						ui.Text(c, tx("最后更新 ")+when(task.UpdatedAt)).FontSize(12)
					}
					if task.Plugin != app.OrchestrationPlugin && smallButton(c, btnSecondary, tx("查看来源")).Clicked() {
						s.page = pageInbox + task.Plugin
					}
				}
				s.orchestrationControls(c, task)
				s.orchestrationDeps(c, pal, task)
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
			s.botComposer(c, pal, *r.bot, chat, in, "preview:"+r.key, tx("追问，发给 ")+r.botName, true)
			return
		}
		v, tk := r.v, r.tk
		var stop func()
		if tk.session.Running() && !tk.stopping {
			stop = func() { s.stop(v, tk) }
		}
		placeholder := tx("追问，发给 ") + r.botName
		if tk.session.Running() {
			placeholder = followUpHint(v, tk)
		}
		s.composerRunning(c, pal, v, tk, in, "preview:"+r.key, placeholder, 1, false,
			func(text string) { s.followUpSend(v, tk, text, s.chatPrefs().SteerFollowUps) }, nil, stop, true)
	})
}

// previewTranscript is a row's latest lines (previewLines) as its task's
// conversation draws them: the words in Markdown, not its source, the
// user's own in their bubble, and a run of steps one block of the task
// page's own rows (stepRow), so the two read alike.
func (s *Shell) previewTranscript(c *ui.Context, pal *palette, r taskRow, lines []previewLine) {
	var ch changes
	md := pal.md
	if r.tk != nil {
		ch = r.tk.changes()
		if r.v != nil {
			md = s.previewMarkdown(pal, r.v, r.tk)
		}
	}
	for i := 0; i < len(lines); i++ {
		ln := lines[i]
		if ln.step != nil {
			j := i
			for j < len(lines) && lines[j].step != nil {
				j++
			}
			run := lines[i:j]
			ui.Column(c).Key(fmt.Sprintf("preview-steps:%d", i)).Gap(1).Margin(0, 0, 0, -4).Children(func() {
				for _, st := range run {
					s.stepRow(c, pal, r.v, r.tk, st.step, ch)
				}
			})
			i = j - 1
			continue
		}
		if ln.user {
			ui.Row(c).Key(fmt.Sprintf("preview:%d", i)).Justify(ui.End).Children(func() {
				fadeBlock(ui.Column(c).MaxWidthPercent(85).Padding(8, 12).Radius(radL).Background(pal.hover)).Children(func() {
					markdown.View(c, ln.text, md)
				})
			})
			continue
		}
		fadeBlock(ui.Column(c).Key(fmt.Sprintf("preview:%d", i))).Children(func() {
			markdown.View(c, ln.text, md)
		})
	}
}

// headWord is the state a row's detail says over it: the group's word, and
// for a task waiting on the user what it waits for (等你确认), the word its
// own page says (statusOf).
func (r taskRow) headWord() string {
	if r.group == groupWait && r.state != "" {
		return r.state
	}
	if r.group == groupRun && r.state != "" && r.state != taskGroups[r.group].title {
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
	s.noticeRow(c, pal, v, tk, e, s.lastCut(v, tk), resume)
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
	if s.isRemote() {
		key = s.remote.activeID + "\x00" + key
	}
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

// previewLine is a line of a row's preview: a step of the work, or words,
// and whether the user said them.
type previewLine struct {
	step *events.Entry
	text string
	user bool
}

// previewLines are a row's latest progress: the last few words and steps
// of a session, in order, else a card's note. The request the title was
// made of is the title already, so it is not said twice; a call waiting on
// its approval is the card under them, so it is not a step here as well.
func (s *Shell) previewLines(r taskRow) []previewLine {
	if r.tk == nil {
		if r.body != "" && r.body != r.title {
			return []previewLine{{text: r.body}}
		}
		return nil
	}
	waiting := map[string]bool{}
	if r.v != nil {
		as, _ := r.v.pending(r.tk)
		for _, a := range as {
			if a.req.CallID != "" {
				waiting[a.req.CallID] = true
			}
		}
	}
	var lines []previewLine
	es := displayEntries(r.tk)
	for i := len(es) - 1; i >= 0 && len(lines) < 6; i-- {
		e := es[i]
		if e.Kind == events.Tool {
			if !waiting[e.CallID] {
				lines = append(lines, previewLine{step: e})
			}
			continue
		}
		if e.Kind != events.User && e.Kind != events.Assistant {
			continue
		}
		text := strings.TrimSpace(e.Text)
		if text == "" || e.Kind == events.User && text == strings.TrimSpace(r.title) {
			continue
		}
		user := e.Kind == events.User
		if d, ok := dispatchFor(r.tk, e); ok {
			text = d.requirement()
		} else if user && e.From != "" {
			text, user = s.briefLine(r.v, r.tk, e), false
		}
		lines = append(lines, previewLine{text: text, user: user})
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
