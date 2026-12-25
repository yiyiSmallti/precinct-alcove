package shell

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// A receipt is scoped to a contact on this Mac. Leave conflicting
// receipts unlinked rather than guessing from a title or a timestamp.
func dispatchers(list []app.Contact) map[string]string {
	out := make(map[string]string)
	for _, ct := range list {
		page := botPage(ct.Home, ct.ID)
		for _, run := range ct.DispatchRuns {
			sid := app.TaskSessionID(dailySource, run)
			if prev, ok := out[sid]; ok && prev != page {
				out[sid] = ""
			} else {
				out[sid] = page
			}
		}
	}
	return out
}

func (s *Shell) localReceipt(ct app.Contact, m bots.Message) bool {
	if s.App == nil || s.isRemote() || ct.Home != s.App.Identity.ID || m.From != "bot" {
		return false
	}
	run, ok := strings.CutPrefix(m.ID, "task-started-")
	if !ok || run == "" {
		return false
	}
	page, known := s.bots.dispatchers[app.TaskSessionID(dailySource, run)]
	return page == botPage(ct.Home, ct.ID) || !known && ct.ID == bots.IndexID
}

func (s *Shell) dispatchSession(plugin, sid string) (*wsView, *taskView) {
	if s.isRemote() {
		return nil, nil
	}
	var v *wsView
	for _, other := range s.views {
		if t := other.tasks[sid]; t != nil && t.meta.Source == plugin {
			if v != nil || other.ws.OwnerName() != workspace.Personal {
				return nil, nil
			}
			v = other
		}
	}
	if v == nil {
		return nil, nil
	}
	return v, v.tasks[sid]
}

// The assistant's receipts live in the plugin inbox. A personal Bot
// receipt wins over a mirror of the same run in the inbox.
func (s *Shell) dispatchPage(sid string) string {
	if page, ok := s.bots.dispatchers[sid]; ok {
		return page
	}
	if ch := s.chats[dailySource]; ch != nil && s.App != nil {
		if run, ok := strings.CutPrefix(sid, app.TaskSessionID(dailySource, "")); ok && run != "" {
			if e := ch.byID["task-started-"+run]; e != nil && e.item != nil && e.item.Kind != "card" {
				return botPage(s.App.Identity.ID, bots.IndexID)
			}
		}
	}
	return ""
}

func (s *Shell) dispatchContact(t *taskView) (app.Contact, bool) {
	if t != nil && t.meta.Source == dailySource {
		if page := s.dispatchPage(t.meta.ID); page != "" {
			if _, match := s.dispatchSession(dailySource, t.meta.ID); match == t {
				return s.contact(page)
			}
		}
	}
	return app.Contact{}, false
}

func (s *Shell) dispatchSource(v *wsView, t *taskView) string {
	if ct, ok := s.dispatchContact(t); ok {
		return ct.Name
	}
	return s.sourceLabel(v.ws, t.meta.Source)
}

func (s *Shell) dispatchBy(t *taskView) string {
	if ct, ok := s.dispatchContact(t); ok {
		return fmt.Sprintf(tx("%s 派发"), ct.Name)
	}
	return ""
}

// Unlike the active tab, a Bot must never inherit an unowned request.
type botRequest struct {
	v    *wsView
	task *taskView // nil while the window has not loaded the session's task
	sid  string    // the task's id, or the session's that asks
	ask  any
	// panel is a plugin's task of the bot's that waits on a decision
	// (panelBot), v nil; ask is then its 待处理 key, the same every frame.
	panel *app.PanelTask
}

