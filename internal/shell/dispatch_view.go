package shell

import (
	"cmp"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

const dailySource = "@precinct/daily"

type dispatchInfo struct {
	Ticket            string `json:"ticket_id"`
	Title, Assignment string
	Trigger           struct{ Text string }
}

func (d dispatchInfo) requirement() string {
	body := strings.TrimSpace(strings.TrimPrefix(d.Assignment, "Routing note (not the source request):"))
	if body == "" {
		body = d.Trigger.Text
	}
	return body
}

// Decode only the worker envelope the daily plugin sent as its first prompt.
// A later user message containing JSON must retain its original presentation.
func dispatchFor(t *taskView, e *events.Entry) (d dispatchInfo, ok bool) {
	if t == nil || t.meta.Source != dailySource || t.session == nil || len(t.session.Entries) == 0 || t.session.Entries[0] != e || e.Kind != events.User || !strings.HasPrefix(e.Text, "你在替用户的助手（Index）执行一个任务。") {
		return
	}
	_, raw, found := strings.Cut(e.Text, "```json\n")
	if !found {
		return
	}
	raw, found = strings.CutSuffix(strings.TrimSpace(raw), "\n```")
	ok = found && json.Unmarshal([]byte(raw), &d) == nil && d.Ticket != "" && d.Title != "" && d.requirement() != ""
	return
}

// briefEntry is a message a plugin sent into the task (Entry.From): a bot's
// brief to its executor, the next stage it hands over. They are the bot's
// instructions, not the user's words: one quiet line of who handed what
// over, under it what the bot passes on from the user, and the text itself
// only on asking.
func (s *Shell) briefEntry(c *ui.Context, pal *palette, v *wsView, tk *taskView, e *events.Entry) {
	k := "brief:" + e.Key
	text := agents.StripRebuild(e.Text)
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, s.briefLine(v, tk, e)).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		if smallButton(c, btnGhost, map[bool]string{true: tx("收起原文"), false: tx("查看原文")}[tk.open[k]]).Clicked() {
			tk.open[k] = !tk.open[k]
		}
	})
	if said := briefRelayed(text); said != "" {
		ui.Text(c, tx("转达：")+said).FontSize(13).TextColor(c.Theme().TextMuted).MaxLines(3).Ellipsis("…").Selectable()
	}
	if tk.open[k] {
		ui.Text(c, text).FontSize(13).Selectable()
	}
}

// briefLine says who handed over what: 「阿桂 交办 · 实现与自检」.
func (s *Shell) briefLine(v *wsView, tk *taskView, e *events.Entry) string {
	line := s.briefSender(v, tk, e) + tx(" 交办")
	if stage := briefStage(agents.StripRebuild(e.Text)); stage != "" {
		line += " · " + stage
	}
	return line
}

// briefSender is who sent a plugin's message into tk: the bot whose card's
// hand runs the task or that dispatched it, else the bot a hand is of,
// else the plugin.
func (s *Shell) briefSender(v *wsView, tk *taskView, e *events.Entry) string {
	if o, ok := s.ownerOf(v, tk); ok && o.ct.Name != "" {
		return o.ct.Name
	}
	src := cmp.Or(tk.meta.Source, e.From)
	if rest, ok := strings.CutPrefix(src, "hand:"); ok {
		if home, bot, ok := strings.Cut(rest, ":"); ok {
			if ct, ok := s.contact(botPage(home, bot)); ok {
				return ct.Name
			}
		}
		return tx("bot")
	}
	if strings.HasPrefix(src, "bot:") || v == nil {
		return tx("bot")
	}
	return s.sourceLabel(v.ws, src)
}

// briefStage is the stage a brief hands over, from its 阶段： line (the
// daily plugin's coding tasks: 计划, 实现与自检, 修正, 跟进; a review's report
// line starts 阶段：独立审查 · …): "" when it names none, or only the
// placeholder of the report it asks for.
func briefStage(text string) string {
	for line := range strings.Lines(text) {
		stage, ok := strings.CutPrefix(strings.TrimSpace(line), "阶段：")
		if !ok {
			continue
		}
		stage, _, _ = strings.Cut(stage, " · ")
		stage = strings.TrimSpace(stage)
		if stage == "" || strings.ContainsAny(stage, "<>|") || utf8.RuneCountInString(stage) > 16 {
			return ""
		}
		return stage
	}
	return ""
}

// briefRelayed is what a brief passes on from the user: the daily plugin
// quotes their words under 原话： (主人说： from older daily plugins),
// each line after "> ".
func briefRelayed(text string) string {
	var rest string
	ok := false
	for _, mark := range []string{"\n原话：\n", "\n主人说：\n"} {
		if _, rest, ok = strings.Cut(text, mark); ok {
			break
		}
	}
	if !ok {
		return ""
	}
	var said []string
	for line := range strings.Lines(rest) {
		line = strings.TrimRight(line, "\r\n")
		q, ok := strings.CutPrefix(line, ">")
		if !ok {
			break
		}
		said = append(said, strings.TrimPrefix(q, " "))
	}
	return strings.TrimSpace(strings.Join(said, "\n"))
}

