package shell

import (
	"fmt"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

// PageWaiting gathers everything waiting on the user: approvals and
// questions from every workspace's tasks, and plugin cards that still offer
// actions (the cloud bot asking to run a task on this computer).
const PageWaiting = "waiting"

type waitingCard struct {
	plugin string
	item   *inboxItem
}

// waitingCards lists the plugin inbox cards that still have buttons.
func (s *Shell) waitingCards() []waitingCard {
	var out []waitingCard
	names := make([]string, 0, len(s.chats))
	for name := range s.chats {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		for _, e := range s.chats[name].entries {
			if e.item != nil && e.item.Kind == "card" && e.item.Card != nil && len(e.item.Card.Actions) > 0 {
				out = append(out, waitingCard{name, e.item})
			}
		}
	}
	return out
}

// waitingPanel lists the panel's tasks that wait on a click of the user's:
// to start (待确认) or a decision (a question, ADR 0016), with buttons.
func (s *Shell) waitingPanel() []app.PanelTask {
	if s.App == nil {
		return nil
	}
	list := s.App.PanelTasks
	if s.panelTasks != nil {
		list = s.panelTasks
	}
	var out []app.PanelTask
	for _, t := range list() {
		if !t.Offline && len(t.Actions) > 0 && (t.State == "waiting" || t.State == "awaiting_start") {
			out = append(out, t)
		}
	}
	return out
}

// PanelTasksChanged tells the user (a system notification while the window
// is not in front) of a panel task that newly waits on them. App calls it
// wherever the panel changed, some of them on the UI thread with s.mu
// held: the work is a goroutine's, which takes s.mu itself.
func (s *Shell) PanelTasksChanged() { go s.notePanelTasks() }

func (s *Shell) notePanelTasks() {
	s.mu.Lock()
	if s.panelSeen == nil {
		s.panelSeen = map[string]bool{}
	}
	type note struct{ title, what, body string }
	var fresh []note
	now := map[string]bool{}
	for _, t := range s.waitingPanel() {
		key := t.Plugin + "\x00" + t.ID + "\x00" + t.State + "\x00" + t.Actions[0].ID
		now[key] = true
		if !s.panelSeen[key] {
			what := "等你确认开工"
			if t.State == "waiting" {
				what = "等你做个决定"
			}
			// The title is read under s.mu: plugins and the SOUL change under it.
			fresh = append(fresh, note{s.pluginTitle(t.Plugin), what, plainText(t.Title, 200)})
		}
	}
	s.panelSeen = now
	notify, active := s.Notify, s.Active
	s.mu.Unlock()
	if notify == nil || active != nil && active() {
		return
	}
	for _, n := range fresh {
		// A click opens 等你处理, where its buttons are (OpenInbox).
		go notify(waitingNote, n.title, n.what, n.body)
	}
}

// waitingNote is the "plugin" of the notifications that open 等你处理.
const waitingNote = "alcove:waiting"

// waitingTotal counts what waits on the user, for the sidebar.
func (s *Shell) waitingTotal() int {
	n := len(s.waitingCards()) + len(s.taskAsks) + len(s.bots.drafts) + len(s.waitingPanel())
	for _, v := range s.views {
		for _, a := range v.approvals {
			if !a.answered {
				n++
			}
		}
		for _, q := range v.questions {
			if !q.answered {
				n++
			}
		}
		for _, tk := range v.tasks {
			if tk.term != nil && tk.term.needsTerminal {
				n++
			}
		}
	}
	return n
}

func (s *Shell) waitingView(c *ui.Context, pal *palette) {
	t := c.Theme()
	topBar(c, pal, func() {
		ui.Icon(c, icInbox).Size(15, 15).TextColor(t.TextMuted)
		ui.Text(c, "等你处理").FontSize(14).Bold().Grow(1)
	})
	n := s.waitingTotal()
	if n == 0 {
		ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			emptyState(c, icCheck, pal.done, "没有要你处理的事", "任务需要确认、提问，或助手和云端 bot 想在工作区里运行任务时，会出现在这里。", nil)
		})
		return
	}
	// One group per kind of thing to do, the most pressing first: what a
	// running task is stopped on, then what the assistant and plugins ask.
	var approvals, questions, terms int
	for _, v := range s.views {
		for _, a := range v.approvals {
			if !a.answered {
				approvals++
			}
		}
		for _, q := range v.questions {
			if !q.answered {
				questions++
			}
		}
		for _, tk := range v.tasks {
			if tk.term != nil && tk.term.needsTerminal {
				terms++
			}
		}
	}
	cards := s.waitingCards()
	panel := s.waitingPanel()
	asks := len(s.taskAsks) + len(cards) + len(s.bots.drafts)
	var parts []string
	for _, p := range []struct {
		n    int
		word string
	}{{approvals, "个要确认"}, {questions, "个要回答"}, {len(panel), "个要你定"}, {terms, "个要去终端"}, {asks, "个请求"}} {
		if p.n > 0 {
			parts = append(parts, fmt.Sprint(p.n, " ", p.word))
		}
	}
	pageColumn(c, pal, fmt.Sprintf("有 %d 件事等你处理", n), strings.Join(parts, " · ")+"。处理完的会从这里消失，任务接着做。", func() {
		if approvals > 0 {
			waitingHead(c, pal, "approvals", "需要你确认", "任务要做的操作超出了它的权限", approvals)
			s.eachWorkspace(func(v *wsView) {
				for _, a := range v.approvals {
					if a.answered {
						continue
					}
					s.waitingContext(c, pal, v, a.req.SessionID, a.req.RequestID)
					s.approvalCard(c, pal, v, a)
				}
			})
		}
		if questions > 0 {
			waitingHead(c, pal, "questions", "需要你回答", "任务问你一个问题才能往下做", questions)
			s.eachWorkspace(func(v *wsView) {
				for _, q := range v.questions {
					if q.answered {
						continue
					}
					s.waitingContext(c, pal, v, q.req.SessionID, q.req.RequestID)
					s.questionCard(c, pal, v, q)
				}
			})
		}
		if len(panel) > 0 {
			waitingHead(c, pal, "panel", "需要你定", "插件的任务等你确认开工，或等你在几个选项里挑一个", len(panel))
			cardBox(c, pal, cardPlain).Clip().Key("panel-wait").Children(func() {
				for i := range panel {
					s.waitingPanelRow(c, pal, &panel[i], i == len(panel)-1)
				}
			})
		}
		if terms > 0 {
			waitingHead(c, pal, "terms", "需要你去终端", "终端会话里有一步要你亲手操作", terms)
			s.eachWorkspace(func(v *wsView) {
				for _, tk := range ordered(v) {
					if tk.term == nil || !tk.term.needsTerminal {
						continue
					}
					s.waitingContext(c, pal, v, tk.meta.ID, "term")
					why := "需要在终端里操作"
					if tk.term.why != "" {
						why += "：" + clip(tk.term.why, 200)
					}
					noteBar(c, pal, icTerminal, why, "去终端", func() {
						s.openTask(v, tk.meta.ID)
						s.setTermView(v, tk, viewTerminal)
					})
				}
			})
		}
		if asks > 0 {
			waitingHead(c, pal, "asks", "助手和插件的请求", "想在你的工作区里开任务、加一个新 bot，或者等你点一下按钮", asks)
			// Bots Loom made, waiting to be added.
			for _, pg := range s.bots.drafts {
				s.draftPage(c, pal, pg)
			}
			for i, ask := range s.taskAsks {
				s.askCard(c, pal, ask, fmt.Sprint("ask:", i, ask.plugin, ask.req.ID))
			}
			for _, wc := range cards {
				ui.Row(c).Key("ctx:"+wc.plugin+wc.item.ID).Gap(6).AlignItems(ui.Center).Padding(6, 0, 0).Children(func() {
					ui.Icon(c, icCloud).Size(13, 13).TextColor(t.TextMuted)
					ui.Text(c, "来自 "+s.pluginTitle(wc.plugin)).FontSize(12).TextColor(t.TextMuted)
				})
				s.cardView(c, pal, wc.plugin, wc.item, "w:"+wc.plugin+wc.item.ID)
			}
		}
	})
}

