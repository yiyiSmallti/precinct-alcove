package shell

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

// A group chat is a conversation of the owner's bots kept in rooms.json: its
// page is a room of its own beside a bot's, and it replies in the background
// so that leaving the page does not lose what was said.
const pageRoom = "room:"

func roomPage(id string) string { return pageRoom + id }

// roomChat is one group's composer and the reply under way.
type roomChat struct {
	input   string
	editor  chatEditor
	list    ui.ListState
	md      *markdown.Options
	sending bool
	cancel  context.CancelFunc
	seq     uint64
	active  string
	recips  []bots.Member
	replied int
	err     string
	// made is the card each message became in this window, by the message's
	// key (roomPostKeys), so a message offers 变成卡片 once only.
	made map[string]string
	// cardForm is the message the 变成卡片 form is open on, "" when none,
	// and card the form's draft.
	cardForm string
	card     *roomCardForm
}

// roomMemberName is whose card a board item is: the group member by its
// contact, else the board's own name for it.
func (s *Shell) roomMemberName(room bots.Room, it app.BoardItem) string {
	if ct, ok := s.boardContact(it); ok {
		return ct.Name
	}
	for _, m := range room.Members {
		if m.ID == it.Assignee {
			return m.Name
		}
	}
	return it.AssigneeName
}

// roomSend sends a group message; tests swap it to answer or block without
// the Index runtime.
var roomSend = func(a *app.App, ctx context.Context, id, text string, update func(bots.Post)) error {
	return a.SendRoomUpdates(ctx, id, text, update)
}

func (s *Shell) roomChatState(id string) *roomChat {
	if s.bots.roomChats == nil {
		s.bots.roomChats = map[string]*roomChat{}
	}
	ch := s.bots.roomChats[id]
	if ch == nil {
		ch = &roomChat{list: ui.ListState{FollowEnd: true}, made: map[string]string{}}
		s.bots.roomChats[id] = ch
	}
	return ch
}

func (s *Shell) roomByID(id string) (bots.Room, bool) {
	for _, r := range s.bots.rooms {
		if r.ID == id {
			return r, true
		}
	}
	return bots.Room{}, false
}

func (s *Shell) storeRoomLocal(r bots.Room) {
	if i := slices.IndexFunc(s.bots.rooms, func(x bots.Room) bool { return x.ID == r.ID }); i >= 0 {
		s.bots.rooms[i] = r
		return
	}
	s.bots.rooms = append(s.bots.rooms, r)
}

func (s *Shell) roomBusy(id string) bool {
	ch := s.bots.roomChats[id]
	return ch != nil && ch.sending
}

// stopRoomReplies cancels the group answers under way before the window goes.
func (s *Shell) stopRoomReplies() {
	for _, ch := range s.bots.roomChats {
		if ch.cancel != nil {
			ch.cancel()
		}
	}
}

func (s *Shell) openRoom(id string) {
	s.page = roomPage(id)
	s.bots.rosterShown = s.page
	s.roomChatState(id)
	s.loadContacts()
}

func (s *Shell) openNewRoom() {
	s.bots.dialog = &botDialog{title: "新建群聊", section: "新群聊"}
}

// openRoomSettings opens a room's settings on the 群设置 page; the project
// fields of a group with a goal are under it (bot_room_project.go).
func (s *Shell) openRoomSettings(room bots.Room) {
	d := &botDialog{title: "群设置", section: "群设置", room: room}
	for _, m := range room.Members {
		d.members = append(d.members, m.ID)
	}
	s.bots.dialog = d
}

// roomContacts are the members a room may have: the owner's managed bots
// and Index, whose persona is her name in the room.
func (s *Shell) roomContacts() []app.Contact {
	var out []app.Contact
	for _, ct := range s.bots.contacts {
		if ct.ID == bots.IndexID && ct.Status != "disabled" && (s.App == nil || ct.Home == s.App.Identity.ID) {
			out = append(out, ct)
		}
	}
	for _, ct := range s.otherContacts() {
		if s.manageable(ct) {
			out = append(out, ct)
		}
	}
	return out
}

