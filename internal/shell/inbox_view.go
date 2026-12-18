package shell

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// 待处理 (IA v2): everything that waits on the user, listed on the left and
// shown whole on the right, where it can be answered without leaving the
// page. What waits is what waited before, one list: an approval to give, a
// question to answer, a run that failed, a plugin's request, a bot waiting
// to be added, a step that needs a terminal. The filters count the first
// three; the rest are listed under 全部.

// inboxListW is the room the list takes on the left.
const inboxListW float32 = 360

// inboxKind is what a thing on the page is.
type inboxKind int

const (
	kindApproval inboxKind = iota // a step past the workspace's bounds
	kindQuestion                  // the agent asks before going on
	kindFail                      // a run that ended badly
	kindAsk                       // a plugin asking to run a task
	kindPanel                     // a plugin's task waiting to start or on a decision
	kindTerm                      // a step that needs the user's terminal
	kindDraft                     // a bot waiting to be added as a contact
	kindCard                      // a plugin's card with buttons
	kindPlan                      // a plan written in 计划模式, to carry out or change
)

// word is the kind's tag.
func (k inboxKind) word() string {
	switch k {
	case kindApproval, kindAsk:
		return tx("审批")
	case kindQuestion:
		return tx("提问")
	case kindFail:
		return tx("失败")
	case kindPlan:
		return tx("计划")
	}
	return tx("通知")
}

// group is the filter the kind answers to, in the same words the row's tag
// uses: 审批, 提问, 通知, 失败.
func (k inboxKind) group() string {
	switch k {
	case kindApproval, kindAsk, kindPlan:
		return "approval"
	case kindQuestion:
		return "question"
	case kindFail:
		return "fail"
	}
	return "notice"
}

// tone is the kind's color.
func (k inboxKind) tone(c *ui.Context, pal *palette) ui.Color {
	switch k {
	case kindApproval, kindAsk, kindPlan:
		return pal.waiting
	case kindQuestion:
		return c.Theme().Accent
	case kindFail:
		return c.Theme().Danger
	}
	return pal.subtle
}

// inboxEntry is one thing on 待处理.
type inboxEntry struct {
	session *taskView      // also resolves a subagent to its owning conversation
	ws      string         // the workspace it comes from, "" for a plugin's or a bot's
	panel   *app.PanelTask // plugin or mirrored board task
	key     string
	kind    inboxKind
	face    func(c *ui.Context, size float32) // whose work it is
	who     string                            // and its name: the bot, or the plugin
	task    string                            // 工作区 · 任务
	at      time.Time
	title   string
	labels  string                            // the executor and branch it runs on, in the preview
	branch  string                            // the branch alone, on its own line in the list
	clock   bool                              // a reminder: the list draws its clock
	sum     string                            // a line of it, under the title in the list
	open    func()                            // 打开任务, nil when there is nothing to open
	body    func(c *ui.Context, pal *palette) // the preview
	// reply, when the user can answer in a line instead of clicking: what
	// is typed goes to the task as a message.
	reply func(c *ui.Context, pal *palette)
	slip  any // the approval or question it answers, for ⌘↵
	// owner is the bot whose work it is (ownership.go), nil for no one's.
	owner *workOwner
}

