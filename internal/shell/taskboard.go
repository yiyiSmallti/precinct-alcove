package shell

import (
	"fmt"
	"sort"
	"strings"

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
// each task is going (进行中, 等你, 卡住, 完成), each row naming the bot, the
// tokens it took and when it last moved; and, beside the list, the latest
// progress of the row chosen with a box to add to it. A double click, or
// 打开, goes to the task's workbench.

// taskGroup is one group of the list: what it is called, its mark, and its
// place in the order.
var taskGroups = []struct {
	key, title string
	m          mark
}{
	{"run", "进行中", markRun},
	{"wait", "等你", markWait},
	{"stuck", "卡住", markFail},
	{"done", "完成", markDone},
}

// groupOf is the group a state falls in: at rest settles with the finished.
func groupOf(m mark) int {
	switch m {
	case markRun:
		return 0
	case markWait:
		return 1
	case markFail:
		return 2
	}
	return 3
}

// taskRow is one task of the page: what it is, how it is going, who does it,
// the tokens it took, and a way to open it and to preview it.
type taskRow struct {
	key     string
	title   string
	botName string
	face    func(*ui.Context, float32) // the bot's picture, nil for none
	mark    mark
	state   string
	tokens  int
	updated string
	group   int
	// A terminal session runs no executor: its row says which program it is
	// and the state it rests in, rather than the bot that has it.
	term    bool
	program string
	// v and tk are a session's own: its preview and its input draw on them.
	// card body is a bot's card's note.
	body string
	open func()
	v    *wsView
	tk   *taskView
}

// taskRows is every task the page shows: the user's own sessions (Index's
// work), the bots' cards, and the plugins' tasks, each with the bot that
// does it.
func (s *Shell) taskRows() []taskRow {
	var out []taskRow
	idx := s.indexContact()
	for _, row := range s.panelBuiltinFiltered("") {
		v := s.views[row.ws]
		if v == nil {
			continue
		}
		tk := v.tasks[row.id]
		if tk == nil {
			continue
		}
		m, word := markRun, wordRunning
		switch {
		case row.term:
			m, word = s.termStatus(v, tk)
		default:
			if st, ok := s.statusOf(v, tk); ok {
				m, word = st.mark, st.word
			} else {
				m, word = markRest, ""
			}
		}
		title := row.title
		if title == "" {
			title = taskTitle(tk)
		}
		ws, id := row.ws, row.id
		out = append(out, taskRow{
			key: "t:" + ws + "/" + id, title: title,
			botName: idxName(s, idx),
			face:    func(c *ui.Context, size float32) { s.botFace(c, idx, size) },
			mark:    m, state: word, tokens: taskTokens(tk), updated: when(row.updated),
			group: groupOf(m), term: row.term, program: row.program, v: v, tk: tk,
			open: func() {
				if v := s.view(ws); v != nil {
					s.openTask(v, id)
				}
			},
		})
	}
	for _, it := range s.bots.board {
		it := it
		if it.Title == "" {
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
		if found {
			open = func() { s.openBot(ct) }
		}
		out = append(out, taskRow{
			key: "b:" + it.ID, title: it.Title, botName: name, face: face,
			mark: m, state: panelStateWord(it.State), tokens: cardTokens(it), updated: when(it.UpdatedAt),
			group: groupOf(m), body: cardNote(it), open: open,
		})
	}
	if s.App == nil {
		return out
	}
	pts := s.App.PanelTasks()
	for i := range pts {
		t := pts[i]
		plugin := t.Plugin
		var face func(*ui.Context, float32)
		if b := s.face(plugin); b != nil {
			face = func(c *ui.Context, size float32) { avatar(c, b, size) }
		}
		m := panelTaskMark(t.State)
		out = append(out, taskRow{
			key: "p:" + t.Plugin + "/" + t.ID, title: t.Title, botName: s.pluginTitle(plugin), face: face,
			mark: m, state: panelStateWord(t.State), group: groupOf(m), body: t.Detail,
		})
	}
	return out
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

// taskTokens is a session's tokens all told: the sum of its replies, or what
// its context holds when no reply history was kept.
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
	return tk.session.Context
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
	q := strings.ToLower(strings.TrimSpace(s.boardSearch))
	var out []taskRow
	for _, r := range rows {
		if s.panelFilter == panelFilterTerminal {
			if !r.term {
				continue
			}
		} else if s.panelFilter != "" && taskGroups[r.group].key != s.panelFilter {
			continue
		}
		if s.botFilter != "" && r.botKey() != s.botFilter {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(r.title), q) {
			continue
		}
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].group != out[j].group {
			return out[i].group < out[j].group
		}
		return out[i].updated > out[j].updated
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

// taskStateFilters are the state filter's chips, each with its count.
func (s *Shell) taskStateFilters(c *ui.Context, pal *palette, rows []taskRow) {
	for _, d := range []struct{ key, label string }{
		{"", "全部"}, {"run", "进行中"}, {"wait", "等你"}, {"stuck", "卡住"}, {panelFilterTerminal, "终端会话"},
	} {
		d := d
		n := 0
		for _, r := range rows {
			switch {
			case d.key == "":
				n++
			case d.key == panelFilterTerminal:
				if r.term {
					n++
				}
			case taskGroups[r.group].key == d.key:
				n++
			}
		}
		chip := chipButton(c, pal, "ts:"+d.key, "筛选 "+d.label, s.panelFilter == d.key)
		chip.Children(func() { ui.Text(c, fmt.Sprintf("%s %d", d.label, n)).FontSize(12) })
		if chip.Clicked() {
			s.panelFilter = d.key
		}
	}
}

// botFilters are the bots' pictures, each a filter; clicking one narrows the
// list to its work, clicking it again lets go.
func (s *Shell) botFilters(c *ui.Context, pal *palette) {
	for _, ct := range s.bots.contacts {
		ct := ct
		on := s.botFilter == ct.Name
		// design-value: 圆形按钮: 半径是边长的一半
		b := ui.Row(c).Key("bf:"+ct.ID).Size(26, 26).Radius(13).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).Focusable().Label("按 " + ct.Name + " 筛选").Transition(fade)
		switch {
		case on:
			b.Background(pal.selected)
		case b.Hovered():
			b.Background(pal.hover)
		}
		b.Children(func() {
			size := float32(20)
			if on {
				size = 22
			}
			s.botFace(c, ct, size)
		})
		if b.Clicked() {
			if on {
				s.botFilter = ""
			} else {
				s.botFilter = ct.Name
			}
		}
	}
}

// taskSearchField is the head's search over the titles.
func taskSearchField(c *ui.Context, pal *palette, value *string) {
	ui.Row(c).Height(btnS.h).Width(200).Padding(0, 8).Gap(4).AlignItems(ui.Center).Radius(radL).Border(1, pal.hairline).Background(pal.content).Children(func() {
		ui.Icon(c, icSearch).Size(13, 13).TextColor(pal.subtle).Shrink(0)
		ui.TextInput(c, value).Background(ui.Transparent).Border(0, ui.Transparent).Padding(0).FontSize(12).Grow(1).MinWidth(0).Label("搜索编号或标题")
	})
}

// botHandMenu is the head's 交给 bot: the work goes to Index, who hands it
// out, or a bot takes it straight. 新任务 itself stays the plain button the
// sidebar had, so ⌘N and the tests' click land where they always did.
func (s *Shell) botHandMenu(c *ui.Context, pal *palette) {
	t := c.Theme()
	b := ui.Row(c).Key("bot-hand").Height(28).Padding(0, 8).Gap(4).AlignItems(ui.Center).Radius(radM).Border(1, pal.hairline).Cursor(ui.CursorPointer).Focusable().Label("交给 bot").Transition(fade)
	if b.Hovered() {
		b.Background(pal.hover)
	}
	b.Children(func() {
		ui.Text(c, "交给 bot").FontSize(12).TextColor(t.TextMuted)
		ui.Icon(c, icChevron).Size(10, 10).TextColor(pal.subtle).Shrink(0)
	})
	b.PopoverMenuButton(func(mn *ui.Menu) {
		if mn.Item("交给 Index，由她分派").Chosen() {
			s.newTaskHere()
		}
		for _, ct := range s.bots.contacts {
			ct := ct
			if ct.ID == bots.IndexID {
				continue
			}
			if mn.Item("交给 " + ct.Name).Chosen() {
				s.openBot(ct)
			}
		}
	})
}

// taskList is the left column: the rows grouped by how they are going.
func (s *Shell) taskList(c *ui.Context, pal *palette, rows []taskRow) {
	t := c.Theme()
	if len(rows) == 0 {
		ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Text(c, "没有符合的任务。").FontSize(13).TextColor(t.TextMuted)
		})
		return
	}
	ui.Scroll(c).Grow(1).Children(func() {
		ui.Column(c).Padding(4, 0, 24).Children(func() {
			last := -1
			for _, r := range rows {
				r := r
				if r.group != last {
					last = r.group
					g := taskGroups[r.group]
					ui.Row(c).Height(32).Padding(4, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						dot(c, markColor(c, pal, g.m))
						ui.Text(c, g.title).FontSize(12).FontWeight(600).TextColor(t.TextMuted).Shrink(0)
						n := 0
						for _, o := range rows {
							if o.group == r.group {
								n++
							}
						}
						ui.Text(c, fmt.Sprint(n)).FontSize(11.5).TextColor(pal.subtle).FontFeatures("tnum").Shrink(0)
					})
				}
				s.taskRowView(c, pal, r)
			}
		})
	})
}

