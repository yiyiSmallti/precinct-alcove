package shell

import (
	"fmt"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"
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

// waitingTotal counts what waits on the user, for the sidebar.
func (s *Shell) waitingTotal() int {
	n := len(s.waitingCards()) + len(s.taskAsks)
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
	pageColumn(c, pal, fmt.Sprintf("有 %d 件事等你处理", n), "任务要你确认或回答的事，以及助手和云端 bot 想在工作区里运行的任务。", func() {
		for _, w := range s.workspaces {
			v := s.views[w.ID]
			if v == nil {
				continue
			}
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
			for _, a := range v.approvals {
				if a.answered {
					continue
				}
				s.waitingContext(c, pal, v, a.req.SessionID, a.req.RequestID)
				s.approvalCard(c, pal, v, a)
			}
			for _, q := range v.questions {
				if q.answered {
					continue
				}
				s.waitingContext(c, pal, v, q.req.SessionID, q.req.RequestID)
				s.questionCard(c, pal, q)
			}
		}
		for i, ask := range s.taskAsks {
			s.askCard(c, pal, ask, fmt.Sprint("ask:", i, ask.plugin, ask.req.ID))
		}
		for _, wc := range s.waitingCards() {
			ui.Row(c).Key("ctx:"+wc.plugin+wc.item.ID).Gap(6).AlignItems(ui.Center).Padding(6, 0, 0).Children(func() {
				ui.Icon(c, icCloud).Size(13, 13).TextColor(t.TextMuted)
				ui.Text(c, "来自 "+displayName(wc.plugin)).FontSize(12).TextColor(t.TextMuted)
			})
			s.cardView(c, pal, wc.plugin, wc.item, "w:"+wc.plugin+wc.item.ID)
		}
	})
}

// waitingContext names the workspace, task, executor and worktree branch a
// request comes from, with a way to open the task.
func (s *Shell) waitingContext(c *ui.Context, pal *palette, v *wsView, sid, reqID string) {
	t := c.Theme()
	title := "当前任务"
	extra := ""
	tk := v.tasks[sid]
	if tk != nil {
		title = taskTitle(tk)
		extra = s.waitingLabels(v, sid)
	}
	ui.Row(c).Key(fmt.Sprint("ctx:", v.ws.ID, sid, reqID, len(title))).Gap(6).AlignItems(ui.Center).Padding(6, 0, 0).Children(func() {
		ui.Icon(c, icFolder).Size(13, 13).TextColor(t.TextMuted)
		ui.Text(c, v.ws.Name+" · "+title+extra).FontSize(12).TextColor(t.TextMuted).SingleLine().Grow(1).MinWidth(0)
		if tk != nil && flatButton(c, "打开任务").Clicked() {
			s.openTask(v, sid)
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