// inboxEntries is everything waiting on the user, the most pressing first:
// approvals, questions, failed runs, then the rest.
func (s *Shell) inboxEntries() []inboxEntry {
	var approvals, questions, fails, rest []inboxEntry
	s.eachWorkspace(func(v *wsView) {
		add := func(list *[]inboxEntry, e inboxEntry) {
			e.ws = v.ws.ID
			*list = append(*list, e)
		}
		for _, a := range v.approvals {
			if !a.answered {
				add(&approvals, s.approvalEntry(v, a))
			}
		}
		for _, q := range v.questions {
			if !q.answered {
				add(&questions, s.questionEntry(v, q))
			}
		}
		for _, tk := range ordered(v) {
			if e, ok := s.failEntry(v, tk); ok {
				add(&fails, e)
			}
			if s.planPending(v, tk) {
				add(&approvals, s.planEntry(v, tk))
			}
			for _, e := range s.acpEntries(v, tk) {
				add(&approvals, e)
			}
			// The approval or question card already says the task waits on
			// the user; the terminal needs their hand for the same step.
			if as, qs := v.pending(tk); len(as)+len(qs) > 0 {
				continue
			}
			if tk.term != nil {
				if !tk.term.needsTerminal {
					continue
				}
			} else if tk.remoteWait == "" {
				continue
			}
			add(&rest, s.termEntry(v, tk))
		}
	})
	asked, news := s.mailEntries()
	questions, rest = append(questions, asked...), append(rest, news...)
	for _, task := range s.waitingPanel() {
		rest = append(rest, s.panelEntry(&task))
	}
	for i, ask := range s.taskAsks {
		rest = append(rest, s.askEntry(ask, i))
	}
	for i := range s.bots.drafts {
		rest = append(rest, s.draftEntry(i))
	}
	for _, wc := range s.waitingCards() {
		rest = append(rest, s.cardEntry(wc))
	}
	out := make([]inboxEntry, 0, len(approvals)+len(questions)+len(fails)+len(rest))
	out = append(out, approvals...)
	out = append(out, questions...)
	out = append(out, fails...)
	out = append(out, rest...)
	// What came without a time of its own still says when it got here.
	for i := range out {
		if o, ok := s.entryOwner(out[i]); ok {
			s.ownedBy(&out[i], o)
		}
		if !out[i].at.IsZero() {
			continue
		}
		if s.inboxSince == nil {
			s.inboxSince = map[string]time.Time{}
		}
		at, seen := s.inboxSince[out[i].key]
		if !seen {
			at = time.Now()
			s.inboxSince[out[i].key] = at
		}
		out[i].at = at
	}
	return out
}

// inboxTask names where a request comes from: the workspace and the task,
// and the subagent when one asked.
func (s *Shell) inboxTask(v *wsView, sid string) string {
	tk, agent, ok := v.owner(sid)
	name := s.wsName(v.ws)
	if ok {
		name += " · " + taskTitle(tk)
		if agent != nil {
			name += tx(" · 子代理 ") + agentTask(*agent)
		}
	}
	return name
}

// taskFace is the picture of whoever carries a task out: the user's own
// agent when one runs it, Index's stone for her, else the executor's one
// picture (agentFace).
func (s *Shell) taskFace(tk *taskView) func(c *ui.Context, size float32) {
	if id := s.localAgent(tk); id != "" {
		return func(c *ui.Context, size float32) { s.agentFace(c, id, size) }
	}
	if onIndex(tk) || tk == nil {
		return func(c *ui.Context, size float32) { s.indexPicture(c, size) }
	}
	kind := tk.meta.RuntimeKind()
	return func(c *ui.Context, size float32) { s.agentFace(c, kind, size) }
}

// taskWho is the name of whoever carries a task out, as its face is its
// picture: the user's own agent, Index, or the executor.
func (s *Shell) taskWho(tk *taskView) string {
	if tk.isTerminal() {
		return termsess.Title(tk.meta.Terminal.Program) + tx(" · 终端")
	}
	if id := s.localAgent(tk); id != "" {
		return termsess.Title(id) + tx(" · 本机")
	}
	if tk == nil || onIndex(tk) {
		return s.agentName()
	}
	if title := s.runtimeTitle(tk.meta.RuntimeKind()); title != "" {
		return title
	}
	return s.agentName()
}

// pluginFace is a plugin's picture beside what it asks.
func (s *Shell) pluginFace(plugin string) func(c *ui.Context, size float32) {
	return func(c *ui.Context, size float32) { s.speakerMark(c, plugin, size) }
}

// approvalEntry is a step waiting for the user's yes or no.
func (s *Shell) approvalEntry(v *wsView, a *approval) inboxEntry {
	reason := a.req.DisplayReason.Text(s.Lang)
	if reason == "" {
		reason = a.req.Reason
	}
	tk, _, _ := v.owner(a.req.SessionID)
	var doing string
	if tk != nil {
		if call := tk.session.Call(a.req.CallID); call != nil {
			doing = firstString(call.Args, "command", "cmd")
			if doing == "" {
				doing = toolSummary(call.Args)
			}
		}
	}
	sum := reason
	if doing != "" {
		sum = doing
	}
	e := inboxEntry{
		key:     "ap:" + a.req.RequestID,
		kind:    kindApproval,
		session: tk,
		face:    s.taskFace(tk),
		who:     s.taskWho(tk),
		task:    s.inboxTask(v, a.req.SessionID),
		title:   approvalTitle(a.req.ToolName, reason),
		sum:     oneLine(sum),
		slip:    a,
	}
	// The line for an answer of the user's own is part of the card it
	// answers: inside it, over the buttons, which come last.
	var foot func(*ui.Context, *palette)
	if tk != nil {
		foot = func(c *ui.Context, pal *palette) { s.opinionField(c, pal, v, tk, e.key) }
	}
	e.body = func(c *ui.Context, pal *palette) { s.approvalCard(c, pal, v, a, foot) }
	if tk != nil {
		e.at = tk.meta.UpdatedAt
		// The executor and the branch, as the page said before: which model
		// carries it out, and what it is changing.
		e.labels = s.waitingLabels(v, tk.meta.ID)
		e.branch = s.waitingBranch(v, tk.meta.ID)
		id := tk.meta.ID
		e.open = func() { s.openTask(v, id) }
	}
	return e
}

