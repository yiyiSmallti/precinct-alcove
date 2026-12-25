package shell

import (
	"fmt"
	"log"
	"maps"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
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

func (s *Shell) panelTaskList() []app.PanelTask {
	var list []app.PanelTask
	if s.panelTasks != nil {
		list = s.panelTasks()
	} else if s.App != nil {
		list = s.App.PanelTasks()
	}
	out := list[:0]
	for _, t := range list {
		// A decision gate of a card run is the card's own Question; its
		// compatibility row stays for old runs, which have no card.
		if t.Plugin == app.OrchestrationPlugin && strings.HasPrefix(t.ID, "gate_") && s.App != nil && t.ParentID != "" {
			if _, err := s.App.Board.Get(t.ParentID); err == nil {
				continue
			}
		}
		out = append(out, panelTaskForDisplay(t))
	}
	return out
}

// waitingPanel lists the panel's tasks that wait on a click of the user's:
// to start (待确认) or a decision (a question, ADR 0016), with buttons.
func (s *Shell) waitingPanel() []app.PanelTask {
	var out []app.PanelTask
	for _, t := range s.panelTaskList() {
		if taskWaitsForChoice(&t) {
			out = append(out, t)
		}
	}
	return out
}

func taskWaitsForChoice(t *app.PanelTask) bool {
	// While the main bot reads a plan for 开工 (主 Bot 代审), it waits on the
	// bot, not on the user: it comes back here only if the bot does not start it.
	return !t.Offline && !t.Restored && !t.BotReviewing && len(t.Actions) > 0 && (t.State == "waiting" || t.State == "awaiting_start")
}

// PanelTasksChanged tells the user (a system notification while the window
// is not in front) of a panel task that newly waits on them. App calls it
// wherever the panel changed, some of them on the UI thread with s.mu
// held: the work is a goroutine's, which takes s.mu itself.
func (s *Shell) PanelTasksChanged() { go s.notePanelTasks() }

func (s *Shell) notePanelTasks() {
	s.mu.Lock()
	at := time.Now()
	if s.panelSeen == nil {
		s.panelSeen = s.loadPanelSeen(at)
	}
	type note struct{ title, what, body, key string }
	var fresh []note
	list := s.panelTaskList()
	// The rows as they stand: live ones speak for themselves; a restored or
	// offline one keeps what it was last told until its plugin is back.
	live, present := map[string]bool{}, map[string]bool{}
	for _, t := range list {
		row := t.Plugin + "\x00" + t.ID
		present[row] = true
		if !t.Restored && !t.Offline {
			live[row] = true
		}
	}
	now := map[string]time.Time{}
	for _, t := range list {
		if !taskWaitsForChoice(&t) {
			continue
		}
		key := t.Plugin + "\x00" + t.ID + "\x00" + t.State + "\x00" + t.Actions[0].ID
		_, told := s.panelSeen[key]
		now[key] = at
		if !told && s.App != nil {
			// A card and the Ticket it works ask the same thing.
			if issue, ask := s.App.PanelIssue(t.Plugin, t.PanelTask); issue != "" {
				if told = s.App.IssueHeard(sidecar.IssueRef{ID: issue, Step: ask}); !told {
					s.App.IssueTold(issue, ask)
				}
			}
		}
		if !told {
			what := tx("等你确认开工")
			if t.State == "waiting" {
				what = tx("等你做个决定")
			}
			// The title is read under s.mu: plugins and the SOUL change under
			// it. A workspace card's row is the bot's that took the card.
			// So is a plugin's task the bot runs (panelBot): the bot and the
			// task's own title, then what it waits on.
			e := s.panelEntry(&t)
			title, body := s.pluginTitle(t.Plugin), plainText(t.Title, 200)
			if o, ok := s.entryOwner(e); ok && o.ofBot() {
				title = o.ct.Name + " · " + clipRunes(plainText(t.Title, 200), 40)
				if d := plainText(t.Detail, 200); d != "" {
					body = d
				}
			}
			fresh = append(fresh, note{title, what, body, e.key})
		}
	}
	// A told row that is gone for now (its plugin restarting, Alcove just
	// started) or restored or offline is not told again when it comes back
	// the same; one whose live row moved on (answered, running) is forgotten,
	// so the next question tells again.
	for key, last := range s.panelSeen {
		if _, ok := now[key]; ok {
			continue
		}
		row := panelSeenRow(key)
		switch {
		case live[row]:
		case present[row]:
			now[key] = at
		case at.Sub(last) < panelSeenGrace:
			now[key] = last
		}
	}
	save := !sameKeys(s.panelSeen, now)
	s.panelSeen = now
	var keys []string
	if save {
		keys = slices.Sorted(maps.Keys(now))
		s.panelSeenGen++
		s.saves.pending.Add(1)
	}
	gen := s.panelSeenGen
	s.syncDockBadge(false)
	d := s.desktopDelivery()
	var reqs []DesktopNotification
	for _, n := range fresh {
		// Select this request, even if another request is more recent.
		req := DesktopNotification{Group: waitingNote, Title: n.title, Subtitle: n.what, Body: n.body, OnClick: func() { s.post(func() { s.openPending(n.key) }) }}
		if s.takeNotice(d, notifCategoryWaiting, noticeSource{pending: n.key}, &req) {
			reqs = append(reqs, req)
		}
	}
	s.mu.Unlock()
	if save {
		s.savePanelSeen(gen, keys)
	}
	for _, req := range reqs {
		d.dispatch(req)
	}
}

// panelSeenGrace is how long a told row may be gone and still not be told
// again when it comes back the same: long enough for Alcove or a plugin to
// start and push it again.
const panelSeenGrace = 10 * time.Minute

// panelSeenRow is the plugin and task id a told key is of.
func panelSeenRow(key string) string {
	plugin, rest, _ := strings.Cut(key, "\x00")
	id, _, _ := strings.Cut(rest, "\x00")
	return plugin + "\x00" + id
}

func sameKeys(a, b map[string]time.Time) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if _, ok := b[k]; !ok {
			return false
		}
	}
	return true
}

