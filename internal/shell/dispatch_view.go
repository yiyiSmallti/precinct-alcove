package shell

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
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

func dispatchTicket(t *taskView) string {
	if t != nil && t.session != nil && len(t.session.Entries) > 0 {
		if d, ok := dispatchFor(t, t.session.Entries[0]); ok {
			return d.Ticket
		}
	}
	return ""
}

// The panel identifies a ticket. The task session identifies an attempt.
// Preserve all attempts and only merge within one plugin and workspace.
func joinDispatches(rows []taskRow) []taskRow {
	type identity struct{ source, ws, ticket string }
	groups := map[identity][]int{}
	for i, r := range rows {
		if ticket := dispatchTicket(r.tk); ticket != "" && r.ws != "" {
			key := identity{r.tk.meta.Source, r.ws, ticket}
			groups[key] = append(groups[key], i)
		}
	}
	if len(groups) == 0 {
		return rows
	}
	hidden := map[int]bool{}
	for i, r := range rows {
		p := r.panel
		if p == nil || r.tk != nil || r.bot != nil {
			continue
		}
		matches := groups[identity{p.Plugin, p.WorkspaceID, p.ID}]
		if len(matches) == 0 {
			continue
		}
		best := matches[0]
		for _, j := range matches[1:] {
			a, b := rows[j], rows[best]
			if a.tk.session.Running() && b.tk.session.Running() {
				continue
			}
			if a.tk.session.Running() || !b.tk.session.Running() && a.updated.After(b.updated) {
				best = j
			}
		}
		rows[best].panel = p
		hidden[i] = true
		for _, j := range matches {
			if j == best || rows[j].tk.session.Running() || rows[j].mark == markWait || rows[j].mark == markRun || rows[j].tk.session.AgentsRunning() > 0 {
				continue
			}
			rows[best].history = append(rows[best].history, rows[j])
			hidden[j] = true
		}
	}
	out := rows[:0]
	for i, r := range rows {
		if !hidden[i] {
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
			state := "已派发 · 暂无关联任务"
			if !at.IsZero() {
				state += " · " + when(at)
			}
			ui.Text(c, state).FontSize(12).TextColor(pal.subtle)
			if smallButton(c, btnSecondary, "查看看板").Clicked() {
				s.page = PageTasks
			}
		})
		return true
	}
	m, word := s.sessionMark(v, tk, tk.isTerminal() && tk.term != nil)
	if word == "" {
		word = "已派发"
	}
	cardBox(c, pal, cardPlain).Padding(12, 16).Gap(8).Children(func() {
		ui.Text(c, taskTitle(tk)).FontWeight(600).MaxLines(2).Ellipsis("…")
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			statusTag(c, pal, m, word)
			ui.Text(c, s.taskWho(tk)+" · "+v.ws.Name).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			if smallButton(c, btnSecondary, "打开任务").Clicked() {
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
			ui.Text(c, "最后更新 "+when(tk.meta.UpdatedAt)).FontSize(12).TextColor(pal.subtle)
		}
	})
	return true
}