// requestsFor is the approvals and questions waiting on the user of the
// bot's work (ownerOf): the tasks it dispatched, and the executors its
// cards started, with their subagents'; and the plugins' tasks run by it
// that wait on a decision (panelBot).
func (s *Shell) requestsFor(ct app.Contact) []botRequest {
	if s.isRemote() {
		return nil
	}
	var out []botRequest
	page := botPage(ct.Home, ct.ID)
	for _, v := range s.views {
		add := func(sid string, ask any) {
			t, _, _ := v.owner(sid)
			if t != nil {
				sid = t.meta.ID
			}
			if o, mine := s.sessionOwner(v, sid, t); mine && botPage(o.ct.Home, o.ct.ID) == page {
				out = append(out, botRequest{v: v, task: t, sid: sid, ask: ask})
			}
		}
		for _, a := range v.approvals {
			if !a.answered {
				add(a.req.SessionID, a)
			}
		}
		for _, q := range v.questions {
			if !q.answered {
				add(q.req.SessionID, q)
			}
		}
	}
	waiting := s.waitingPanel()
	for i := range waiting {
		t := &waiting[i]
		if o, mine := s.panelBot(t); mine && botPage(o.ct.Home, o.ct.ID) == page {
			out = append(out, botRequest{sid: t.ID, ask: s.panelEntry(t).key, panel: t})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].sid < out[j].sid })
	return out
}

// requestTitle names what a request is for on the bot's page: the card its
// executor carries out, else the task.
func (s *Shell) requestTitle(r botRequest) string {
	if r.panel != nil {
		return r.panel.Title
	}
	if it, ok := s.handCard(r.v.ws.ID, r.sid); ok && it.Title != "" {
		return it.Title
	}
	if r.task == nil {
		return tx("当前任务")
	}
	return taskTitle(r.task)
}

// requestWho is who carries out the task a request comes from.
func (s *Shell) requestWho(r botRequest) string {
	if r.panel != nil {
		if o, ok := s.panelBot(r.panel); ok {
			return o.ct.Name
		}
		return s.pluginTitle(r.panel.Plugin)
	}
	if r.task == nil {
		return s.runtimeTitleOf(r.v, r.sid)
	}
	return s.taskWho(r.task)
}

type botJob struct {
	series *dispatchGroup
	v      *wsView
	task   *taskView
	state  mark
	word   string
}

type botWorkView struct {
	jobs     []botJob
	cards    []app.BoardItem
	requests []botRequest
}

func (w botWorkView) active() bool {
	if len(w.requests) > 0 {
		return true
	}
	for _, j := range w.jobs {
		if j.state == markRun || j.state == markWait {
			return true
		}
	}
	for _, it := range w.cards {
		if !board.Terminal(it.State) && (it.ParentID != "" || it.Origin == "index" || strings.HasPrefix(it.Origin, "bot:")) {
			return true
		}
	}
	return false
}

func (s *Shell) cardRoute(it app.BoardItem) string {
	var from string
	switch {
	case it.Origin == "index":
		from = s.agentName()
	case strings.HasPrefix(it.Origin, "bot:"):
		id := strings.TrimPrefix(it.Origin, "bot:")
		from = tx("其他 Bot")
		if s.App != nil {
			if ct, ok := s.contact(botPage(s.App.Identity.ID, id)); ok {
				from = ct.Name
			}
		}
	default:
		return ""
	}
	to := it.AssigneeName
	if ct, ok := s.boardContact(it); ok {
		to = ct.Name
	}
	if to == "" {
		to = it.Assignee
	}
	return from + " → " + to
}

func (s *Shell) collaboration(ct app.Contact) botWorkView {
	w := botWorkView{requests: s.requestsFor(ct)}
	groups := dispatchGroups{}
	page := botPage(ct.Home, ct.ID)
	for i := len(ct.DispatchRuns) - 1; i >= 0; i-- {
		sid := app.TaskSessionID(dailySource, ct.DispatchRuns[i])
		if s.dispatchPage(sid) != page {
			continue
		}
		v, t := s.dispatchSession(dailySource, sid)
		if t == nil {
			continue
		}
		m, word := s.sessionMark(v, t, t.isTerminal() && t.term != nil)
		if word == "" {
			word = tx("已派发")
		}
		groups.add(v.ws.ID, t, m, word)
		w.jobs = append(w.jobs, botJob{v: v, task: t, state: m, word: word})
	}
	series := groups.resolve()
	visible := w.jobs[:0]
	for _, j := range w.jobs {
		j.series = series[j.task]
		if j.series.visible(j.task) {
			visible = append(visible, j)
		}
	}
	w.jobs = visible
	local := s.App != nil && !s.isRemote() && ct.Home == s.App.Identity.ID
	w.cards = handoffCards(s.boardItems(), ct, local)
	return w
}