// questionEntry is what the agent asks before going on.
func (s *Shell) questionEntry(v *wsView, q *question) inboxEntry {
	tk, _, _ := v.owner(q.req.SessionID)
	title, sum := tx("想先问你"), ""
	if len(q.req.Questions) > 0 {
		title = q.req.Questions[0].Question
		sum = q.req.Questions[0].Detail
		if sum == "" && len(q.req.Questions[0].Options) > 0 {
			sum = q.req.Questions[0].Options[0].Label
		}
	}
	e := inboxEntry{
		key:     "q:" + q.req.RequestID,
		kind:    kindQuestion,
		session: tk,
		face:    s.taskFace(tk),
		who:     s.taskWho(tk),
		task:    s.inboxTask(v, q.req.SessionID),
		title:   title,
		sum:     oneLine(sum),
		slip:    q,
	}
	// The card's own answers are the one place to type: a question takes
	// an answer of the user's own on it (自己写一个答案), so no second line
	// for a message to the task stands under it.
	e.body = func(c *ui.Context, pal *palette) { s.questionCard(c, pal, v, q, nil) }
	if tk != nil {
		e.at = tk.meta.UpdatedAt
		e.labels = s.waitingLabels(v, tk.meta.ID)
		e.branch = s.waitingBranch(v, tk.meta.ID)
		id := tk.meta.ID
		e.open = func() { s.openTask(v, id) }
	}
	return e
}

// failEntry is a run that ended badly, until the user has seen it.
func (s *Shell) failEntry(v *wsView, tk *taskView) (inboxEntry, bool) {
	// A read-only task (an older session whose runtime is gone) is not a run
	// that just failed: reinstall is its answer, not a line to the task.
	if s.readOnly(tk) {
		return inboxEntry{}, false
	}
	st, ok := s.statusOf(v, tk)
	if !ok || st.mark != markFail {
		return inboxEntry{}, false
	}
	key := "fail:" + v.ws.ID + "/" + tk.meta.ID
	if s.inboxSeen[key] {
		return inboxEntry{}, false
	}
	why := tk.err
	if why == "" {
		why = tx("这次运行出错了")
	}
	e := inboxEntry{
		key:     key,
		kind:    kindFail,
		session: tk,
		face:    s.taskFace(tk),
		who:     s.taskWho(tk),
		task:    s.wsName(v.ws) + " · " + taskTitle(tk),
		labels:  s.waitingLabels(v, tk.meta.ID),
		branch:  s.waitingBranch(v, tk.meta.ID),
		at:      tk.meta.UpdatedAt,
		title:   taskTitle(tk),
		sum:     oneLine(why),
		open:    func() { s.openTask(v, tk.meta.ID) },
		body:    func(c *ui.Context, pal *palette) { s.failBody(c, pal, tk, key, why) },
		reply:   func(c *ui.Context, pal *palette) { s.opinionField(c, pal, v, tk, key) },
	}
	return e, true
}