// taskRowView is one row: its state, title, tag, tokens, the bot that does
// it and when it last moved. A click selects it for the preview; a double
// click opens it.
func (s *Shell) taskRowView(c *ui.Context, pal *palette, r taskRow) {
	t := c.Theme()
	sel := s.taskSel == r.key
	openFromTitle := false
	row := ui.Row(c).Key("tr:"+r.key).Height(36).Padding(0, 16).Gap(8).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().Transition(fade)
	switch {
	case sel:
		row.Background(pal.selected)
	case row.Hovered():
		row.Background(pal.hover)
	}
	row.Children(func() {
		stateMark(c, pal, r.mark)
		// The title is the way in, as the list has always been: a click on it
		// opens the task, while a click anywhere else on the row previews it
		// beside the list.
		title := ui.Text(c, r.title).FontSize(13).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Label(r.title).Cursor(ui.CursorPointer)
		if r.open != nil {
			title.PopoverMenu(func(m *ui.Menu) {
				if r.tk != nil && r.v != nil {
					s.taskContextMenu(m, r.v, r.tk, sel)
					return
				}
				if m.Item("打开任务").Chosen() {
					r.open()
				}
			})
			if title.Clicked() {
				openFromTitle = true
			}
		}
		if r.state != "" {
			statusTag(c, pal, r.mark, r.state)
		}
		// A task with its own worktree or session layer opens its diff here,
		// as the task page always has.
		if r.v != nil && r.tk != nil && s.canShowChanges(r.v, r.tk) {
			ws, id := r.v.ws.ID, r.tk.meta.ID
			if smallButton(c, btnGhost, "查看改动").Clicked() {
				s.openTaskDiff(ws, id)
			}
		}
		if r.tokens > 0 {
			ui.Text(c, tokens(r.tokens)).FontSize(11.5).FontFeatures("tnum").TextColor(t.TextMuted).Shrink(0)
		}
		if r.term {
			// A terminal session has no executor: it says which program it
			// is, as the task page always has.
			ui.Text(c, "终端会话 · "+termsess.Title(r.program)).FontSize(11.5).TextColor(t.TextMuted).SingleLine().Shrink(0)
		} else {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
				if r.face != nil {
					r.face(c, 16)
				}
				ui.Text(c, r.botName).FontSize(11.5).TextColor(t.TextMuted).SingleLine()
			})
		}
		if r.updated != "" {
			ui.Text(c, r.updated).FontSize(11).TextColor(pal.subtle).Shrink(0)
		}
	})
	// A session's row carries the menu the sidebar used to: rename, pin,
	// unread, copy, reveal, open in the terminal, leave the list.
	if r.tk != nil && r.v != nil {
		v, tk := r.v, r.tk
		row.PopoverMenu(func(m *ui.Menu) { s.taskContextMenu(m, v, tk, sel) })
	}
	if openFromTitle && r.open != nil {
		r.open()
		return
	}
	if row.DoubleClicked() && r.open != nil {
		r.open()
		return
	}
	if row.Clicked() {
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

// taskPreview is the right column: the row's latest progress and a box to
// add to it, with a way to open the task.
func (s *Shell) taskPreview(c *ui.Context, pal *palette, r taskRow) {
	t := c.Theme()
	ui.Row(c).Height(46).Shrink(0).Padding(0, 12).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		stateMark(c, pal, r.mark)
		ui.Text(c, r.title).FontSize(13).FontWeight(600).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		if r.open != nil {
			if smallButton(c, btnSecondary, "打开").Clicked() {
				r.open()
			}
		}
		if iconButton(c, pal, icClose, "关闭预览", false).Clicked() {
			s.taskSel = ""
		}
	})
	ui.Row(c).Shrink(0).Padding(4, 12).Gap(4).AlignItems(ui.Center).Children(func() {
		ui.Text(c, taskGroups[r.group].title).FontSize(11.5).TextColor(markColor(c, pal, r.mark)).Shrink(0)
		// design-value: 小圆点: 半径是边长的一半
		ui.Box(c).Size(2.5, 2.5).Radius(1.25).Background(pal.subtle).Shrink(0)
		ui.Text(c, r.botName).FontSize(11.5).TextColor(t.TextMuted).Shrink(0)
		if r.updated != "" {
			// design-value: 小圆点: 半径是边长的一半
			ui.Box(c).Size(2.5, 2.5).Radius(1.25).Background(pal.subtle).Shrink(0)
			ui.Text(c, r.updated).FontSize(11.5).TextColor(pal.subtle).Shrink(0)
		}
	})
	ui.Scroll(c).Grow(1).Children(func() {
		ui.Column(c).Padding(8, 12, 12).Gap(8).Children(func() {
			lines := s.previewLines(r)
			if len(lines) == 0 {
				ui.Text(c, "还没有内容。").FontSize(12.5).TextColor(pal.subtle)
			}
			// The words render as the conversation renders them: Markdown,
			// not its source.
			for i, ln := range lines {
				ln := ln
				ui.Column(c).Key(fmt.Sprintf("preview:%d", i)).Children(func() {
					markdown.View(c, ln, pal.md)
				})
			}
		})
	})
	ui.Row(c).Shrink(0).Padding(8, 12).Gap(8).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
		in := ui.TextInput(c, &s.previewInput).Height(28).Padding(0, 8).Radius(radL).Border(1, pal.hairline).Background(pal.content).FontSize(12).Grow(1).MinWidth(0).Label("补充要求或追问")
		if in.Submitted() && strings.TrimSpace(s.previewInput) != "" {
			text := s.previewInput
			s.previewInput = ""
			s.sendPreview(r, text)
		}
		send := roundButton(c, pal, icSend, "发送", true, strings.TrimSpace(s.previewInput) == "")
		if send {
			text := s.previewInput
			s.previewInput = ""
			s.sendPreview(r, text)
		}
	})
}