func dispatchTicket(t *taskView) string {
	if t == nil || t.meta.Source != dailySource || t.session == nil || len(t.session.Entries) == 0 {
		return ""
	}
	first := t.session.Entries[0]
	if first == nil || first.Kind != events.User {
		return ""
	}
	if first.Text != t.ticketPrompt {
		t.ticketPrompt, t.ticketID = first.Text, ""
		if d, ok := dispatchFor(t, first); ok {
			t.ticketID = d.Ticket
		}
	}
	return t.ticketID
}

// Each ticket may have several execution sessions, even after its panel
// entry has expired. Only the original dispatch envelope identifies a ticket.
type dispatchKey struct{ source, ws, ticket string }
type dispatchGroups map[dispatchKey]*dispatchGroup
type dispatchGroup struct {
	runs          []dispatchRun // oldest first, so the displayed ordinal stays stable
	primary       *taskView
	ordinal       map[*taskView]int
	unreadHistory bool
}
type dispatchRun struct {
	tk     *taskView
	word   string
	active bool
}

func (g dispatchGroups) add(ws string, tk *taskView, m mark, word string) {
	if ws == "" || tk == nil || tk.meta.Source != dailySource {
		return
	}
	ticket := dispatchTicket(tk)
	if ticket == "" {
		return
	}
	key := dispatchKey{tk.meta.Source, ws, ticket}
	set := g[key]
	if set == nil {
		set = &dispatchGroup{}
		g[key] = set
	}
	active := m == markWait || m == markRun || tk.session.Running() || tk.session.AgentsRunning() > 0 || tk.starting || tk.run != nil || word == wordWaitRuntime
	set.runs = append(set.runs, dispatchRun{tk, word, active})
}

// Keep every pending/running or explicitly pinned attempt reachable on
// its own row. An old session updated by reading or renaming it must not
// displace a newer execution.
func (g dispatchGroups) resolve() map[*taskView]*dispatchGroup {
	var index map[*taskView]*dispatchGroup
	for _, set := range g {
		sort.Slice(set.runs, func(i, j int) bool {
			a, b := set.runs[i].tk.meta, set.runs[j].tk.meta
			if !a.CreatedAt.Equal(b.CreatedAt) {
				return a.CreatedAt.Before(b.CreatedAt)
			}
			return a.ID < b.ID
		})
		set.primary = set.runs[len(set.runs)-1].tk
		if len(set.runs) < 2 {
			continue
		}
		if index == nil {
			index = make(map[*taskView]*dispatchGroup)
		}
		set.ordinal = make(map[*taskView]int, len(set.runs))
		for i, run := range set.runs {
			set.ordinal[run.tk] = i + 1
			if run.active {
				set.primary = run.tk
			}
			index[run.tk] = set
		}
		for _, run := range set.runs {
			if run.tk.meta.Unread && !set.visible(run.tk) {
				set.unreadHistory = true
				break
			}
		}
	}
	return index
}

func (g *dispatchGroup) visible(tk *taskView) bool {
	if g == nil || tk == g.primary || tk.meta.Pinned {
		return true
	}
	n := g.ordinal[tk]
	return n == 0 || g.runs[n-1].active
}

// An open history item belongs to the primary row for keyboard navigation.
// It still opens its own transcript and retains its own draft and actions.
func (g *dispatchGroup) contains(tk, current *taskView) bool {
	return tk == current || g != nil && tk == g.primary && current != nil && !g.visible(current)
}

func (g *dispatchGroup) label(tk *taskView) string {
	if tk == g.primary {
		return txn("%d 次", len(g.runs))
	}
	return fmt.Sprintf(tx("第 %d 次"), g.ordinal[tk])
}

func executionLabel(n int, r dispatchRun) string {
	label := fmt.Sprintf(tx("第 %d 次"), n)
	if at := r.tk.meta.CreatedAt; !at.IsZero() {
		label += " · " + at.Local().Format("01/02 15:04")
	}
	if r.word != "" {
		label += " · " + tx(r.word)
	}
	if r.tk.meta.Unread {
		label += tx(" · 未读")
	}
	return label
}