// planEntry is a plan the task wrote in 计划模式 and stopped on: the plan
// in the preview, carried out from here or changed in a line.
func (s *Shell) planEntry(v *wsView, tk *taskView) inboxEntry {
	key := "plan:" + v.ws.ID + "/" + tk.meta.ID
	es := tk.session.Entries
	plan := es[len(es)-1].Text
	return inboxEntry{
		key:     key,
		kind:    kindPlan,
		session: tk,
		face:    s.taskFace(tk),
		who:     s.taskWho(tk),
		task:    s.wsName(v.ws) + " · " + taskTitle(tk),
		labels:  s.waitingLabels(v, tk.meta.ID),
		branch:  s.waitingBranch(v, tk.meta.ID),
		at:      tk.meta.UpdatedAt,
		title:   taskTitle(tk),
		sum:     tx("计划写好了，等你确认"),
		open:    func() { s.openTask(v, tk.meta.ID) },
		body: func(c *ui.Context, pal *palette) {
			waitCard(c, pal, "plan:"+key).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					stateMark(c, pal, markWait)
					ui.Text(c, tx("计划写好了，等你确认")).FontSize(13).FontWeight(500).Grow(1)
				})
				chatStyle(ui.Text(c, clip(plan, 800)).TextColor(c.Theme().TextMuted).Selectable(), pal, false)
				if button(c, btnPrimary, tx("按计划执行")).Clicked() {
					s.confirmPlan(v, tk)
				}
			})
		},
		reply: func(c *ui.Context, pal *palette) { s.opinionField(c, pal, v, tk, key) },
	}
}

// termEntry is a step that needs the user's own terminal.
func (s *Shell) termEntry(v *wsView, tk *taskView) inboxEntry {
	why := tk.remoteWait
	if tk.term != nil {
		why = tk.term.why
	}
	why = terminalWhy(why)
	if why == "" {
		why = tx("这一步要在终端里操作")
	}
	id := tk.meta.ID
	return inboxEntry{
		key:     "term:" + v.ws.ID + "/" + id,
		kind:    kindTerm,
		session: tk,
		face:    s.taskFace(tk),
		who:     s.taskWho(tk),
		task:    s.wsName(v.ws) + " · " + taskTitle(tk),
		labels:  s.waitingLabels(v, tk.meta.ID),
		branch:  s.waitingBranch(v, tk.meta.ID),
		at:      tk.meta.UpdatedAt,
		title:   tx("需要在终端里操作"),
		sum:     oneLine(why),
		open:    func() { s.openTask(v, id) },
		body: func(c *ui.Context, pal *palette) {
			noteBar(c, pal, icTerminal, clip(why, 400), tx("去终端"), func() {
				s.openTask(v, id)
				s.setTermView(v, tk, viewTerminal)
			})
		},
	}
}

// panelEntry is a plugin's task waiting to start or on a decision.
func (s *Shell) panelEntry(task *app.PanelTask) inboxEntry {
	return inboxEntry{
		key:   "panel:" + task.Plugin + task.ID,
		kind:  kindPanel,
		panel: task,
		face:  s.pluginFace(task.Plugin),
		who:   s.pluginTitle(task.Plugin),
		task:  s.pluginTitle(task.Plugin),
		title: task.Title,
		sum:   oneLine(task.Detail),
		at:    task.UpdatedAt,
		body:  func(c *ui.Context, pal *palette) { s.waitingPanelRow(c, pal, task, true) },
	}
}

// askEntry is a plugin, or a bot, asking to run a task in one of the user's
// workspaces.
func (s *Shell) askEntry(ask *taskAsk, i int) inboxEntry {
	return inboxEntry{
		key:   fmt.Sprint("ask:", i, ask.plugin, ask.req.ID),
		kind:  kindAsk,
		face:  s.askFace(ask),
		who:   s.askWho(ask),
		task:  s.askWho(ask),
		title: ask.req.Title,
		sum:   oneLine(ask.req.Detail),
		at:    ask.at,
		body: func(c *ui.Context, pal *palette) {
			s.askCard(c, pal, ask, fmt.Sprint("ask:", i, ask.plugin, ask.req.ID), false)
		},
	}
}

// draftEntry is a bot Loom made, waiting on the owner's yes.
func (s *Shell) draftEntry(i int) inboxEntry {
	if i >= len(s.bots.drafts) {
		return inboxEntry{key: fmt.Sprint("draft:", i), kind: kindDraft}
	}
	pg := s.bots.drafts[i]
	face := app.Contact{ID: pg.ID, Name: pg.Name, Avatar: pg.Avatar}
	return inboxEntry{
		key:   "draft:" + pg.Draft,
		kind:  kindDraft,
		face:  func(c *ui.Context, size float32) { s.botFace(c, face, size) },
		who:   pg.Name,
		task:  tx("造 bot"),
		title: tx("加为联系人：") + pg.Name,
		sum:   oneLine(pg.Signature),
		body:  func(c *ui.Context, pal *palette) { s.draftPage(c, pal, pg) },
	}
}