// roomForm is the new/settings form of a room, in the 管理 Bot dialog.
func (s *Shell) roomForm(c *ui.Context, pal *palette, d *botDialog) {
	edit := d.section == "群设置"
	textField(c, pal, &d.room.Name, btnM, true).Label(tx("群名")).Placeholder(tx("群名"))
	botHint(c, fmt.Sprintf(tx("选择本机 Bot；不点名时 %s 在群里就由她回复，否则由首位成员回复。每位成员每轮最多回复一次。"), s.agentName()))
	ui.Row(c).Wrap().Gap(8).Children(func() {
		for _, ct := range s.roomContacts() {
			if botToggle(c, pal, ct.ID, ct.Name, slices.Contains(d.members, ct.ID)) {
				toggleName(&d.members, ct.ID)
			}
		}
	})
	if botToggle(c, pal, "all", tx("未点名时全员回复"), d.room.All) {
		d.room.All = !d.room.All
	}
	if edit {
		s.roomProjectForm(c, pal, d)
	} else {
		botHint(c, tx("写了目标，群里的 Bot 就能领活；不写也能先聊。"))
		textField(c, pal, &d.room.Goal, btnM, true).Label(tx("目标（可选）")).Placeholder(tx("这个群要做成什么"))
	}
	ui.Row(c).Gap(8).Children(func() {
		if smallButton(c, btnGhost, tx("取消")).Clicked() {
			s.bots.dialog = nil
		}
		save := tx("创建群聊")
		if edit {
			save = tx("保存群设置")
		}
		if button(c, btnPrimary, save).Clicked() {
			id, name, all, ids := d.room.ID, d.room.Name, d.room.All, slices.Clone(d.members)
			goal := strings.TrimSpace(d.room.Goal)
			var typed []func(id string) (bots.Room, error)
			if edit {
				typed = s.unsavedRoomFields(d)
			}
			s.botOperation(d, func() (func(), error) {
				var r bots.Room
				var err error
				var goalErr error
				if edit {
					r, err = s.App.UpdateRoom(id, name, ids, all)
					// What is typed above and not saved on its own yet is
					// saved with the rest.
					for _, save := range typed {
						if err == nil {
							r, err = save(id)
						}
					}
				} else {
					r, err = s.App.CreateRoom(name, ids, all)
					if err == nil && goal != "" {
						// The goal is the group's once it exists; a new group
						// is made first so the goal has a room to belong to.
						// Refused, the group is there all the same: it opens,
						// and trying again must not make a second one.
						var set bots.Room
						if set, goalErr = s.App.SetRoomGoal(r.ID, goal); goalErr == nil {
							r = set
						}
					}
				}
				if err != nil {
					return nil, err
				}
				return func() {
					s.bots.dialog = nil
					s.storeRoomLocal(r)
					s.openRoom(r.ID)
					if goalErr != nil {
						s.notice = tx("群建好了，但目标没写上：") + describe(goalErr)
					}
					// The page's strip reads the cards and the room afresh.
					s.loadContacts()
				}, nil
			})
		}
	})
	if edit {
		botHint(c, tx("删除群聊会清除其中的消息，不影响 Bot 和它们的单聊。"))
	}
}

func roomMemberNames(room bots.Room) []string {
	names := make([]string, len(room.Members))
	for i, m := range room.Members {
		names[i] = m.Name
	}
	return names
}

func (s *Shell) roomContact(id string) (app.Contact, bool) {
	for _, ct := range s.bots.contacts {
		if ct.ID == id {
			return ct, true
		}
	}
	return app.Contact{}, false
}

