package shell

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

// isOrchCard reports whether it is a card of Alcove orchestration, which is
// nobody's bot work: contacts, busy counts and hand-off lists leave it out.
func isOrchCard(it app.BoardItem) bool { return app.IsOrchestrationCard(it.Card) }

// Whose work a session is. A bot that takes a card starts executors for it
// (the card's hand, board.Hand.Executors); a bot can also dispatch a task
// to one of the user's workspaces (dispatchContact). What such a session
// asks of the user belongs to that bot and its card: it shows under the
// bot's row and makes the card read 等你, and its notifications name the
// bot and the card's own title rather than the executor's step. Index's
// row keeps only what no bot owns.

// workOwner is the bot a session works for, and the card it carries out.
type workOwner struct {
	ct    app.Contact
	known bool           // ct is among the contacts, not a stand-in named from the card
	card  *app.BoardItem // nil for a task the bot dispatched
}

// ofBot reports whether the work is a bot's other than Index's: hers stays
// on her own row.
func (o workOwner) ofBot() bool { return o.ct.ID != "" && o.ct.ID != bots.IndexID }

// handCard is the bot's card whose hand runs session sid of workspace ws
// ("" for any: an alert names only its session).
func (s *Shell) handCard(ws, sid string) (*app.BoardItem, bool) {
	if sid == "" {
		return nil, false
	}
	for i := range s.bots.board {
		it := &s.bots.board[i]
		if it.Plugin != "" {
			continue
		}
		if slices.ContainsFunc(cardSessions(it), func(e board.HandExec) bool { return e.SessionID == sid && (ws == "" || e.WorkspaceID == ws) }) {
			return it, true
		}
	}
	return nil, false
}

// cardSessions are the sessions a card's executors ran in, its hand closed
// or open (BoardItem.Sessions); from a device that does not list them, its
// open hand's.
func cardSessions(it *app.BoardItem) []board.HandExec {
	if len(it.Sessions) > 0 || it.Hand == nil {
		return it.Sessions
	}
	return it.Hand.Executors
}

// cardOwner is the bot that took a card, named from the card when it is
// not among the contacts (the organisation's coding bot).
func (s *Shell) cardOwner(it *app.BoardItem) workOwner {
	card := *it
	ct, known := s.boardContact(card)
	if !known {
		ct = app.Contact{ID: card.Assignee, Home: card.Home, Name: card.AssigneeName}
	}
	if ct.Name == "" {
		ct.Name = card.Assignee
	}
	return workOwner{ct: ct, known: known, card: &card}
}

// ownerOf is whose work a task is: the bot whose card's hand runs it, else
// the bot that dispatched it.
func (s *Shell) ownerOf(v *wsView, tk *taskView) (workOwner, bool) {
	if v == nil || tk == nil {
		return workOwner{}, false
	}
	if it, ok := s.handCard(v.ws.ID, tk.meta.ID); ok {
		return s.cardOwner(it), true
	}
	if ct, ok := s.dispatchContact(tk); ok {
		return workOwner{ct: ct, known: true}, true
	}
	return workOwner{}, false
}

// sessionOwner is whose work session sid of v is, its task tk or nil when
// the window has not loaded it: a request of such a session still belongs
// to the card whose hand runs it.
func (s *Shell) sessionOwner(v *wsView, sid string, tk *taskView) (workOwner, bool) {
	if tk != nil {
		return s.ownerOf(v, tk)
	}
	if v == nil {
		return workOwner{}, false
	}
	if it, ok := s.handCard(v.ws.ID, sid); ok {
		return s.cardOwner(it), true
	}
	return workOwner{}, false
}

// viewOf is the workspace view holding tk.
func (s *Shell) viewOf(tk *taskView) *wsView {
	for _, v := range s.views {
		if v.tasks[tk.meta.ID] == tk {
			return v
		}
	}
	return nil
}

// panelBot is the bot a plugin's panel task is for: the daily plugin
// publishes an org Issue's plan approval with executor bot:<id>, a decision
// of that bot's work. The bot is a contact of the panel's device, this
// computer (plugins push the panel here); without one the task stays the
// plugin's.
func (s *Shell) panelBot(p *app.PanelTask) (workOwner, bool) {
	id, ok := strings.CutPrefix(p.Executor, "bot:")
	if !ok || id == "" || s.App == nil || s.App.Identity == nil {
		return workOwner{}, false
	}
	ct, ok := s.contact(botPage(s.App.Identity.ID, id))
	return workOwner{ct: ct, known: true}, ok
}