func (s *Shell) botAttention(c *ui.Context, pal *palette, ch *botChat, w botWorkView) {
	if ch.review != nil || len(w.requests) == 0 {
		return
	}
	r := w.requests[0]
	word := tx(wordWaits)
	if len(w.requests) > 1 {
		word += txn(" · 共 %d 项", len(w.requests))
	}
	waitCard(c, pal, "dispatch-wait").Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				ui.Text(c, s.requestWho(r)+" · "+word).FontWeight(600).FontSize(13).SingleLine().Ellipsis("…")
				ui.Text(c, s.requestTitle(r)).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…")
			})
			if smallButton(c, btnSecondary, tx("查看请求")).Clicked() {
				ch.review = r.ask
			}
		})
	})
}

// Retain the exact request across frames, never its position in a queue.
func (s *Shell) botReview(c *ui.Context, pal *palette, ch *botChat, w botWorkView) bool {
	if ch.review == nil {
		return false
	}
	for _, r := range w.requests {
		if ch.review != r.ask {
			continue
		}
		ui.Row(c).Padding(12, 24).Gap(8).AlignItems(ui.Center).Children(func() {
			if smallButton(c, btnGhost, tx("返回对话")).Clicked() {
				ch.review = nil
			}
			ui.Text(c, s.requestWho(r)+" · "+s.requestTitle(r)).FontWeight(600).FontSize(13).SingleLine().Ellipsis("…").MinWidth(0).Grow(1)
		})
		ui.Scroll(c).Key("dispatch-review").Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(8, 24, 20).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Width(colW).MaxWidthPercent(100).Children(func() {
					switch a := r.ask.(type) {
					case *approval:
						s.approvalCard(c, pal, r.v, a, nil)
					case *question:
						s.questionCard(c, pal, r.v, a, nil)
					default:
						if r.panel != nil {
							s.waitingPanelRow(c, pal, r.panel, true)
							// The bot takes the answer as words to it: the
							// message box under this is its conversation's.
							if r.panel.State == "waiting" {
								ui.Text(c, fmt.Sprintf(tx("在下面的输入框回复%s，它接着做"), s.requestWho(r))).FontSize(12).TextColor(pal.subtle).Padding(0, 12)
							}
						}
					}
				})
			})
		})
		return true
	}
	ch.review = nil
	return false
}

