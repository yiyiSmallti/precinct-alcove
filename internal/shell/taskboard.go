package shell

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// The task page's 看板: every one of the user's tasks in the column of how
// it is going — 进行中, 等你确认, 已完成, 失败 — each card saying what it
// is, where it runs, who carries it out, what it changed and the pull
// request it opened, and opening the task on a click. Empty columns keep
// their head and a 0, so the four states read at a glance.

// boardCard is one task of the board.
type boardCard struct {
	ws, id         string
	title, wsName  string
	executor       string
	added, removed int
	prNum          int
	readOnly       bool
	mark           mark
	open           func()
}

// boardColumns are the board's columns in their order: what they are called
// and the mark that falls in each.
var boardColumns = []struct {
	key, title string
	m          mark
}{
	{"run", "进行中", markRun},
	{"wait", "等你确认", markWait},
	{"done", "已完成", markDone},
	{"fail", "失败", markFail},
}

// boardCol is the column a status falls in: at rest (stopped, and a task
// with nothing to say yet) settles with the finished ones.
func boardCol(m mark) int {
	switch m {
	case markWait:
		return 1
	case markDone, markRest:
		return 2
	case markFail:
		return 3
	}
	return 0
}

// boardCards is the user's own tasks as the board shows them, in the panel's
// order and under its filters, each with where it runs, who carries it out
// and what it changed.
func (s *Shell) boardCards() []boardCard {
	var out []boardCard
	for _, row := range s.panelBuiltin() {
		card := boardCard{
			ws: row.ws, id: row.id, title: row.title, wsName: row.wsName,
			executor: s.panelExecutorLabel(row.runtime),
			readOnly: row.readOnly,
			mark:     markRun, // a task with nothing to say yet is on its way
		}
		if v := s.views[row.ws]; v != nil {
			if tk := v.tasks[row.id]; tk != nil {
				card.executor = s.executorName(tk)
				ch := changesIn(tk.session.Entries)
				card.added, card.removed = ch.added, ch.removed
				card.prNum = s.prLink(v, tk)
				switch {
				case row.term && tk.term != nil:
					card.mark, _ = s.termStatus(v, tk)
				default:
					if st, ok := s.statusOf(v, tk); ok {
						card.mark = st.mark
					}
				}
			}
		}
		ws, id := row.ws, row.id
		card.open = func() {
			if v := s.view(ws); v != nil {
				s.openTask(v, id)
			}
		}
		out = append(out, card)
	}
	return out
}

// taskBoard is the board over the page: the four columns with their heads
// and the work in each.
func (s *Shell) taskBoard(c *ui.Context, pal *palette) {
	t := c.Theme()
	cards := s.boardCards()
	var cols [4][]boardCard
	for _, card := range cards {
		i := boardCol(card.mark)
		cols[i] = append(cols[i], card)
	}
	ui.Scroll(c).Grow(1).Children(func() {
		ui.Column(c).Padding(14, 20, 28).Children(func() {
			ui.Row(c).Gap(12).AlignItems(ui.Start).Children(func() {
				for i, col := range boardColumns {
					i, col := i, col
					items := cols[i]
					ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(8).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Padding(2, 2, 4).Children(func() {
							dot(c, markColor(c, pal, col.m))
							ui.Text(c, col.title).FontSize(12.5).FontWeight(600).Shrink(0)
							ui.Text(c, fmt.Sprint(len(items))).FontSize(12).TextColor(t.TextMuted).FontFeatures("tnum").Shrink(0)
						})
						if len(items) == 0 {
							ui.Text(c, "没有").FontSize(12).TextColor(pal.subtle).Padding(8, 6)
						}
						for _, card := range items {
							s.boardCard(c, pal, card)
						}
					})
				}
			})
		})
	})
}

// boardCard is one task on the board: what it is, where it runs and who
// carries it out, what it changed and the pull request it opened; a click
// opens the task.
func (s *Shell) boardCard(c *ui.Context, pal *palette, card boardCard) {
	t := c.Theme()
	box := cardBox(c, pal, cardClick).Key("bd:"+card.ws+"/"+card.id).Padding(9, 10).Gap(5).Label(card.title)
	box.Children(func() {
		ui.Text(c, card.title).FontSize(13).FontWeight(500).MaxLines(2).Ellipsis("…")
		meta := card.wsName
		if card.executor != "" {
			meta += " · " + card.executor
		}
		ui.Text(c, meta).FontSize(11.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…")
		ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			changeStat(c, pal, pal.content, card.added, card.removed)
			if card.prNum > 0 {
				tag(c, pal, fmt.Sprintf("#%d", card.prNum))
			}
			if card.readOnly {
				tag(c, pal, wordReadOnly)
			}
		})
	})
	if box.Clicked() {
		card.open()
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
