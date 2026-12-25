package shell

import (
	"context"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

// A project group's cards are listed in its conversation, one line each,
// among the messages by when they were made: who has it, what it is, how it
// is going and its latest word. A click opens the card as the task page
// does. Any message can be made into a card by the owner: a small form
// under it, prefilled with the message, and once made the message says
// which card it became, so it cannot be made twice.

// roomCardForm is the small form that makes a message into a card.
type roomCardForm struct {
	title, body, done string
	assignee          string
	busy              bool
	err               string
}

// roomPostKeys names a room's messages by when and by whom they were said:
// the oldest ones leave a long room, so a message's index is not its own.
func roomPostKeys(posts []bots.Post) []string {
	keys, seen := make([]string, len(posts)), map[string]int{}
	for i, p := range posts {
		k := strconv.FormatInt(p.At.UnixNano(), 36) + "|" + p.Sender
		if n := seen[k]; n > 0 {
			keys[i] = k + "|" + strconv.Itoa(n)
		} else {
			keys[i] = k
		}
		seen[k]++
	}
	return keys
}

// roomMade is the card each message became, by message key. What this
// window made it knows; the rest it finds again by the card's UserWords,
// which are the message as it was: a card is of the last such message said
// before it, and of one message only.
func (s *Shell) roomMade(room bots.Room, ch *roomChat, keys []string) map[string]string {
	made, claimed := map[string]string{}, map[string]bool{}
	for k, id := range ch.made {
		made[k], claimed[id] = id, true
	}
	for i := range s.bots.board {
		it := &s.bots.board[i]
		if it.Origin != "me" || it.UserWords == "" || claimed[it.ID] || it.Room != room.ID && it.Room != "" {
			continue
		}
		for j := len(room.Posts) - 1; j >= 0; j-- {
			if p := &room.Posts[j]; p.Text == it.UserWords && !p.Failed && made[keys[j]] == "" && !p.At.After(it.CreatedAt) {
				made[keys[j]] = it.ID
				break
			}
		}
	}
	return made
}

// roomCardRow is one card of the group in its conversation: one line, who
// has it, its title, its state and its latest word, changing in place as
// the card does. A click opens it as the task page's row does.
func (s *Shell) roomCardRow(c *ui.Context, pal *palette, room bots.Room, it app.BoardItem) {
	s.roomCardRowAt(c, pal, room, &it)
}

func (s *Shell) roomCardRowAt(c *ui.Context, pal *palette, room bots.Room, it *app.BoardItem) {
	t := c.Theme()
	m, word := itemMark(*it)
	if it.QueueLabel != "" {
		word = queueText(it.QueueLabel)
	}
	who := s.roomMemberName(room, *it)
	member := bots.Member{ID: it.Assignee, Name: who}
	row := ui.Row(c).Key("room-card:"+it.ID).Gap(8).AlignItems(ui.Center).Padding(8, 12).Radius(radL).
		Border(1, pal.edge).Background(pal.card).Cursor(ui.CursorPointer).Focusable().Label(tx("卡片：") + it.Title).Transition(fade)
	if row.Hovered() {
		row.Border(1, t.Border)
	}
	if m == markRun && flowUnderWay(it, stageOf(&botFlow{card: it})) {
		beam(c, pal, row, radL, pal.running)
	}
	row.Children(func() {
		ui.Row(c).Size(28, 28).Shrink(0).Children(func() { s.roomMemberFace(c, pal, member, 28) }).Label(who).Tooltip(who)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, it.Title).FontSize(13).FontWeight(600).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(it.Title)
				statusTag(c, pal, m, word)
			})
			if note := roomCardNote(*it); note != "" {
				ui.Text(c, note).FontSize(12).TextColor(t.TextMuted).MaxLines(2).Ellipsis("…").Tooltip(note)
			}
		})
	})
	if row.Clicked() {
		s.openRoomCard(it.ID)
	}
}

// roomCardRef is the line under a message saying which card it became; a
// click opens the card.
func (s *Shell) roomCardRef(c *ui.Context, pal *palette, cardID string) {
	it, ok := s.roomCardByID(cardID)
	if !ok { // made a moment ago, or removed since
		botHint(c, tx("已变成卡片"))
		return
	}
	if smallButton(c, btnGhost, tx("已变成卡片")+tx("：")+clipRunes(it.Title, 30)).Key("room-made:" + cardID).
		Label(tx("已变成卡片") + tx("：") + it.Title).Clicked() {
		s.openRoomCard(it.ID)
	}
}

// roomCardNote is a card's latest word, as the task page says it.
func roomCardNote(it app.BoardItem) string {
	if n := cardNote(it); n != "" && n != it.Body {
		return oneLine(n)
	}
	if it.Deliverable != nil && it.Deliverable.Summary != "" {
		return oneLine(it.Deliverable.Summary)
	}
	if n := len(it.Runs); n > 0 && it.Runs[n-1].Result != "" {
		return oneLine(it.Runs[n-1].Result)
	}
	if it.Body != "" {
		return oneLine(it.Body)
	}
	return ""
}

func (s *Shell) roomCardByID(id string) (app.BoardItem, bool) {
	for _, it := range s.bots.board {
		if it.ID == id {
			return it, true
		}
	}
	return app.BoardItem{}, false
}

// openRoomCard opens a card as the task page's row does: the board, that
// row selected, the filters cleared so it shows.
func (s *Shell) openRoomCard(id string) {
	s.page, s.taskSel = PageTasks, "b:"+id
	s.clearBoardFilters()
	s.boardSearch = ""
}

