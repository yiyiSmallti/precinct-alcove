package shell

import (
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

// A visit changes the visible portion of a conversation only. The transcript,
// drafts, running work and the brain's session belong to the Bot across visits.
type botVisit struct {
	after     string // last known contact message at entry
	anchored  bool   // the corresponding snapshot has been received
	hidden    int    // Index entries are append-only in the window
	firstTurn int
	history   bool
	unread    int // unread at entry, while hidden
	earlier   int // additional Index history requested in this visit
}

func beginVisit(turns []*botTurn) botVisit {
	var v botVisit
	if len(turns) > 0 {
		v.firstTurn = turns[len(turns)-1].n + 1
	}
	return v
}

func (v botVisit) turns(ts []*botTurn) []*botTurn {
	if !v.history {
		for len(ts) > 0 && ts[0].n < v.firstTurn {
			ts = ts[1:]
		}
	}
	return ts
}

func (v *botVisit) visible(conv bots.Conversation) bots.Conversation {
	if v.after != "" {
		for i := len(conv.Messages) - 1; i >= 0; i-- {
			if conv.Messages[i].ID == v.after {
				v.anchored = true
				if !v.history {
					conv.Messages = conv.Messages[i+1:]
				}
				return conv
			}
		}
		// A stale cache can precede the first read. After observing the
		// boundary, losing it means the retention window rolled past it.
		if v.anchored {
			v.after = ""
		} else if !v.history {
			conv.Messages = nil
		}
	}
	return conv
}

// Index lays out all visible markdown. Bring older messages in a page
// at a time, except when finding a specific message in the full transcript.
func (v botVisit) indexStart(reader *chatReader) int {
	if v.history && !reader.finding && !reader.outline && !reader.reveal && reader.target == "" {
		return max(0, v.hidden-100-v.earlier)
	}
	return v.start()
}

func (v botVisit) start() int {
	if v.history {
		return 0
	}
	return v.hidden
}

// Keep this in the conversation column so it fits even with a narrow header.
func (v *botVisit) toggle(c *ui.Context, reader *chatReader, unread int) bool {
	if v.after == "" && v.hidden == 0 {
		return false
	}
	if reader.finding || reader.outline || reader.reveal {
		v.history = true
	}
	label := tx("查看历史消息")
	if v.history {
		label = tx("收起历史消息")
	}
	changed := false
	ui.Row(c).Key("history-toggle").Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Padding(4, 0).Children(func() {
		if smallButton(c, btnGhost, label).Tooltip(tx("只切换消息显示，Bot 会保留之前的上下文")).Clicked() {
			v.history = !v.history
			v.earlier = 0
			*reader = chatReader{}
			changed = true
		}
		if !v.history && unread > 0 {
			ui.Text(c, txn("%d 条未读", unread)).FontSize(12).TextColor(c.Theme().Accent)
		}
	})
	return changed
}

func (s *Shell) beginIndexVisit(plugin string) {
	ch := s.chat(plugin)
	ch.visit = beginVisit(s.bots.turns[bots.IndexID])
	ch.visit.hidden = len(ch.entries)
	ch.reader = chatReader{}
	ch.toLatest = true
	if s.App != nil {
		s.botChatState(botPage(s.App.Identity.ID, bots.IndexID)).resetPanels()
	}
}

func (ch *botChat) resetPanels() {
	ch.narrowPanel, ch.review, ch.detail = false, nil, nil
	ch.rail = "closed"
	ch.modelChip, ch.modelRail = false, false
}

func (s *Shell) openBotHistory(ct app.Contact) {
	s.openBot(ct)
	s.botChatState(botPage(ct.Home, ct.ID)).visit.history = true
}