// eachWorkspace runs fn on each workspace's view, in the sidebar's order.
func (s *Shell) eachWorkspace(fn func(v *wsView)) {
	for _, w := range s.workspaces {
		if v := s.views[w.ID]; v != nil {
			fn(v)
		}
	}
}

// waitingHead opens a group of the 等你处理 page: its title and count, and
// a line on what the group's items are.
func waitingHead(c *ui.Context, pal *palette, key, title, about string, n int) {
	t := c.Theme()
	ui.Row(c).Key("head:"+key).Gap(8).AlignItems(ui.Center).Padding(12, 2, 0).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Padding(0, 0, 8).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, title).FontSize(14).FontWeight(600)
				countTag(c, pal.waiting, n)
			})
			ui.Text(c, about).FontSize(12).TextColor(t.TextMuted)
		})
	})
}

// waitingContext names the workspace, task, executor and worktree branch a
// request comes from, with a way to open the task. A request a subagent
// makes names the task it was given, after the task that started it.
func (s *Shell) waitingContext(c *ui.Context, pal *palette, v *wsView, sid, reqID string) {
	t := c.Theme()
	title := "当前任务"
	extra := ""
	tk, agent, ok := v.owner(sid)
	if ok {
		title = taskTitle(tk)
		if agent != nil {
			title += " · 子代理 " + agentTask(*agent)
		}
		extra = s.waitingLabels(v, tk.meta.ID)
	}
	ui.Row(c).Key(fmt.Sprint("ctx:", v.ws.ID, sid, reqID, len(title))).Gap(6).AlignItems(ui.Center).Padding(6, 0, 0).Children(func() {
		ui.Icon(c, icFolder).Size(13, 13).TextColor(t.TextMuted)
		ui.Text(c, v.ws.Name+" · "+title+extra).FontSize(12).TextColor(t.TextMuted).SingleLine().Grow(1).MinWidth(0)
		if tk != nil && smallButton(c, btnGhost, "打开任务").Clicked() {
			s.openTask(v, tk.meta.ID)
		}
	})
}