// entryOwner is whose work a thing of 待处理 is: its task's owner, for a
// workspace card's row of the panel the bot that took the card, and for a
// plugin's task run by a bot (panelBot) that bot.
func (s *Shell) entryOwner(e inboxEntry) (workOwner, bool) {
	if e.session != nil {
		v := s.views[e.ws]
		if v == nil || v.tasks[e.session.meta.ID] != e.session {
			v = s.viewOf(e.session)
		}
		return s.ownerOf(v, e.session)
	}
	switch slip := e.slip.(type) {
	case *approval:
		return s.sessionOwner(s.views[e.ws], slip.req.SessionID, nil)
	case *question:
		return s.sessionOwner(s.views[e.ws], slip.req.SessionID, nil)
	}
	if p := e.panel; p != nil && p.Plugin == app.BoardPlugin {
		for i := range s.bots.board {
			if it := &s.bots.board[i]; it.Plugin == "" && it.ID == p.ID {
				return s.cardOwner(it), true
			}
		}
	} else if p != nil {
		return s.panelBot(p)
	}
	return workOwner{}, false
}

// ownedBy names a thing of 待处理 after the bot it is for: the bot's name
// and picture, the card's own title where the task's was, and the bot where
// its labels named the executor (门户首页嵌入… · 阿桂); the branch stays.
func (s *Shell) ownedBy(e *inboxEntry, o workOwner) {
	e.owner = &o
	if !o.ofBot() {
		return
	}
	e.who = o.ct.Name
	if f := s.ownerFace(o); f != nil {
		e.face = f
	}
	if e.labels != "" {
		e.labels = " · " + o.ct.Name
		if e.branch != "" {
			e.labels += " · " + e.branch
		}
	}
	switch {
	case o.card != nil && o.card.Title != "" && o.card.Title != e.title:
		e.task = o.card.Title
	case o.card != nil, e.panel != nil:
		e.task = o.ct.Name
	}
}

// ownerFace is the picture of the bot whose work it is, nil for a bot not
// among the contacts.
func (s *Shell) ownerFace(o workOwner) func(*ui.Context, float32) {
	if !o.known {
		return nil
	}
	ct := o.ct
	return func(c *ui.Context, size float32) { s.botFace(c, ct, size) }
}

// ownerMark is, at the end of a sidebar row, the bot whose work the task
// is: its picture, else its name; the bot and its card on hover.
func (s *Shell) ownerMark(c *ui.Context, pal *palette, o workOwner, tk *taskView) {
	tip := ownerTitle(o, tk, 40)
	if f := s.ownerFace(o); f != nil {
		ui.Box(c).Shrink(0).Label(o.ct.Name).Tooltip(tip).Children(func() { f(c, 14) })
		return
	}
	ui.Text(c, o.ct.Name).FontSize(11.5).TextColor(pal.subtle).SingleLine().MaxWidth(64).Ellipsis("…").Shrink(0).Tooltip(tip)
}

// handSessions is, by workspace and session, the bot's card whose hand
// runs each session, for the cards the board lists (a title of their own):
// the board shows such a card as one row with its executors under it.
func (s *Shell) handSessions() map[[2]string]*app.BoardItem {
	var out map[[2]string]*app.BoardItem
	for i := range s.bots.board {
		it := &s.bots.board[i]
		if it.Plugin != "" || it.Title == "" {
			continue
		}
		for _, e := range cardSessions(it) {
			if out == nil {
				out = map[[2]string]*app.BoardItem{}
			}
			out[[2]string{e.WorkspaceID, e.SessionID}] = it
		}
	}
	return out
}

// ownerTitle is how a notification names a task a bot owns: the bot and
// its card's title (阿桂 · 门户首页嵌入辅导员工作台…), or the task's own title
// for one the bot dispatched.
func ownerTitle(o workOwner, tk *taskView, n int) string {
	title := ""
	switch {
	case o.card != nil:
		title = o.card.Title
	case tk != nil:
		title = taskTitle(tk)
	}
	if title == "" {
		return o.ct.Name
	}
	return o.ct.Name + " · " + clipRunes(title, n)
}

// boardAlertCard is the bot's card a board alert is about (alertTransition
// files them under the board's plugin and the card's id).
func (s *Shell) boardAlertCard(sid string) (workOwner, bool) {
	if sid == "" {
		return workOwner{}, false
	}
	for i := range s.bots.board {
		if it := &s.bots.board[i]; it.Plugin == "" && app.TaskSessionID(app.BoardPlugin, it.ID) == sid {
			return s.cardOwner(it), true
		}
	}
	return workOwner{}, false
}