func (s *Shell) panelSeenPath() string {
	if s.App == nil || s.App.Layout.Root == "" {
		return ""
	}
	return filepath.Join(s.App.Layout.Root, "panel-seen.json")
}

// loadPanelSeen is what was told before Alcove last quit, as if just seen:
// a restart does not tell the same rows again.
func (s *Shell) loadPanelSeen(at time.Time) map[string]time.Time {
	seen := map[string]time.Time{}
	var keys []string
	if name := s.panelSeenPath(); name != "" {
		if err := fsutil.ReadJSON(name, &keys); err != nil {
			log.Printf("read %s: %v", name, err)
		}
	}
	for _, k := range keys {
		seen[k] = at
	}
	return seen
}

// savePanelSeen writes what was told, unless a later notePanelTasks wrote
// already: they run on goroutines of their own.
func (s *Shell) savePanelSeen(gen int, keys []string) {
	defer s.saves.pending.Done()
	s.panelSeenSave.Lock()
	defer s.panelSeenSave.Unlock()
	name := s.panelSeenPath()
	if name == "" || gen <= s.panelSeenWrote {
		return
	}
	if keys == nil {
		keys = []string{}
	}
	if err := fsutil.WriteJSON(name, keys, 0o600); err != nil {
		log.Printf("write %s: %v", name, err)
		return
	}
	s.panelSeenWrote = gen
}

// waitingNote is the "plugin" of the notifications that open 等你处理.
const waitingNote = "alcove:waiting"

// waitSum is what 待处理 holds, as every surface that speaks of it reads
// it: 看板's badge in the sidebar, the board's 待处理 N, its switch's dot, the
// home page's line, a task's overview, the palette, the dock's count and the
// alerts count all of it (every entry of 待处理, waitingWhere), in one colour
// (status.go's 待处理). Index's line counts only her share (indexWaiting):
// what a bot owns shows on that bot's row, so hers may be the smaller number.
type waitSum struct {
	n      int
	failed bool       // all of it is runs that failed: a line can say why
	first  inboxEntry // the most pressing, for a line that opens it
}

// waitingSummary is what waits on the user, in one workspace or, for "",
// everywhere.
func (s *Shell) waitingSummary(ws string) waitSum {
	return s.waitingWhere(func(e inboxEntry) bool { return ws == "" || e.ws == ws })
}

// taskWaiting is the share of 待处理 one task carries: its requests and its
// subagents', its failed run, its plan.
func (s *Shell) taskWaiting(tk *taskView) waitSum {
	return s.waitingWhere(func(e inboxEntry) bool { return e.session == tk })
}