// roomCardFormView is the form under a message that makes it into a card:
// the title and what to do prefilled with the message, what counts as done,
// and who does it among the group's members. With a goal the card is the
// group's (in the group's project); without one it is an ordinary card for
// Index, so a group chat that is not a project yet still hands work on.
func (s *Shell) roomCardFormView(c *ui.Context, pal *palette, room bots.Room, p bots.Post, key string) {
	ch := s.roomChatState(room.ID)
	if ch.card == nil {
		f := &roomCardForm{}
		ch.card = f
		f.assignee = s.roomDefaultAssignee(room, p)
		f.title, f.body = roomCardTitle(p.Text), p.Text
	}
	f := ch.card
	t := c.Theme()
	cardBox(c, pal, cardPlain).Key("room-card-form").Padding(12, 16).Gap(8).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx("变成卡片")).FontSize(13).FontWeight(600)
			ui.Spacer(c)
			if iconButton(c, pal, icClose, tx("取消"), false).Key("room-card-cancel").Clicked() && !f.busy {
				s.closeRoomCardForm(ch)
			}
		})
		textField(c, pal, &f.title, btnM, !f.busy).Label(tx("标题")).Placeholder(tx("标题"))
		areaField(c, pal, &f.body, btnM, !f.busy).Lines(3, 10).Label(tx("内容")).Placeholder(tx("内容"))
		areaField(c, pal, &f.done, btnM, !f.busy).Lines(2, 5).Label(tx("做到什么算完")).Placeholder(tx("做到什么算完"))
		// Who does it: the group's members only (Index included when she is
		// in the room), as chips; one of them at a time. A group without a
		// goal gives no cards, so there is nobody to pick.
		project := strings.TrimSpace(room.Goal) != ""
		if project {
			ui.Text(c, tx("给谁")).FontSize(12).TextColor(pal.subtle)
		}
		ui.Row(c).Wrap().Gap(8).Children(func() {
			if !project {
				return
			}
			for _, m := range room.Members {
				name := m.Name
				if ct, ok := s.roomContact(m.ID); ok {
					name = ct.Name
				}
				on := f.assignee == m.ID
				// The chip is named 交给 <member>, apart from the sidebar's
				// row of the same name.
				chip := chipButton(c, pal, "room-card-to:"+m.ID, tx("交给 ")+name, on)
				chip.Children(func() {
					if on {
						ui.Icon(c, icCheck).Size(12, 12).TextColor(c.Theme().Accent)
					}
					ui.Text(c, name).FontSize(12)
				})
				if chip.Clicked() && !f.busy {
					f.assignee = m.ID
				}
			}
		})
		if f.err != "" {
			ui.Text(c, f.err).FontSize(12).TextColor(t.Danger).Selectable()
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if usableButton(c, btnPrimary, tx("创建卡片"), !f.busy && strings.TrimSpace(f.title) != "").Key("room-card-create").Clicked() {
				s.createRoomCard(room, p, key)
			}
			if f.busy {
				ui.Spinner(c)
			}
			if !project {
				botHint(c, tx("这个群还没有目标，卡片会作为普通卡片交给 Index。"))
			}
		})
	})
}

func (s *Shell) closeRoomCardForm(ch *roomChat) {
	ch.cardForm, ch.card = "", nil
}

// roomDefaultAssignee is who a message's card goes to unless the owner
// picks another: Index when she is in the group, else the member who said
// it; a message of the owner's goes to the first member when Index is out.
func (s *Shell) roomDefaultAssignee(room bots.Room, p bots.Post) string {
	for _, m := range room.Members {
		if m.ID == bots.IndexID {
			return bots.IndexID
		}
	}
	for _, m := range room.Members {
		if m.Name == p.Sender {
			return m.ID
		}
	}
	if len(room.Members) > 0 {
		return room.Members[0].ID
	}
	return ""
}

// roomCardTitle is the first line of a message as a card's title.
func roomCardTitle(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	line = strings.TrimSpace(strings.TrimLeft(line, "#>*- "))
	if line == "" {
		line = oneLine(text)
	}
	return clipRunes(line, board.MaxTitle)
}

// createRoomCard makes the message into a card: the owner's words are the
// message as it was, and the card is the group's when it has a goal.
func (s *Shell) createRoomCard(room bots.Room, p bots.Post, key string) {
	ch := s.roomChatState(room.ID)
	f := ch.card
	if f == nil || f.busy || strings.TrimSpace(f.title) == "" || f.assignee == "" {
		return
	}
	// Without a goal the group takes no cards: the card is Index's own.
	roomID, assignee := "", bots.IndexID
	if strings.TrimSpace(room.Goal) != "" {
		roomID, assignee = room.ID, f.assignee
	}
	in := app.CardInput{Title: strings.TrimSpace(f.title), Body: f.body, UserWords: p.Text, DoneMeans: strings.TrimSpace(f.done), Assignee: assignee, Home: s.App.Identity.ID, Room: roomID}
	f.busy, f.err = true, ""
	go func() {
		card, err := s.App.CreateCard(context.Background(), in)
		s.post(func() {
			if err == nil {
				ch.made[key] = card.ID
				s.loadContacts()
			}
			if ch.card != f {
				return
			}
			f.busy = false
			if err != nil {
				f.err = describe(err)
				return
			}
			s.closeRoomCardForm(ch)
		})
	}()
}