// waitingLabels adds the task's executor (provider title) and its worktree
// branch to a request's context line.
func (s *Shell) waitingLabels(v *wsView, sid string) string {
	var parts []string
	for _, meta := range s.index[v.ws.ID] {
		if meta.ID != sid {
			continue
		}
		if rt := s.runtimeTitle(meta.RuntimeKind()); rt != "" {
			parts = append(parts, rt)
		}
		if meta.Worktree != nil && meta.Worktree.Branch != "" {
			parts = append(parts, meta.Worktree.Branch)
		}
		break
	}
	if len(parts) == 0 {
		return ""
	}
	return " · " + strings.Join(parts, " · ")
}

// waitingPanelRow is a panel task on 等你处理: where it comes from, what it
// asks (a decision's question is in its detail, shown, not folded), and its
// buttons.
func (s *Shell) waitingPanelRow(c *ui.Context, pal *palette, task *app.PanelTask, last bool) {
	th := c.Theme()
	row := ui.Column(c).Key("wp:"+task.Plugin+task.ID).Padding(12, 14).Gap(8)
	if !last {
		row.BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
	}
	row.Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icCloud).Size(12, 12).TextColor(th.TextMuted)
			src := "来自 " + s.pluginTitle(task.Plugin)
			if v := s.views[task.WorkspaceID]; v != nil {
				src += " · " + v.ws.Name
			}
			ui.Text(c, src).FontSize(11.5).TextColor(th.TextMuted).Grow(1).SingleLine()
			what := "等你确认开工"
			if task.State == "waiting" {
				what = "等你做个决定"
			}
			statusTag(c, pal, markWait, what)
		})
		ui.Text(c, task.Title).FontSize(13.5).FontWeight(600)
		if task.State == "waiting" && task.Detail != "" {
			ui.Text(c, clip(task.Detail, 600)).FontSize(12.5).TextColor(th.Text).Selectable()
		}
		// What became of a click: sent and waiting for the plugin, or not.
		switch {
		case task.EditRefused != "":
			ui.Text(c, "没被采纳："+task.EditRefused).FontSize(12).TextColor(th.Danger)
		case task.EditTimedOut:
			ui.Text(c, "插件还没确认这个选择，过一会儿再看看").FontSize(12).TextColor(th.Danger)
		case task.PendingEdit:
			ui.Text(c, "已提交，等插件处理").FontSize(12).TextColor(pal.waiting)
		}
		ui.Row(c).Gap(6).Children(func() {
			for _, a := range task.Actions {
				style := a.Style
				if style == "" {
					style = "default"
				}
				if b := cardButton(c, style, a.Label, !task.PendingEdit); b.Clicked() && !task.PendingEdit {
					s.PanelActionClick(task.Plugin, task.ID, a.ID)
				}
			}
		})
	})
}