// waitingWhere is the one count of 待处理: of its entries, the ones in keeps.
func (s *Shell) waitingWhere(in func(inboxEntry) bool) waitSum {
	var w waitSum
	fails := 0
	for _, e := range s.inboxEntries() {
		if !in(e) {
			continue
		}
		if w.n == 0 {
			w.first = e
		}
		w.n++
		if e.kind == kindFail {
			fails++
		}
	}
	w.failed = w.n > 0 && fails == w.n
	return w
}

// tone is the count's colour: the waiting amber, whatever it holds.
func (w waitSum) tone(c *ui.Context, pal *palette) ui.Color { return markColor(c, pal, markWait) }

// eachWorkspace runs fn on each workspace's view, in the sidebar's order.
func (s *Shell) eachWorkspace(fn func(v *wsView)) {
	for _, w := range s.workspaces {
		if v := s.views[w.ID]; v != nil {
			fn(v)
		}
	}
}

// waitingContext names the workspace, task, executor and worktree branch a
// request comes from, with a way to open the task. A request a subagent
// makes names the task it was given, after the task that started it.
func (s *Shell) waitingContext(c *ui.Context, pal *palette, v *wsView, sid, reqID string) {
	t := c.Theme()
	title := tx("当前任务")
	extra := ""
	tk, agent, ok := v.owner(sid)
	if ok {
		title = taskTitle(tk)
		if o, owned := s.ownerOf(v, tk); owned && o.ofBot() {
			title = ownerTitle(o, tk, 60)
		}
		if agent != nil {
			title += tx(" · 子代理 ") + agentTask(*agent)
		}
		extra = s.waitingLabels(v, tk.meta.ID)
	}
	ui.Row(c).Key(fmt.Sprint("ctx:", v.ws.ID, sid, reqID, len(title))).Gap(4).AlignItems(ui.Center).Padding(4, 0, 0).Children(func() {
		ui.Icon(c, s.wsIcon(v.ws)).Size(13, 13).TextColor(t.TextMuted)
		ui.Text(c, s.wsName(v.ws)+" · "+title+extra).FontSize(12).TextColor(t.TextMuted).SingleLine().Grow(1).MinWidth(0)
		if tk != nil && smallButton(c, btnGhost, tx("打开任务")).Clicked() {
			s.openTask(v, tk.meta.ID)
		}
	})
}

// waitingLabels adds the task's executor (provider title) and its branch to
// a request's context line, for the preview where there is room for both.
func (s *Shell) waitingLabels(v *wsView, sid string) string {
	var parts []string
	if rt := s.runtimeTitleOf(v, sid); rt != "" {
		parts = append(parts, rt)
	}
	if br := s.waitingBranch(v, sid); br != "" {
		parts = append(parts, br)
	}
	if len(parts) == 0 {
		return ""
	}
	return " · " + strings.Join(parts, " · ")
}

// waitingBranch is the branch a waiting task works on, "" when it has none.
// Two tasks of one workspace can carry the same title, and the branch is
// what tells them apart in the list.
func (s *Shell) waitingBranch(v *wsView, sid string) string {
	for _, meta := range s.index[v.ws.ID] {
		if meta.ID != sid {
			continue
		}
		if meta.Worktree != nil {
			return meta.Worktree.Branch
		}
		break
	}
	return ""
}

// runtimeTitleOf names the runtime a task runs on, "" when unknown.
func (s *Shell) runtimeTitleOf(v *wsView, sid string) string {
	for _, meta := range s.index[v.ws.ID] {
		if meta.ID == sid {
			return s.runtimeTitle(meta.RuntimeKind())
		}
	}
	return ""
}