// roomFace is up to three member pictures on a round ground, so a group is
// its people at a glance in the sidebar and its header.
func (s *Shell) roomFace(c *ui.Context, pal *palette, room bots.Room, size float32) {
	members := room.Members
	if len(members) > 3 {
		members = members[:3]
	}
	if len(members) == 0 {
		person(c, pal, room.Name, size)
		return
	}
	if len(members) == 1 {
		s.roomMemberFace(c, pal, members[0], size)
		return
	}
	ui.Box(c).Size(size, size).Shrink(0).Radius(size / 2).Clip().Background(pal.avatar).Children(func() {
		for i, m := range members {
			var sz, x, y float32
			if len(members) == 2 {
				sz = size * 0.54
				x, y = size*0.02+float32(i)*size*0.42, (size-sz)/2
			} else {
				sz = size * 0.5
				if i == 2 {
					x, y = (size-sz)/2, size*0.45
				} else {
					x, y = size*0.03+float32(i)*size*0.44, size*0.03
				}
			}
			ui.Box(c).Absolute().Left(x).Top(y).Children(func() {
				s.roomMemberFace(c, pal, m, sz)
			})
		}
	})
}

func (s *Shell) roomMemberFace(c *ui.Context, pal *palette, m bots.Member, size float32) {
	if ct, ok := s.roomContact(m.ID); ok {
		s.botFace(c, ct, size)
		return
	}
	person(c, pal, m.Name, size)
}

// roomLine is a group's latest message in one line, or that it is replying.
func (s *Shell) roomLine(room bots.Room) string {
	if s.roomBusy(room.ID) {
		if ch := s.bots.roomChats[room.ID]; ch != nil && ch.active != "" {
			return fmt.Sprintf(tx("进行中 · %s 正在回复"), ch.active)
		}
		return tx("进行中")
	}
	if n := len(room.Posts); n > 0 {
		p := room.Posts[n-1]
		if text := oneLine(p.Sender + "：" + markdownPlain(p.Text)); text != "" {
			return clipRunes(text, 40)
		}
	}
	return tx("还没有消息")
}

func (s *Shell) roomRow(c *ui.Context, pal *palette, room bots.Room, rail bool) {
	page := roomPage(room.ID)
	line := s.roomLine(room)
	at := ""
	if n := len(room.Posts); n > 0 {
		at = rosterTime(room.Posts[n-1].At)
	}
	sel := s.page == page
	r := rosterRow(c, pal, rosterEntry{key: page, rail: rail, name: room.Name, line: line, at: at, tip: room.Name + "\n" + line,
		face: func() { s.roomFace(c, pal, room, rosterFace) }, on: sel, busy: s.roomBusy(room.ID)})
	if sel && s.bots.rosterShown != page {
		r.ScrollIntoView()
	}
	if sel {
		s.bots.rosterShown = page
	}
	if r.Clicked() {
		s.openRoom(room.ID)
	}
}

type rosterItem struct {
	contact *app.Contact
	room    *bots.Room
	busy    bool
	at      time.Time
}

// rosterEntries are the bots and group chats in one list: those at work
// first, then by when they last spoke or were last spoken in.
func (s *Shell) rosterEntries() []rosterItem {
	list := s.otherContacts()
	items := make([]rosterItem, 0, len(list)+len(s.bots.rooms))
	for i := range list {
		ct := list[i]
		busy, at := s.botActivity(ct)
		items = append(items, rosterItem{contact: &ct, busy: busy, at: at})
	}
	for i := range s.bots.rooms {
		r := s.bots.rooms[i]
		var at time.Time
		if n := len(r.Posts); n > 0 {
			at = r.Posts[n-1].At
		}
		items = append(items, rosterItem{room: &r, busy: s.roomBusy(r.ID), at: at})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].busy != items[j].busy {
			return items[i].busy
		}
		return items[i].at.After(items[j].at)
	})
	return items
}