// cardEntry is a plugin's card that still has buttons.
func (s *Shell) cardEntry(wc waitingCard) inboxEntry {
	title, sum := tx("等你点一下"), ""
	if wc.item.Card != nil {
		title, sum = wc.item.Card.Title, wc.item.Card.Body
	}
	source := s.pluginTitle(wc.plugin)
	if title == "组织" && strings.TrimSpace(sum) != "" {
		source = title
		line, rest, _ := strings.Cut(strings.TrimSpace(sum), "\n")
		if subject := strings.Trim(line, "#* \t\r"); subject != "" {
			title, sum = clip(subject, 80), rest
		}
	}
	at, _ := time.Parse(time.RFC3339, wc.item.TS)
	return inboxEntry{
		key:   "card:" + wc.plugin + wc.item.ID,
		kind:  kindCard,
		face:  s.pluginFace(wc.plugin),
		who:   source,
		task:  source,
		title: title,
		clock: wc.item.Card.reminder(),
		sum:   oneLine(sum),
		at:    at,
		body: func(c *ui.Context, pal *palette) {
			s.cardView(c, pal, wc.plugin, wc.item, "w:"+wc.plugin+wc.item.ID)
		},
	}
}

// inboxText is the line typed for one entry on the page, by its key.
func (s *Shell) inboxText(key string) *string {
	if s.inboxKeys == nil {
		s.inboxKeys = map[string]*string{}
	}
	p := s.inboxKeys[key]
	if p == nil {
		text := ""
		p = &text
		s.inboxKeys[key] = p
	}
	return p
}

// inboxShown picks the entries a filter shows.
func (s *Shell) inboxShown(items []inboxEntry) []inboxEntry {
	if s.inboxFilter == "" {
		return items
	}
	var out []inboxEntry
	for _, e := range items {
		if e.kind.group() == s.inboxFilter {
			out = append(out, e)
		}
	}
	return out
}

// selectedEntry is the entry the preview shows: the one chosen, else the
// first of those a filter shows.
func (s *Shell) selectedEntry(items []inboxEntry) (inboxEntry, bool) {
	shown := s.inboxShown(items)
	if len(shown) == 0 {
		return inboxEntry{}, false
	}
	for _, e := range shown {
		if e.key == s.inboxSel {
			return e, true
		}
	}
	return shown[0], true
}

// The sidebar count includes every category, even when the previous visit
// ended on a filter that no longer has any entries.
func (s *Shell) showWaiting() {
	s.page, s.inboxFilter = PageWaiting, ""
}

// Only the entry visible in the preview can be answered with ⌘↵.
func (s *Shell) inboxSlip() any {
	if e, ok := s.selectedEntry(s.inboxEntries()); ok {
		return e.slip
	}
	return nil
}

// waitingView is 看板's 待处理 view.
func (s *Shell) waitingView(c *ui.Context, pal *palette) {
	t := c.Theme()
	items := s.inboxEntries()
	pageHeader(c, pal, head{mark: func() { headIcon(c, icBoard) }, title: tx("看板"), actions: func() {
		s.boardTabs(c, pal)
		label := tx("通知历史")
		if s.alertHistory {
			label = tx("返回待处理")
		}
		if button(c, btnSecondary, label).Clicked() {
			s.alertHistory = !s.alertHistory
		}
	}})
	if s.alertHistory {
		alerts := s.remote.alerts
		if s.remote.activeID == "" {
			alerts = nil
			if s.App != nil {
				alerts = s.App.RecentAlerts()
			}
		}
		ui.Scroll(c).Grow(1).Children(func() {
			ui.Column(c).Gap(12).Padding(16).Children(func() {
				if len(alerts) == 0 {
					ui.Text(c, tx("还没有通知")).TextColor(t.TextMuted)
				}
				for _, item := range alerts {
					ui.Row(c).Gap(12).Children(func() {
						ui.Text(c, time.UnixMilli(item.At).Format("01-02 15:04")).FontSize(12).TextColor(t.TextMuted)
						ui.Text(c, tx(item.Message)).FontSize(14).Grow(1)
					})
				}
			})
		})
		return
	}
	if len(items) == 0 {
		ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			emptyState(c, icCheck, pal.done, tx("没有要你处理的事"), tx("审批、提问和失败的运行都会到这里。"), nil)
		})
		return
	}
	shown := s.inboxShown(items)
	sel, ok := s.selectedEntry(items)
	if !ok {
		// A filter with nothing under it: the list says so.
		ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			emptyState(c, icInbox, pal.subtle, tx("这一类里没有事"), tx("换一个筛选看看。"), func() {
				if button(c, btnSecondary, tx("看全部")).Clicked() {
					s.inboxFilter = ""
				}
			})
		})
		return
	}
	chosen := s.inboxPicked(shown)
	ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		ui.Column(c).Width(inboxListW).Shrink(0).BorderWidth(0, 0, 0, 1).BorderColor(pal.edge).Children(func() {
			s.inboxFilters(c, pal, items)
			ui.Scroll(c).Grow(1).Children(func() {
				ui.Column(c).Padding(4, 8, 12).Gap(2).Children(func() {
					for _, e := range shown {
						s.inboxRow(c, pal, e, s.inboxRowLit(e.key, sel.key, len(chosen) > 1))
					}
				})
			})
		})
		if !s.inboxBatchPane(c, pal, chosen) {
			s.inboxPreview(c, pal, sel)
		}
	})
}