// waitingPanelRow is a panel task on 等你处理: where it comes from, what it
// asks (a decision's question is in its detail, shown, not folded), and its
// buttons.
func (s *Shell) waitingPanelRow(c *ui.Context, pal *palette, task *app.PanelTask, last bool) {
	th := c.Theme()
	row := ui.Column(c).Key("wp:"+task.Plugin+task.ID).Padding(12, 12).Gap(8)
	if !last {
		row.BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
	}
	row.Children(func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icPuzzle).Size(12, 12).TextColor(th.TextMuted)
			src := tx("来自 ") + s.pluginTitle(task.Plugin)
			if o, ok := s.panelBot(task); ok {
				src = tx("来自 ") + o.ct.Name
			}
			if v := s.views[task.WorkspaceID]; v != nil {
				src += " · " + v.ws.Name
			}
			ui.Text(c, src).FontSize(11.5).TextColor(th.TextMuted).Grow(1).SingleLine()
			what := tx("等你确认开工")
			if task.State == "waiting" {
				what = tx("等你做个决定")
			}
			statusTag(c, pal, markWait, what)
		})
		ui.Text(c, task.Title).FontSize(13.5).FontWeight(600)
		if ask := panelAsks(task); task.State == "waiting" && ask != "" {
			ui.Text(c, clip(ask, 600)).FontSize(12.5).TextColor(th.Text).Selectable()
		}
		s.panelChoices(c, pal, task)
	})
}

// panelAsks is what a panel task waiting on a decision asks. A run that
// waits on the person says why in its summary (an organisation Issue whose
// bot's card holds a question), while the task's detail is still its plan;
// a gate's question is in the detail (ADR 0016).
func panelAsks(task *app.PanelTask) string {
	if task.State == "waiting" {
		if n := len(task.Attempts); n > 0 && task.Attempts[n-1].EndedAt == "" && strings.TrimSpace(task.Attempts[n-1].Summary) != "" {
			return task.Attempts[n-1].Summary
		}
	}
	return task.Detail
}

// Daily's assignment id, not the ticket id, identifies the actual task.
// A retry may have continued the previous assignment's session.
func (s *Shell) panelWorkSession(task *app.PanelTask) string {
	if task.WorkspaceID == "" || task.Plugin == "" || len(task.Attempts) == 0 {
		return ""
	}
	want := task.Attempts[len(task.Attempts)-1].ID
	for i := len(task.Attempts) - 1; i >= 0 && want != ""; i-- {
		attempt := task.Attempts[i]
		if attempt.ID != want {
			continue
		}
		id := app.TaskSessionID(task.Plugin, attempt.ID)
		v := s.views[task.WorkspaceID]
		if (v != nil && v.tasks[id] != nil) || s.indexed(task.WorkspaceID, id) {
			return id
		}
		want = attempt.RetryOf
	}
	return ""
}

// The inbox and the board preview offer the same pending decision.
func (s *Shell) panelChoices(c *ui.Context, pal *palette, task *app.PanelTask) {
	th := c.Theme()
	switch {
	case task.EditRefused != "":
		ui.Text(c, tx("没被采纳：")+task.EditRefused).FontSize(12).TextColor(th.Danger)
	case task.EditTimedOut:
		ui.Text(c, tx("插件还没确认这个选择，过一会儿再看看")).FontSize(12).TextColor(th.Danger)
	case task.PendingEdit:
		ui.Text(c, tx("已提交，等插件处理")).FontSize(12).TextColor(pal.waiting)
	}
	ui.Row(c).Gap(4).Wrap().Children(func() {
		if id := s.panelWorkSession(task); id != "" && smallButton(c, btnSecondary, tx("打开任务")).Clicked() {
			s.openTaskSessionLocked(id)
		}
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
}

// waitingState is what 待处理 keeps on Shell.
type waitingState struct {
	// inboxFilter is the chip chosen over the list ("" is 全部), inboxSel
	// the entry the preview shows.
	inboxFilter string
	inboxSel    string
	// inboxSeen are the failed runs the user has put away, by key.
	inboxSeen map[string]bool
	// inboxKeys are the lines typed on the page, by entry key.
	inboxKeys map[string]*string
	// inboxSince is when each entry first showed up: a plugin's request
	// carries no time of its own, and the row still says how long it has
	// waited rather than leaving the column empty.
	inboxSince map[string]time.Time
	// panelSeen are the panel tasks already waiting on the user, as last
	// told (PanelTasksChanged), with when each was last in the panel: only
	// new ones notify. panel-seen.json keeps them across a restart.
	panelSeen map[string]time.Time
	// panelSeenGen counts the changes to panelSeen; panelSeenWrote is the
	// last written, under panelSeenSave.
	panelSeenGen   int
	panelSeenWrote int
	panelSeenSave  sync.Mutex
	// panelTasks stands in for App.PanelTasks in screen tests, where no
	// plugin runs to push them.
	panelTasks func() []app.PanelTask
}