func (s *Shell) roomView(c *ui.Context, pal *palette) {
	id := strings.TrimPrefix(s.page, pageRoom)
	room, ok := s.roomByID(id)
	if !ok {
		if s.bots.loading {
			s.loadContacts()
			ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() { ui.Spinner(c) })
			return
		}
		emptyState(c, tx("群聊不在了"), tx("这个群聊已经删除。"), nil)
		return
	}
	ch := s.roomChatState(id)
	names := strings.Join(roomMemberNames(room), "、")
	members := fmt.Sprintf(tx("%d 位成员：%s"), len(room.Members), names)
	pageHeader(c, pal, head{
		mark:  func() { s.roomFace(c, pal, room, headFace) },
		title: room.Name,
		tip:   members,
		status: func() {
			ui.Text(c, members).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…")
		},
		actions: func() {
			b := iconButton(c, pal, icMore, tx("更多操作"), false).Key("room-menu")
			b.PopoverMenuButton(func(m *ui.Menu) {
				if m.Item(tx("群设置")).Chosen() {
					s.openRoomSettings(room)
				}
				if m.Item(tx("删除群聊")).Chosen() {
					s.askDeleteRoom(room)
				}
			})
		},
	})
	s.roomOverview(c, pal, room)
	ui.Column(c).Grow(1).MinHeight(0).Children(func() {
		s.roomMessageList(c, pal, room, ch)
		ui.Column(c).Padding(0, 32, 20).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Width(pal.chatW()).MaxWidthPercent(100).Gap(8).Children(func() {
				if ch.sending {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Spinner(c)
						msg := tx("群成员正在回复")
						if ch.active != "" {
							msg = fmt.Sprintf(tx("%s 正在回复…"), ch.active)
						}
						botHint(c, msg)
					})
				}
				if ch.err != "" {
					ui.Text(c, ch.err).FontSize(12.5).TextColor(c.Theme().Danger)
				}
				s.roomComposer(c, pal, room, ch)
			})
		})
	})
}

func (s *Shell) roomMarkdown(pal *palette, ch *roomChat) *markdown.Options {
	if ch.md == nil || ch.md.Theme != pal.md.Theme {
		ch.md = &markdown.Options{Theme: pal.md.Theme, OnLink: pal.md.OnLink, Code: s.replyBlocks(pal, func() *string { return &ch.input }, false)}
	}
	ch.md.Block = pal.md.Block
	return ch.md
}

// roomRow is one line of a group's page: a message, or one of the group's
// cards (a room that never had a goal has none).
type roomRow struct {
	key  string // the post's (roomPostKeys), or the card's
	post *bots.Post
	made string // the card the post became
	card *app.BoardItem
	at   time.Time
}

// roomRows are the messages and the group's cards in one list by time: a
// message keeps its stored order, and a card stands where it was made.
func roomRows(rows []roomRow) []roomRow {
	out := slices.Clone(rows)
	sort.SliceStable(out, func(i, j int) bool { return out[i].at.Before(out[j].at) })
	return out
}

func (s *Shell) roomMessageList(c *ui.Context, pal *palette, room bots.Room, ch *roomChat) {
	md := s.roomMarkdown(pal, ch)
	var rows []roomRow
	keys := roomPostKeys(room.Posts)
	made := s.roomMade(room, ch, keys)
	for i := range room.Posts {
		p := &room.Posts[i]
		rows = append(rows, roomRow{key: keys[i], post: p, made: made[keys[i]], at: p.At})
	}
	for i := range s.bots.board {
		it := &s.bots.board[i]
		if it.Room != room.ID || it.ReadOnly || it.Plugin != "" {
			continue
		}
		rows = append(rows, roomRow{key: "card:" + it.ID, card: it, at: it.CreatedAt})
	}
	rows = roomRows(rows)
	ui.List(c.Key(roomPage(room.ID)+":list"), &ch.list, len(rows)).
		Grow(1).
		Padding(28, 32, 32).
		Gap(16).
		ItemKey(func(i int) any { return rows[i].key }).
		Rows(func(r ui.ListRow) {
			rc := r.Context
			row := rows[r.Index]
			ui.Column(rc).AlignItems(ui.Center).Children(func() {
				ui.Column(rc).Width(pal.chatW()).MaxWidthPercent(100).Children(func() {
					if row.card != nil {
						s.roomCardRow(rc, pal, room, *row.card)
						return
					}
					s.roomPost(rc, pal, room, *row.post, md, row.key, row.made)
					if ch.cardForm == row.key {
						s.roomCardFormView(rc, pal, room, *row.post, row.key)
					}
				})
			})
		})
}