func (s *Shell) botPanel(c *ui.Context, pal *palette, ct app.Contact, ch *botChat, w botWorkView, rail string) {
	switch rail {
	case "settings":
		s.botRail(c, pal, ct, ch)
		return
	case "detail":
		s.flowDetailPane(c, pal, ct, ch)
		return
	}
	ui.Scroll(c).Key("bot-progress:" + ct.ID).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Padding(16).Gap(12).Children(func() {
			if len(w.cards)+len(w.jobs) == 0 {
				heading(c, tx("协作进度"), headingCard)
				ui.Text(c, tx("还没有交出去的任务")).FontSize(12).TextColor(pal.subtle)
				return
			}
			for _, history := range []bool{false, true} {
				if history {
					s.botOutputsPanel(c, pal, ch)
				}
				count := 0
				section := func() {
					if count == 0 {
						title := tx("手上的任务")
						if history {
							title = tx("最近记录")
						}
						heading(c, title, headingCard)
					}
					count++
				}
				for _, j := range w.jobs {
					if history != (j.state != markRun && j.state != markWait) {
						continue
					}
					if history && count >= 6 {
						break
					}
					section()
					cardBox(c, pal, cardPlain).Key("job:" + j.task.meta.ID).Padding(12).Gap(8).Children(func() {
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							stateMark(c, pal, j.state)
							ui.Text(c, tx(j.word)).FontSize(12).FontWeight(600).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							s.executionMenu(c, pal, j.v, j.task, j.series)
							if smallButton(c, btnSecondary, tx("详情")).Clicked() {
								s.openTask(j.v, j.task.meta.ID)
							}
						})
						ui.Text(c, taskTitle(j.task)).FontSize(13).FontWeight(600).MaxLines(2).Ellipsis("…")
						ui.Text(c, ct.Name+" → "+s.taskWho(j.task)).FontSize(12).MaxLines(2).Ellipsis("…")
						detail := j.v.ws.Name
						if !j.task.meta.UpdatedAt.IsZero() {
							detail += " · " + when(j.task.meta.UpdatedAt)
						}
						ui.Text(c, detail).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…")
						for _, r := range w.requests {
							if r.task == j.task && ch.review != r.ask {
								if smallButton(c, btnSecondary, tx("处理请求")).AlignSelf(ui.Start).Clicked() {
									ch.review = r.ask
									if s.sheetW(c) < sidePanelW+460 {
										ch.rail = "closed"
									}
								}
								break
							}
						}
					})
				}
				for _, it := range w.cards {
					if history != board.Terminal(it.State) {
						continue
					}
					if history && count >= 6 {
						break
					}
					section()
					s.handoffRow(c, pal, ct, ch, it)
				}
			}
		})
	})
}

func (s *Shell) handoffRow(c *ui.Context, pal *palette, ct app.Contact, ch *botChat, it app.BoardItem) {
	cardBox(c, pal, cardPlain).Key("handoff:" + it.ID).Padding(12).Gap(8).Children(func() {
		if route := s.cardRoute(it); route != "" {
			ui.Text(c, route).FontWeight(600).FontSize(12).MaxLines(2).Ellipsis("…")
		}
		if it.ParentID != "" {
			for _, p := range s.bots.board {
				if p.ID == it.ParentID && !p.ReadOnly && p.Plugin == "" {
					ui.Text(c, tx("上级任务 · ")+p.Title).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…").Tooltip(p.Title)
					break
				}
			}
		}
		target, ok := s.boardContact(it)
		if !ok {
			target = ct
		}
		s.railCardRow(c, pal, target, it)
		var note string
		switch {
		case it.Pending:
			note = tx("待送达 · 等待设备上线")
		case it.State == board.Proposed:
			note = tx("等待你确认派发")
		case it.Question != "" && !board.Terminal(it.State):
			note = it.Question
		case it.Deliverable != nil:
			note = it.Deliverable.Summary
		case len(it.Runs) > 0:
			note = it.Runs[len(it.Runs)-1].Result
		}
		if note != "" {
			ui.Text(c, note).FontSize(12).TextColor(pal.subtle).MaxLines(3).Ellipsis("…").Tooltip(note)
		}
		s.cardResultsBlock(c, pal, &it)
		if ok && it.State == board.Proposed && !it.Pending && s.App != nil && !s.isRemote() && it.Home == s.App.Identity.ID && it.Project == nil {
			s.proposalActions(c, pal, ch, it, target)
		} else if ok && (target.ID != ct.ID || target.Home != ct.Home) {
			if smallButton(c, btnGhost, fmt.Sprintf(tx("查看 %s 对话"), target.Name)).AlignSelf(ui.Start).Clicked() {
				s.openBot(target)
			}
		}
	})
}