// previewLines are a row's latest progress: the last few words of a session,
// in order, else a card's note.
func (s *Shell) previewLines(r taskRow) []string {
	if r.tk == nil {
		if r.body != "" {
			return []string{r.body}
		}
		return nil
	}
	var lines []string
	for _, e := range r.tk.session.Entries {
		if e.Kind != events.User && e.Kind != events.Assistant {
			continue
		}
		if strings.TrimSpace(e.Text) == "" {
			continue
		}
		lines = append(lines, e.Text)
	}
	if len(lines) > 6 {
		lines = lines[len(lines)-6:]
	}
	return lines
}

// sendPreview sends the preview's words to the row's task or bot.
func (s *Shell) sendPreview(r taskRow, text string) {
	if r.tk != nil && r.v != nil {
		s.queueMessage(r.v, r.tk, text)
		return
	}
	if r.face == nil {
		return
	}
	// A bot's card: the words go to the bot's conversation.
	for _, ct := range s.bots.contacts {
		if ct.Name != r.botName {
			continue
		}
		page := botPage(ct.Home, ct.ID)
		if s.bots.chats == nil {
			s.bots.chats = map[string]*botChat{}
		}
		ch := s.bots.chats[page]
		if ch == nil {
			ch = &botChat{busy: map[string]bool{}}
			s.bots.chats[page] = ch
		}
		s.sendBot(ct, ch, text)
		return
	}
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