func (s *Shell) roomPost(c *ui.Context, pal *palette, room bots.Room, p bots.Post, md *markdown.Options, key, made string) {
	t := c.Theme()
	if p.Sender == "我" {
		ui.Column(c).Gap(4).AlignItems(ui.End).Children(func() {
			botHint(c, fmt.Sprintf(tx("我 · %s"), p.At.Local().Format("01-02 15:04")))
			chatText(c, pal, p.Text, true).Padding(8, 16).Radius(14).Background(pal.userMsg).MaxWidth(540)
			s.roomMadeLine(c, pal, room, p, key, made)
		})
		return
	}
	var member bots.Member
	for _, m := range room.Members {
		if m.Name == p.Sender {
			member = m
			break
		}
	}
	if member.Name == "" {
		member.Name = p.Sender
	}
	ui.Row(c).Gap(8).AlignItems(ui.Start).Children(func() {
		ui.Column(c).Shrink(0).Padding(0, 0, 0).Children(func() {
			s.roomMemberFace(c, pal, member, 28)
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
			botHint(c, p.Sender+" · "+p.At.Local().Format("01-02 15:04"))
			if p.Failed {
				ui.Text(c, p.Text).FontSize(13).TextColor(t.Danger).Selectable()
				return
			}
			markdown.View(c, p.Text, md)
			s.roomMadeLine(c, pal, room, p, key, made)
		})
	})
}

// roomMadeLine is under a message: the card it became, or 变成卡片 while it
// can still become one. The owner's own words and a bot's may both be made
// into a card; a failed reply may not.
func (s *Shell) roomMadeLine(c *ui.Context, pal *palette, room bots.Room, p bots.Post, key, made string) {
	if p.Failed || strings.TrimSpace(p.Text) == "" {
		return
	}
	if made != "" {
		s.roomCardRef(c, pal, made)
		return
	}
	ch := s.roomChatState(room.ID)
	if ch.cardForm == key {
		return
	}
	if s.App == nil || s.App.Bots == nil || s.isRemote() {
		return
	}
	if smallButton(c, btnGhost, tx("变成卡片")).Key("room-to-card:"+key).AlignSelf(ui.Start).
		Label(tx("变成卡片")+"："+clipRunes(oneLine(p.Text), 30)).Clicked() && (ch.card == nil || !ch.card.busy) {
		ch.cardForm, ch.card = key, nil // each message starts its own draft
	}
}

func (s *Shell) roomComposer(c *ui.Context, pal *palette, room bots.Room, ch *roomChat) {
	sp := composerSpec{
		editor:      s.roomEditor(room, ch),
		input:       &ch.input,
		draft:       roomPage(room.ID),
		placeholder: tx("给群成员发消息"),
		lines:       1,
		busy:        ch.sending,
		send: func(text string) {
			s.sendRoomText(room.ID, text)
		},
	}
	if ch.sending && ch.cancel != nil {
		cancel := ch.cancel
		sp.stop = cancel
		sp.stopTip = tx("停止群聊回复")
	}
	composerCard(c, pal, sp)
}