// Start at the Bot's own cards. Keep downstream transfers with their
// parent, even on the original dispatcher's page. A child must name
// both the parent card and its recipient as the next sender.
func handoffCards(items []app.BoardItem, ct app.Contact, local bool) []app.BoardItem {
	var roots []app.BoardItem
	children := make(map[string][]app.BoardItem)
	for _, it := range items {
		if it.ReadOnly || isOrchCard(it) || it.Plugin != "" || it.ID == "" {
			continue
		}
		incoming := it.Assignee == ct.ID && (it.Home == ct.Home || it.Home == "")
		outgoing := local && (it.Origin == "bot:"+ct.ID || ct.ID == bots.IndexID && it.Origin == "index")
		if incoming || outgoing {
			roots = append(roots, it)
		}
		if local && it.ParentID != "" && it.Home == ct.Home && it.Project == nil {
			children[it.ParentID] = append(children[it.ParentID], it)
		}
	}
	sort.SliceStable(roots, func(i, j int) bool {
		if roots[i].Depth != roots[j].Depth {
			return roots[i].Depth < roots[j].Depth
		}
		return roots[i].UpdatedAt.After(roots[j].UpdatedAt)
	})
	seen := make(map[string]bool)
	var out []app.BoardItem
	var visit func(app.BoardItem, int)
	visit = func(it app.BoardItem, depth int) {
		if seen[it.ID] {
			return
		}
		seen[it.ID] = true
		out = append(out, it)
		if depth >= board.MaxDepth || it.Home != ct.Home || it.Project != nil {
			return
		}
		for _, child := range children[it.ID] {
			if child.Origin == "bot:"+it.Assignee {
				visit(child, depth+1)
			}
		}
	}
	for _, it := range roots {
		visit(it, 1)
	}
	return out
}

func (s *Shell) proposalActions(c *ui.Context, pal *palette, ch *botChat, it app.BoardItem, to app.Contact) {
	key := "proposal:" + it.ID + "/" + to.ID
	if ch.busy[key] {
		ui.Text(c, tx("正在派发…")).FontSize(12).TextColor(pal.subtle)
		return
	}
	if ch.proposal != key {
		if smallButton(c, btnSecondary, tx("查看提议")).AlignSelf(ui.Start).Clicked() {
			ch.proposal = key
		}
		return
	}
	if len([]rune(it.Title)) > 10 {
		ui.Text(c, it.Title).FontSize(13).FontWeight(600)
	}
	if it.Body != "" {
		ui.Text(c, it.Body).FontSize(12).LineHeight(1.5).Selectable()
	}
	if ws := s.find(it.WorkspaceID); ws != nil {
		railRow(c, pal, tx("项目"), s.wsName(*ws))
	}
	ui.Text(c, tx("交给 ")+to.Name+" · "+deviceTitle(to.HomeName)).FontSize(12).TextColor(pal.subtle)
	ui.Row(c).Gap(8).Children(func() {
		if smallButton(c, btnSecondary, tx("确认派发")).Clicked() {
			ch.busy[key] = true
			ch.proposal = ""
			go func() {
				_, err := s.App.CardAction(context.Background(), mesh.CardUpdateRequest{ID: it.ID, Action: "dispatch", Assignee: to.ID})
				s.post(func() {
					delete(ch.busy, key)
					if err != nil {
						s.notice = tx("派发失败 · ") + describe(err)
					}
					s.loadContacts()
				})
			}()
		}
		if smallButton(c, btnGhost, tx("收起")).Clicked() {
			ch.proposal = ""
		}
	})
}

// deleteCard takes a card off the board for good, after 确认删除: the
// device that keeps it cancels it first when it is still under way. Its row
// going is the answer; a card whose executors have not stopped stays, and
// the notice says why.
func (s *Shell) deleteCard(id string) {
	go func() {
		_, err := s.App.CardAction(context.Background(), mesh.CardUpdateRequest{ID: id, Action: "delete"})
		s.post(func() {
			if err != nil {
				s.notice = tx("没删掉 · ") + describe(err)
				return
			}
			if s.taskSel == "b:"+id {
				s.taskSel = ""
			}
			s.loadContacts()
		})
	}()
}