// inboxFilters are the chips over the list: all, and the four words its
// rows' tags use.
func (s *Shell) inboxFilters(c *ui.Context, pal *palette, items []inboxEntry) {
	t := c.Theme()
	ui.Row(c).Padding(8, 8, 8).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
		for _, f := range []struct{ key, label string }{
			{"", tx("全部")}, {"approval", tx("审批")}, {"question", tx("提问")}, {"notice", tx("通知")}, {"fail", tx("失败")},
		} {
			label := f.label
			chip := chipButton(c, pal, "ib:"+f.key, label, s.inboxFilter == f.key)
			chip.Children(func() { ui.Text(c, label).FontSize(12).TextColor(t.TextMuted) })
			if chip.Clicked() {
				s.inboxFilter = f.key
				s.inboxSel = ""
			}
		}
	})
}

// inboxRow is one thing in the list: whose work it is, what kind, where it
// comes from, when, and what it is about.
func (s *Shell) inboxRow(c *ui.Context, pal *palette, e inboxEntry, sel bool) {
	t := c.Theme()
	r := ui.Row(c).Key("ib:"+e.key).Padding(8, 8).Gap(8).AlignItems(ui.Start).Radius(8).Cursor(ui.CursorPointer).Focusable().Label(e.title).Transition(fade)
	switch {
	case sel:
		r.Background(pal.selected)
	case r.Hovered():
		r.Background(pal.hover)
	}
	r.Children(func() {
		if e.face != nil {
			e.face(c, 20)
		}
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				markTag(c, pal, e.kind.tone(c, pal), e.kind.word())
				ui.Text(c, e.task).FontSize(11).TextColor(pal.subtle).SingleLine().Grow(1).MinWidth(0)
				if !e.at.IsZero() {
					ui.Text(c, when(e.at)).FontSize(10.5).FontFeatures("tnum").TextColor(pal.subtle).Shrink(0)
				}
			})
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				// A reminder is drawn as one: the clock is the window's, not a
				// picture in the words the plugin sent.
				if e.clock {
					ui.Icon(c, icClock).Size(13, 13).TextColor(pal.subtle).Shrink(0)
				}
				ui.Text(c, e.title).FontSize(13).FontWeight(550).SingleLine()
			})
			if e.sum != "" {
				ui.Text(c, e.sum).FontSize(11.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…")
			}
			// Two tasks of one workspace can be called the same thing; the
			// branch is what tells them apart, so the list keeps it whole
			// on a line of its own rather than cutting it off a meta line.
			if e.branch != "" {
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, icBranch).Size(11, 11).TextColor(pal.subtle).Shrink(0)
					ui.Text(c, e.branch).FontSize(10.5).TextColor(pal.subtle).SingleLine().Grow(1).MinWidth(0)
				})
			}
		})
	})
	if r.Clicked() && !s.inboxPickClick(e, r.ClickModifiers()) {
		s.inboxSel = e.key
	}
}