// roomMentionChoices are the room's members and 所有人 for an @ being typed;
// everyone is the same choice for a window in English.
func roomMentionChoices(room bots.Room, q string) []bots.Member {
	q = strings.ToLower(strings.TrimSpace(q))
	var out []bots.Member
	for _, m := range room.Members {
		if q == "" || strings.Contains(strings.ToLower(m.Name), q) {
			out = append(out, m)
		}
	}
	if q == "" || strings.Contains(strings.ToLower("所有人"), q) || strings.Contains("everyone", q) {
		out = append(out, bots.Member{Name: tx("所有人")})
	}
	return out
}

func (s *Shell) roomEditor(room bots.Room, ch *roomChat) editorHook {
	return func(c *ui.Context, pal *palette, area ui.Element, input *string) func(ui.TextKey) bool {
		ed := &ch.editor
		ed.focused = area.Focused()
		text := *input
		if text != ed.dismissed {
			ed.dismissed = ""
		}
		if ed.setCaret {
			area.SetTextSelection(ed.caret, ed.caret)
			ed.setCaret = false
		}
		a, b := area.TextSelection()
		rs := []rune(text)
		start, q := mentionAt(rs, b)
		var matches []bots.Member
		if a == b && start >= 0 && text != ed.dismissed {
			matches = roomMentionChoices(room, q)
		}
		if ed.query != q || ed.selected >= len(matches) {
			ed.query, ed.selected = q, 0
		}
		insert := func(m bots.Member) string {
			prefix := string(rs[:start]) + "@" + m.Name + " "
			ed.caret, ed.setCaret = utf8.RuneCountInString(prefix), true
			return prefix + string(rs[b:])
		}
		if len(matches) > 0 {
			ui.Column(c).Key("room-mentions").MaxHeight(148).Children(func() {
				ui.Scroll(c).Children(func() {
					ui.Column(c).Gap(2).Children(func() {
						for i, m := range matches {
							label, name := tx("成员"), m.Name
							if m.ID == "" {
								label = tx("所有人")
							}
							r := ui.Row(c).Key(i).Gap(8).AlignItems(ui.Center).Padding(4, 8).Radius(radM).Cursor(ui.CursorPointer).Label(tx("提及 ") + name)
							if i == ed.selected || r.Hovered() {
								r.Background(pal.hover)
							}
							if i == ed.selected && ed.reveal {
								r.ScrollIntoView()
								ed.reveal = false
							}
							r.Children(func() {
								tag(c, pal, label)
								ui.Text(c, name).SingleLine().Ellipsis("…").MinWidth(0).Grow(1).FontSize(13)
							})
							if r.Clicked() {
								setDraft(input, insert(m))
							}
						}
					})
				})
			})
		}
		return func(k ui.TextKey) bool {
			if k.Mods != 0 || k.Text() != text {
				return false
			}
			if n := len(matches); n > 0 {
				switch k.Key {
				case ui.KeyEscape:
					ed.dismissed = text
				case ui.KeyDown:
					ed.selected, ed.reveal = (ed.selected+1)%n, true
				case ui.KeyUp:
					ed.selected, ed.reveal = (ed.selected+n-1)%n, true
				case ui.KeyEnter, ui.KeyTab:
					k.SetText(insert(matches[ed.selected]))
				default:
					return false
				}
				return true
			}
			return false
		}
	}
}

func (s *Shell) applyRoomPost(id string, p bots.Post) {
	for i := range s.bots.rooms {
		r := &s.bots.rooms[i]
		if r.ID != id {
			continue
		}
		if n := len(r.Posts); n > 0 {
			last := r.Posts[n-1]
			if last.Sender == p.Sender && last.Text == p.Text && last.Failed == p.Failed && last.At.Equal(p.At) {
				return
			}
		}
		r.Posts = append(r.Posts, p)
		if len(r.Posts) > bots.MaxMessages {
			r.Posts = r.Posts[len(r.Posts)-bots.MaxMessages:]
		}
		return
	}
}