func (s *Shell) executionMenu(c *ui.Context, pal *palette, v *wsView, tk *taskView, g *dispatchGroup) {
	if g == nil {
		return
	}
	label := g.label(tk)
	active := s.page == pageWS+v.ws.ID
	if active && tk == g.primary && v.current != tk.meta.ID && g.contains(tk, v.tasks[v.current]) {
		label = g.label(v.tasks[v.current])
	}
	b := ui.Row(c).Key("runs:"+tk.meta.ID).Height(24).Padding(0, 4).AlignItems(ui.Center).Gap(2).Shrink(0).Radius(radS).Cursor(ui.CursorPointer).Focusable().Label(txn("查看%d次执行", len(g.runs))).Tooltip(tx("查看执行记录"))
	if b.Hovered() {
		b.Background(pal.hover)
	}
	b.Children(func() {
		ink := c.Theme().TextMuted
		if tk == g.primary && g.unreadHistory {
			ink = c.Theme().Accent
			b.Tooltip(tx("此前执行有未读消息"))
		}
		ui.Text(c, label).FontSize(11.5).TextColor(ink).SingleLine()
		ui.Icon(c, icChevron).Size(10, 10).TextColor(pal.subtle)
	})
	b.PopoverMenuButton(func(m *ui.Menu) {
		for i := len(g.runs) - 1; i >= 0; i-- {
			r := g.runs[i]
			if m.Item(executionLabel(i+1, r)).Radio(active && v.current == r.tk.meta.ID).Chosen() {
				s.openTask(v, r.tk.meta.ID)
			}
		}
	})
}

func joinDispatches(rows []taskRow) []taskRow {
	groups := dispatchGroups{}
	for _, r := range rows {
		groups.add(r.ws, r.tk, r.mark, r.state)
	}
	if len(groups) == 0 {
		return rows
	}
	series := groups.resolve()
	panels := map[*taskView]*app.PanelTask{}
	for _, r := range rows {
		if p := r.panel; p != nil && r.tk == nil && r.bot == nil {
			if group := groups[dispatchKey{p.Plugin, p.WorkspaceID, p.ID}]; group != nil {
				panels[group.primary] = p
			}
		}
	}
	out := rows[:0]
	for _, r := range rows {
		if p := r.panel; p != nil && r.tk == nil && r.bot == nil && groups[dispatchKey{p.Plugin, p.WorkspaceID, p.ID}] != nil {
			continue
		}
		if p := panels[r.tk]; p != nil {
			r.panel = p
		}
		r.series = series[r.tk]
		if r.series.visible(r.tk) {
			out = append(out, r)
		}
	}
	return out
}

func (s *Shell) dispatchReceipt(c *ui.Context, pal *palette, plugin, id, detail string, at time.Time) bool {
	run, ok := strings.CutPrefix(id, "task-started-")
	if !ok || run == "" || plugin != dailySource {
		return false
	}
	sid := app.TaskSessionID(plugin, run)
	v, tk := s.dispatchSession(plugin, sid)
	if tk == nil {
		cardBox(c, pal, cardPlain).Padding(12, 16).Gap(8).Children(func() {
			title, _, _ := strings.Cut(detail, "。进展在那个工作区的任务里看")
			if _, subject, found := strings.Cut(title, "」开始："); found {
				ui.Text(c, subject).FontWeight(600).MaxLines(2).Ellipsis("…")
			}
			state := tx("已派发 · 暂无关联任务")
			if !at.IsZero() {
				state += " · " + when(at)
			}
			ui.Text(c, state).FontSize(12).TextColor(pal.subtle)
			if smallButton(c, btnSecondary, tx("查看看板")).Clicked() {
				s.page = PageTasks
			}
		})
		return true
	}
	m, word := s.sessionMark(v, tk, tk.isTerminal() && tk.term != nil)
	if word == "" {
		word = tx("已派发")
	}
	cardBox(c, pal, cardPlain).Padding(12, 16).Gap(8).Children(func() {
		ui.Text(c, taskTitle(tk)).FontWeight(600).MaxLines(2).Ellipsis("…")
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			statusTag(c, pal, m, word)
			ui.Text(c, s.taskWho(tk)+" · "+v.ws.Name).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			if ch := s.bots.chats[s.page]; ch != nil {
				narrow := s.sheetW(c) < sidePanelW+460
				i := ch.outputs.forTask(tk)
				if i >= 0 && (narrow || ch.rail != "progress" || ch.outputs.selected != i || ch.outputs.query != "") &&
					smallButton(c, btnSecondary, tx("查看产物")).Clicked() {
					ch.rail, ch.narrowPanel = "progress", narrow
					ch.outputs.selectSource(i)
				}
			}
			if smallButton(c, btnSecondary, tx("打开任务")).Clicked() {
				s.openTask(v, sid)
			}
		})
		if m == markWait {
			return
		}
		if tk.session.Running() {
			ui.Text(c, nowLine(v, tk, moodWorking)).FontSize(12).TextColor(pal.subtle).MaxLines(2).Ellipsis("…")
			return
		}
		if m == markDone {
			if reply := lastTurn(tk.session).Reply; reply != "" {
				ui.Text(c, clip(oneLine(reply), 180)).FontSize(12).TextColor(pal.subtle).MaxLines(2).Ellipsis("…")
				return
			}
		}
		if !tk.meta.UpdatedAt.IsZero() {
			ui.Text(c, tx("最后更新 ")+when(tk.meta.UpdatedAt)).FontSize(12).TextColor(pal.subtle)
		}
	})
	return true
}