// execWaits is how many things an executor of a card, session sid of v,
// waits on the user for: its approvals and questions and its subagents',
// the requests of its ACP agent, and else a plan to confirm or a step in
// the terminal. tk is its task, nil while the window has not loaded it.
func (s *Shell) execWaits(v *wsView, sid string, tk *taskView) int {
	mine := func(id string) bool { return id == sid || tk != nil && v.owns(tk, id) }
	n := 0
	for _, a := range v.approvals {
		if !a.answered && mine(a.req.SessionID) {
			n++
		}
	}
	for _, q := range v.questions {
		if !q.answered && mine(q.req.SessionID) {
			n++
		}
	}
	if tk == nil {
		return n
	}
	if tk.term != nil && tk.term.acp != nil {
		n += len(tk.term.acp.asks)
	}
	if n == 0 && (tk.term != nil && tk.term.needsTerminal || tk.term == nil && tk.remoteWait != "" || s.planPending(v, tk)) {
		n++
	}
	return n
}

// cardWaits counts, by card id, what the executors of each bot's card wait
// on the user for.
func (s *Shell) cardWaits() map[string]int {
	var out map[string]int
	for _, it := range s.bots.board {
		if isOrchCard(it) || it.Plugin != "" || board.Terminal(it.State) {
			continue
		}
		for _, e := range cardSessions(&it) {
			v := s.views[e.WorkspaceID]
			if v == nil {
				continue
			}
			if n := s.execWaits(v, e.SessionID, v.tasks[e.SessionID]); n > 0 {
				if out == nil {
					out = map[string]int{}
				}
				out[it.ID] += n
			}
		}
	}
	return out
}

// boardItems is the board as the window shows it: a card whose executors
// wait on the user reads 等你 while they do. The bot's engine owns the
// card's state and writes over any change to it, so the window only shows
// it; the card's record keeps the engine's state.
func (s *Shell) boardItems() []app.BoardItem {
	waits := s.cardWaits()
	if len(waits) == 0 {
		return s.bots.board
	}
	out := slices.Clone(s.bots.board)
	for i := range out {
		if it := &out[i]; waits[it.ID] > 0 && it.Plugin == "" && it.State != board.Waiting {
			it.State, it.Column = board.Waiting, board.Column(board.Waiting)
		}
	}
	return out
}

// botWaitCount is a bot's badge: each request of its work waiting on the
// user (a plugin's decision of its work among them), and each of its cards
// that waits on them for anything else (a question of the card's own, a
// plan or a terminal step of its executors).
func (s *Shell) botWaitCount(waiting []app.BoardItem, reqs []botRequest) int {
	asked := map[string]bool{}
	for _, r := range reqs {
		if r.v == nil {
			continue
		}
		if it, ok := s.handCard(r.v.ws.ID, r.sid); ok {
			asked[it.ID] = true
		}
	}
	n := len(reqs)
	for _, it := range waiting {
		if !asked[it.ID] {
			n++
		}
	}
	return n
}

// indexOwnTask reports whether tk is Index's own work: one she dispatched
// through her assistant plugin, or one her card or automation started. The
// user's own conversation on the built-in executor and another bot's task
// are not hers, whatever runtime they run on.
func (s *Shell) indexOwnTask(v *wsView, tk *taskView) bool {
	if tk == nil {
		return false
	}
	if o, ok := s.ownerOf(v, tk); ok {
		return o.ct.ID == bots.IndexID
	}
	switch tk.meta.Source {
	case dailySource, "bot:" + bots.IndexID:
		return true
	}
	if strings.HasPrefix(tk.meta.Source, "hand:") && strings.HasSuffix(tk.meta.Source, ":"+bots.IndexID) {
		return true
	}
	return strings.HasPrefix(tk.meta.ID, app.TaskSessionID(dailySource, ""))
}

// indexWaiting is Index's share of 待处理: what needs the user that Index
// herself dispatched or handles. A user's own conversation is not hers to
// claim (it stays on 看板's full 待处理), and unowned plugin cards stay where
// they were.
func (s *Shell) indexWaiting() waitSum {
	return s.waitingWhere(func(e inboxEntry) bool {
		if e.owner != nil {
			return e.owner.ct.ID == bots.IndexID
		}
		if e.session != nil {
			v := s.viewOf(e.session)
			if v == nil {
				v = s.views[e.ws]
			}
			return s.indexOwnTask(v, e.session)
		}
		return true
	})
}