// sendRoomText sends in the background; its page state stays on Shell so
// another page can be shown and come back to the messages.
func (s *Shell) sendRoomText(id, text string) {
	ch := s.roomChatState(id)
	if strings.TrimSpace(text) == "" || ch.sending {
		return
	}
	room, ok := s.roomByID(id)
	if !ok {
		ch.err = tx("群聊不在了")
		return
	}
	recips, err := room.Recipients(text)
	if err != nil {
		ch.err = tx(err.Error())
		if ch.input == "" {
			setDraft(&ch.input, text)
		}
		return
	}
	ch.sending, ch.err, ch.recips, ch.replied = true, "", recips, 0
	ch.active = ""
	if len(recips) > 0 {
		ch.active = recips[0].Name
	}
	ctx, cancel := context.WithCancel(context.Background())
	ch.seq++
	seq := ch.seq
	ch.cancel = cancel
	posted := false
	go func() {
		defer cancel()
		err := roomSend(s.App, ctx, id, text, func(p bots.Post) {
			s.post(func() {
				posted = posted || p.Sender == "我"
				if s.quitting.Load() {
					return
				}
				s.applyRoomPost(id, p)
				if ch.seq != seq {
					return
				}
				if p.Sender != "我" {
					ch.replied++
					if ch.replied < len(ch.recips) {
						ch.active = ch.recips[ch.replied].Name
					} else {
						ch.active = ""
					}
				}
			})
		})
		stopped := ctx.Err() != nil
		s.post(func() {
			if ch.seq != seq {
				return
			}
			ch.sending, ch.active, ch.recips, ch.replied, ch.cancel = false, "", nil, 0, nil
			if err != nil && !stopped {
				ch.err = tx("没发出去：") + describe(err)
				if !posted && ch.input == "" {
					setDraft(&ch.input, text)
				}
			}
			if stopped {
				ch.err = ""
			}
			if !s.quitting.Load() {
				s.loadContacts()
			}
		})
	}()
}

// askDeleteRoom asks before a group is deleted. With cards not yet done it
// says how many and offers to cancel them with the group; the project and
// its files stay either way.
func (s *Shell) askDeleteRoom(room bots.Room) {
	s.ask = &askBox{
		title: tx("删除这个群聊？"),
		body:  fmt.Sprintf(tx("「%s」的消息会一起删除，Bot 和它们的单聊不受影响。"), room.Name),
		ok:    tx("确认删除"),
		run:   func() { s.deleteRoom(room.ID) },
	}
	// The group's cards are the board's, by room; a group that lost its
	// goal keeps the cards it gave.
	open := 0
	for _, it := range s.boardItems() {
		if it.Room == room.ID && !it.ReadOnly && it.Plugin == "" && !board.Terminal(it.State) {
			open++
		}
	}
	if open == 0 {
		return
	}
	s.ask.body = fmt.Sprintf(tx("「%s」还有 %d 张没做完的卡片。项目和文件不会删。"), room.Name, open)
	s.ask.ok = tx("一起取消并删除")
	s.ask.cancel = tx("先不删")
	s.ask.run = func() { s.deleteRoomCancelling(room.ID) }
}

// deleteRoomCancelling deletes a group after cancelling the cards it still
// holds, as the owner chose 一起取消并删除.
func (s *Shell) deleteRoomCancelling(id string) { s.deleteRoomWith(id, true) }

func (s *Shell) deleteRoom(id string) {
	s.deleteRoomWith(id, false)
}

func (s *Shell) deleteRoomWith(id string, cancel bool) {
	go func() {
		err := s.App.DeleteRoom(id, cancel)
		s.post(func() {
			if err != nil {
				s.notice = tx("没删掉：") + describe(err)
				return
			}
			s.bots.rooms = slices.DeleteFunc(s.bots.rooms, func(r bots.Room) bool { return r.ID == id })
			if s.page == roomPage(id) {
				s.page = PageTasks
			}
			delete(s.bots.roomChats, id)
			s.loadContacts()
		})
	}()
}