// inboxPreview is the chosen thing, whole, with its own buttons: answered
// or refused here, or opened as its task. Under it, a thing of a task has
// the task's latest lines as its board detail shows them, so the pane says
// what led up to the request rather than holding one card in an empty
// sheet.
func (s *Shell) inboxPreview(c *ui.Context, pal *palette, e inboxEntry) {
	t := c.Theme()
	ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
		ui.Column(c).Height(44).Shrink(0).Padding(0, 12, 0, 20).Justify(ui.Center).Gap(2).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				// The thing's own name leads the pane; the card under it says
				// what it wants without naming it a second time.
				ui.Text(c, e.title).FontSize(13).FontWeight(600).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				ui.Spacer(c)
				if e.open != nil {
					if smallButton(c, btnSecondary, tx("打开任务")).Clicked() {
						e.open()
					}
				}
			})
			// Where it comes from and what carries it get a line of their
			// own, so a narrow pane ellipsizes one quiet line rather than
			// cutting the title. A plugin's own request comes from the
			// plugin the line under it names already.
			// The executor and branch follow it on the same left edge, one
			// line read in one go: pushed to the right end on their own, a
			// lone 「· Index」 hung off the pane's edge.
			where := e.task
			if where == e.who {
				where = ""
			}
			if line := strings.TrimPrefix(where+e.labels, " · "); line != "" {
				ui.Text(c, line).FontSize(12).TextColor(t.TextMuted).SingleLine().Ellipsis("…").MinWidth(0).Tooltip(line)
			}
		})
		ui.Scroll(c).Grow(1).Children(func() {
			ui.Column(c).Padding(24, 32, 32).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Width(colW).MaxWidthPercent(100).Gap(12).Children(func() {
					// Whose work it is, what kind of thing it is, and when.
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						if e.face != nil {
							e.face(c, 24)
						}
						ui.Text(c, e.who).FontSize(13.5).FontWeight(600).SingleLine().Shrink(1).MinWidth(0)
						markTag(c, pal, e.kind.tone(c, pal), e.kind.word())
						ui.Spacer(c)
						if !e.at.IsZero() {
							ui.Text(c, when(e.at)).FontSize(11.5).FontFeatures("tnum").TextColor(pal.subtle)
						}
					})
					if e.body != nil {
						e.body(c, pal)
					}
					if e.reply != nil {
						e.reply(c, pal)
					}
					s.inboxContext(c, pal, e)
				})
			})
		})
	})
}

// inboxContext is the latest of the task a thing waits in: its last words
// and steps (previewLines), under a quiet head; the pane's own head names
// the task already.
func (s *Shell) inboxContext(c *ui.Context, pal *palette, e inboxEntry) {
	v := s.view(e.ws)
	if e.session == nil || v == nil {
		return
	}
	r := taskRow{v: v, tk: e.session, title: taskTitle(e.session)}
	lines := s.previewLines(r)
	if len(lines) == 0 {
		return
	}
	ui.Column(c).Key("ib-context:"+e.key).Gap(12).Padding(12, 0, 0).Margin(8, 0, 0).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
		ui.Text(c, tx("最近进展")).FontSize(12).FontWeight(600).TextColor(c.Theme().TextMuted)
		s.previewTranscript(c, pal, r, lines)
	})
}

// failBody is a failed run at large: what went wrong and how to get back to
// it; the line to tell it what to do next is drawn under it.
func (s *Shell) failBody(c *ui.Context, pal *palette, tk *taskView, key, why string) {
	t := c.Theme()
	cardBox(c, pal, cardPlain).Gap(8).Padding(16, 16).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			stateMark(c, pal, markFail)
			ui.Text(c, tk.meta.Title).FontSize(14).FontWeight(600).SingleLine().Grow(1).MinWidth(0)
		})
		ui.Text(c, clip(why, 800)).FontSize(13).TextColor(t.TextMuted).Selectable()
		if s.inboxSeen == nil {
			s.inboxSeen = map[string]bool{}
		}
		if smallButton(c, btnGhost, tx("知道了")).Clicked() {
			s.inboxSeen[key] = true
		}
	})
}

// opinionField is the line under a waiting item: what the user would rather
// say than click. Enter sends it to the task as a message of theirs, and the
// request stays where it is until it is answered.
func (s *Shell) opinionField(c *ui.Context, pal *palette, v *wsView, tk *taskView, key string) {
	draft := s.inboxText("opinion:" + key)
	in := fieldLook(c, pal, ui.TextInput(c, draft), btnM, fieldRest).Label(tx("一行意见")).
		Placeholder(opinionHint(key))
	if !in.Submitted() {
		return
	}
	text := strings.TrimSpace(*draft)
	if text == "" {
		return
	}
	*draft = ""
	s.send(v, tk, text)
}
