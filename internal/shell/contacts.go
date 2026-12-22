package shell

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// The bots besides Index (ADR 0012 「联系人与对话」): the sidebar's 助手
// lists them under her, each opening its conversation with the owner. The
// list and the conversations come from the app (Contacts, BotConversation);
// the window keeps a copy, read again whenever the app says contacts,
// conversations or cards changed (OnBots).

// pageBot is a bot's conversation: "bot:" + home + "/" + id.
const pageBot = "bot:"

// botPage is the page of a contact's conversation.
func botPage(home, id string) string { return pageBot + home + "/" + id }

// botsState is the window's copy of the contacts and the open conversation.
type botsState struct {
	dialog  *botDialog
	removal *botRemoval
	strip   ui.ScrollState
	// stripShown is the bot page the strip last scrolled into view.
	stripShown string
	contacts   []app.Contact
	// Local daily session ID to the contact that received its receipt.
	dispatchers map[string]string
	// board is the bots' cards, for the 任务 page.
	board []app.BoardItem
	// convs are the conversations read, by page; chats the composers.
	convs map[string]bots.Conversation
	chats map[string]*botChat
	// loading is set while a read is under way, so frames do not pile them
	// up; again asks for one more once it ends.
	loading, again bool
	// startingNewBot is set while newBot is reading Loom's conversation from
	// disk before deciding whether to send newBotWords.
	startingNewBot bool
	// marking is set while a conversation is being marked read, by page.
	marking map[string]bool
	// drafts are the add-contact pages of bots Loom made, waiting on the
	// owner; imports are staged .alcovebot / org-distributed bots; ticks
	// are the boxes ticked on them, by draft.
	drafts           []bots.Page
	imports          []bots.Page
	importOrgProblem string
	importing        bool
	importErr        string
	// exports tracks .alcovebot export state on a bot's settings rail, by home/id.
	exports map[string]*botExportState
	// faces are the pictures owners uploaded, by home/id.
	faces map[string]*ui.Bitmap
	ticks map[string]map[string]bool
	// confirming is the draft whose 加为联系人 or 不要了 is under way.
	confirming string
	draftErr   string
	// live are the replies the bots whose home is here are writing, by bot
	// (App.OnBotDraft).
	live map[string]*app.BotDraft
	// turns are the latest turns of the bots whose home is here, by bot,
	// oldest first: the steps their conversations show (bot_steps.go).
	turns map[string][]*botTurn
	// profiles are the bots' own pages' settings, by home/id, for the bots
	// whose bot.json is on this device.
	profiles map[string]app.BotProfile
	// auto is the 给它加自动化 form of a bot's page.
	auto botAutomation
	// paneW is the width the bot's side pane was dragged to; detailW the
	// width the pane of a card's plan was (flowDetailW at rest), diffW of
	// a pull request's diff (flowDiffW), and diffTreeW the diff's tree
	// beside its file (flowTreeW).
	paneW     float32
	detailW   float32
	diffW     float32
	diffTreeW float32
	// localLaunching / localErr track directory-picker CLI launches on a
	// local-agent page.
	localLaunching bool
	localErr       string
}

// botAutomation is the small form a bot's page opens to give it a schedule
// trigger: what to do and when. The 自动化 page (its own change) will take
// the job over; until then a bot's page can add one.
type botAutomation struct {
	open    bool
	what    string
	at      string // 09:00
	weekday bool   // 工作日 rather than 每天
	err     string
	busy    bool
}

// botChat is one bot's composer and what is being sent or clicked.
type botChat struct {
	doc         *chatDocument
	docVersion  string
	reader      chatReader
	editor      chatEditor
	rail        string // automatic, progress, settings, detail or closed
	proposal    string
	narrowPanel bool
	review      any // the exact *approval or *question explicitly opened here

	input   string
	md      *markdown.Options
	sending bool
	err     string
	// busy marks the card whose button was clicked, by message id.
	busy map[string]bool
	// picking is set while a model pick is being saved.
	picking      bool
	savingAccess bool
	// modelChip and modelRail are the model panel open on the chip under the
	// box, or on the 模型 row of the bot's settings (one at a time).
	modelChip bool
	modelRail bool
	// list keeps the virtualized conversation's scroll position and row heights.
	list ui.ListState
	// detail is the work card's plan or diff the pane shows while rail is
	// detail (bot_flow_review.go).
	detail *flowDetail
	// flowReviews are the work cards' reviews of their organisation pull
	// requests, by card id (bot_flow_review.go).
	flowReviews map[string]*flowReview
}

// closeRail folds the pane away: a card's detail gives the pane back to
// what it showed before it, anything else closes it.
func (ch *botChat) closeRail() {
	if ch.rail == "detail" && ch.detail != nil {
		ch.rail, ch.narrowPanel, ch.detail = ch.detail.back, false, nil
		return
	}
	ch.rail = "closed"
}

// botChatState returns a bot conversation's UI state, creating it on first use.
func (s *Shell) botChatState(page string) *botChat {
	if s.bots.chats == nil {
		s.bots.chats = map[string]*botChat{}
	}
	ch := s.bots.chats[page]
	if ch == nil {
		ch = &botChat{
			busy: map[string]bool{},
			list: ui.ListState{FollowEnd: true},
		}
		s.bots.chats[page] = ch
	}
	return ch
}

// otherContacts are the contacts besides Index, as the sidebar lists them:
// in the order of their names, so that the row of pictures holds still as
// messages come and go and a bot keeps its place from one page to the next.
func (s *Shell) otherContacts() []app.Contact {
	var out []app.Contact
	for _, c := range s.bots.contacts {
		if c.ID != bots.IndexID {
			out = append(out, c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Home+out[i].ID < out[j].Home+out[j].ID
	})
	return out
}

// sidebarBots are the bots of the sidebar's row, the active first: those
// with work under way or waiting on the user, then by when they last spoke
// or their work last moved; the rest keep otherContacts' order.
func (s *Shell) sidebarBots() []app.Contact {
	list := s.otherContacts()
	type activity struct {
		busy bool
		at   time.Time
	}
	acts := make(map[string]activity, len(list))
	for _, ct := range list {
		waiting, running := s.botWork(ct)
		a := activity{busy: ct.Busy > 0 || len(waiting)+len(running) > 0 || len(s.requestsFor(ct)) > 0}
		if ct.Last != nil {
			a.at = ct.Last.TS
		}
		for _, it := range s.bots.board {
			if !it.ReadOnly && it.Assignee == ct.ID && (it.Home == "" || it.Home == ct.Home) && it.UpdatedAt.After(a.at) {
				a.at = it.UpdatedAt
			}
		}
		acts[ct.Home+"/"+ct.ID] = a
	}
	sort.SliceStable(list, func(i, j int) bool {
		a, b := acts[list[i].Home+"/"+list[i].ID], acts[list[j].Home+"/"+list[j].ID]
		if a.busy != b.busy {
			return a.busy
		}
		return a.at.After(b.at)
	})
	return list
}

// contact is the contact of a bot page, if it is still a contact.
func (s *Shell) contact(page string) (app.Contact, bool) {
	for _, c := range s.bots.contacts {
		if botPage(c.Home, c.ID) == page {
			return c, true
		}
	}
	return app.Contact{}, false
}

// refreshContacts reads the contacts again, with the open bot's
// conversation, off the UI thread.
func (s *Shell) refreshContacts() {
	s.post(func() { s.loadContacts() })
}

// loadContacts starts a read of the contacts; call it under mu.
func (s *Shell) loadContacts() {
	if s.App == nil || s.App.Bots == nil {
		return
	}
	if s.bots.loading {
		s.bots.again = true
		return
	}
	s.bots.loading = true
	page := s.page
	go func() {
		list := s.App.Contacts()
		board := s.App.BoardView()
		faces := uploadedFaces(list)
		profiles := map[string]app.BotProfile{}
		for _, ct := range list {
			if ct.ID == bots.IndexID || ct.Home != s.App.Identity.ID {
				continue
			}
			if p, ok := s.App.BotProfile(ct.ID); ok {
				profiles[ct.Home+"/"+ct.ID] = p
			}
		}
		var drafts []bots.Page
		if s.App.Workshop != nil {
			drafts = s.App.BotDraftPages()
		}
		imports := s.App.BotImportPages()
		importOrgProblem := s.App.OrgBotsProblem()
		var conv *bots.Conversation
		for _, c := range list {
			if botPage(c.Home, c.ID) == page {
				if cv, err := s.App.BotConversation(c.Home, c.ID); err == nil {
					conv = &cv
				}
			}
		}
		s.post(func() {
			s.bots.contacts, s.bots.board, s.bots.drafts, s.bots.faces = list, board, drafts, faces
			s.bots.imports, s.bots.importOrgProblem = imports, importOrgProblem
			s.bots.profiles = profiles
			s.bots.dispatchers = dispatchers(list)
			if conv != nil {
				if s.bots.convs == nil {
					s.bots.convs = map[string]bots.Conversation{}
				}
				s.bots.convs[page] = *conv
				s.botChatState(page).doc = nil
			}
			s.bots.loading = false
			if s.bots.again {
				s.bots.again = false
				s.loadContacts()
			}
		})
	}()
}

// openBot shows a contact's conversation and marks it read.
func (s *Shell) openBot(ct app.Contact) {
	s.page = botPage(ct.Home, ct.ID)
	s.bots.localErr = ""
	delete(s.bots.marking, s.page)
	s.loadContacts() // botView marks it read
}

// botFace is a contact's picture, cropped to a circle size across: every
// bot is a stone (or the picture its owner uploaded). A bot that is a coding
// CLI on this computer (Claude Code, Codex) wears that program's mark as a
// small badge on its corner, so the row of bots reads as one family and the
// brand still says what does the work.
func (s *Shell) botFace(c *ui.Context, ct app.Contact, size float32) {
	id, isAgent := localAgentID(ct)
	if !isAgent || size < agentBadgeMin {
		s.botPicture(c, ct, size)
		return
	}
	ui.Box(c).Size(size, size).Shrink(0).Children(func() {
		s.botPicture(c, ct, size)
		// design-value: 角标: 头像边长的四成五, 认得出程序的标又不盖住石头的脸
		badge := size * 0.45
		ui.Box(c).Absolute().Right(-2).Bottom(-2).Children(func() {
			agentMark(c, id, badge)
		})
	})
}

// agentBadgeMin is the smallest picture that carries a program's badge: on
// a smaller one the badge is a speck.
const agentBadgeMin float32 = 20

// agentFace is a coding agent's one picture wherever the window names it:
// the sidebar's bots, 新任务's menu (交给 and its terminal rows alike),
// 设置 › 执行者, the composer's chip, 看板's rows and a terminal session's
// head. It is the agent's bot as botFace draws it (its stone, the program's
// mark as a badge), and where this computer lists no bot of it, the stone
// that bot would have. id is a catalog agent, a terminal program or a
// runtime kind (claude-code is Claude Code). Index's runtimes are her face;
// a runtime that is no coding agent (Pi) keeps its own mark.
func (s *Shell) agentFace(c *ui.Context, id string, size float32) {
	switch a := agentOf(id); {
	case id == "dsh" || alrt.NormalizeKind(id) == alrt.KindIndex:
		s.indexPicture(c, size)
		return
	case a == "":
		agentMark(c, id, size)
		return
	default:
		id = a
	}
	ct := app.Contact{ID: id, Source: bots.SourceLocalAgent, Avatar: app.LocalAgentAvatarPrefix + id}
	for _, b := range s.bots.contacts {
		if aid, ok := localAgentID(b); ok && aid == id {
			ct = b
			break
		}
	}
	s.botFace(c, ct, size)
}

// contactPresence is a contact's state: its mark and the words for it.
func contactPresence(ct app.Contact) (mark, string) {
	switch ct.Status {
	case "busy":
		if len(ct.BusyOn) > 0 {
			on := make([]string, len(ct.BusyOn))
			for i, d := range ct.BusyOn {
				on[i] = deviceTitle(d)
			}
			return markRun, txn("%d 个任务进行中 · %s", ct.Busy, strings.Join(on, "、"))
		}
		return markRun, txn("%d 个任务进行中", ct.Busy)
	case "offline":
		return markRest, tx("离线 · 消息等它上线后送达")
	case "disabled":
		return markFail, tx("已被组织停用")
	}
	return markDone, tx("在线")
}

// contactRow is a contact in the sidebar's 助手: its picture with its state
// on it, its name, how much of its work is going, and unread count.
func (s *Shell) contactRow(c *ui.Context, pal *palette, ct app.Contact) {
	page := botPage(ct.Home, ct.ID)
	waiting, running := s.botWork(ct)
	if listRow(c, pal, page, ct.Name, s.page == page, func() {
		ui.Box(c).Size(20, 20).Shrink(0).Children(func() {
			s.botFace(c, ct, 20)
			if ct.Status == "busy" || ct.Status == "offline" {
				col := pal.running
				if ct.Status == "offline" {
					col = pal.subtle
				}
				ui.Box(c).Size(8, 8).Radius(4).Background(col).Border(1.5, pal.sidebar).Absolute().Right(-1).Bottom(-1)
			}
		})
		ui.Text(c, ct.Name).FontSize(13).SingleLine().Grow(1).MinWidth(0)
		if ct.Source == bots.SourceOrg || strings.HasPrefix(ct.ID, "org:") {
			tag(c, pal, tx("组织"))
		}
		workTag(c, pal, len(running), len(waiting))
		unreadTag(c, pal, ct.Unread)
	}) {
		s.openBot(ct)
	}
}

// botWork is a bot's cards that are still going: the ones waiting on the
// user (their executors' requests too, boardItems), and the ones at work. A card counts wherever it is listed, a
// workspace's among them: it is the bot's work all the same.
func (s *Shell) botWork(ct app.Contact) (waiting, running []app.BoardItem) {
	for _, it := range s.boardItems() {
		if it.ReadOnly || it.Assignee != ct.ID || (it.Home != "" && ct.Home != it.Home) {
			continue
		}
		switch m, _ := itemMark(it); m {
		case markWait:
			waiting = append(waiting, it)
		case markRun:
			running = append(running, it)
		}
	}
	return waiting, running
}

// botQueued is the cards given to a bot that it has not taken up yet: a
// task just handed to it shows in its hands at once.
func (s *Shell) botQueued(ct app.Contact) []app.BoardItem {
	var out []app.BoardItem
	for _, it := range s.bots.board {
		if !it.ReadOnly && it.Assignee == ct.ID && (it.Home == "" || ct.Home == it.Home) && it.State == board.Queued {
			out = append(out, it)
		}
	}
	return out
}

// workTag is how much of a bot's work is going, at the end of its row: 等你
// while one of its cards waits on the user (what needs the user comes
// first), else how many are at work. Nothing while it has none.
func workTag(c *ui.Context, pal *palette, running, waiting int) {
	switch {
	case waiting > 0:
		ui.Text(c, tx(wordWaits)).FontSize(11).FontWeight(500).TextColor(markColor(c, pal, markWait)).Shrink(0)
	case running > 0:
		ui.Text(c, fmt.Sprintf("%d %s", running, tx(wordAtWork))).FontSize(11).FontWeight(500).
			FontFeatures("tnum").TextColor(markColor(c, pal, markRun)).Shrink(0)
	}
}

// botDoing is 正在做 over a bot's conversation: the cards it has still
// going, those waiting on the user first, each as the task page lists it.
// Nothing is drawn while it has none.
func (s *Shell) botDoing(c *ui.Context, pal *palette, ct app.Contact) {
	waiting, running := s.botWork(ct)
	cards := append(append([]app.BoardItem{}, waiting...), running...)
	if len(cards) == 0 {
		return
	}
	t := c.Theme()
	ui.Column(c).Key("doing").Shrink(0).Padding(0, 32).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Width(pal.chatW()).MaxWidthPercent(100).Gap(8).Padding(16, 0, 0).Children(func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Padding(0, 2).Children(func() {
				ui.Text(c, tx("正在做")).FontSize(13).FontWeight(600)
				ui.Text(c, fmt.Sprint(len(cards))).FontSize(12).FontFeatures("tnum").TextColor(t.TextMuted)
			})
			cardBox(c, pal, cardPlain).Clip().Children(func() {
				// The last row's hairline goes under the box's own edge.
				ui.Column(c).Margin(0, 0, 0, 0).Children(func() {
					for _, it := range cards {
						s.botCardRow(c, pal, it)
					}
				})
			})
		})
	})
}

// botView is a bot's conversation: who it is and what it is doing, the
// messages (its cards with their buttons), and a box to write to it.
func (s *Shell) botView(c *ui.Context, pal *palette) {
	t := c.Theme()
	ct, ok := s.contact(s.page)
	if !ok {
		ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			if s.bots.loading || s.bots.contacts == nil {
				ui.Spinner(c)
				s.loadContacts()
				return
			}
			emptyState(c, tx("联系人不在了"), tx("这个 bot 已经删除，或者它所在的设备不再和这台配对。"), nil)
		})
		return
	}
	if ct.Source == bots.SourceLocalAgent {
		s.localAgentView(c, pal, ct)
		return
	}
	ch := s.botChatState(s.page)
	if ct.Unread > 0 && !s.bots.marking[s.page] && s.App != nil {
		// What arrives while the conversation is open is read.
		if s.bots.marking == nil {
			s.bots.marking = map[string]bool{}
		}
		s.bots.marking[s.page] = true
		page, home, id := s.page, ct.Home, ct.ID
		go func() {
			err := s.App.MarkBotRead(home, id)
			s.post(func() {
				if err == nil {
					// A failed mark is not tried again until the page reopens.
					delete(s.bots.marking, page)
				}
				s.loadContacts()
			})
		}()
	}
	conv, read := s.bots.convs[s.page]
	if !read {
		s.loadContacts()
	}
	m, presence := contactPresence(ct)
	if s.botTurnRunning(s.botTurnsOf(ct)) && ct.Busy == 0 {
		m, presence = markRun, tx("正在处理")
	}
	s.botLayout(c, pal, ct, ch, head{mark: func() { s.avatarMenu(c, pal, ct) }, title: ct.Name, status: func() { status(c, pal, m, presence) }}, func() { s.botMessageList(c, pal, ct, ch, conv) }, func() {
		if ch.err != "" {
			ui.Text(c, ch.err).FontSize(12.5).TextColor(t.Danger)
		}
		if ct.ID == bots.IndexID {
			// Index's messages go through her own conversation
			// view; nothing is sent from here.
			ui.Text(c, fmt.Sprintf(tx("和 %s 说话在侧栏的卡片里。"), ct.Name)).FontSize(12).TextColor(pal.subtle)
			return
		}
		// Where it wants to run what it hands out is asked here, where the
		// owner asked for the work.
		for i, ask := range s.asksOfBot(ct) {
			s.askCard(c, pal, ask, fmt.Sprint("ask:", i, ask.req.ID), true)
		}
		ch.reader.quoteBar(c, pal, &ch.input)
		s.botComposer(c, pal, ct, ch, &ch.input, "bot:"+ct.Home+"/"+ct.ID, fmt.Sprintf(tx("发给 %s…"), ct.Name), false)
	})
}

// Keep the Bot conversation and Index's plugin inbox on the same review
// and panel layout. Each keeps its own message list, input and actions.
func (s *Shell) botLayout(c *ui.Context, pal *palette, ct app.Contact, ch *botChat, h head, messages, composer func()) {
	work := s.collaboration(ct)
	wide := s.sheetW(c) >= sidePanelW+460
	if wide {
		ch.narrowPanel = false
	}
	rail := ch.rail
	if !wide && !ch.narrowPanel {
		rail = ""
	}
	if rail == "" && wide {
		if ct.ID != bots.IndexID {
			rail = "settings"
		}
		if work.active() {
			rail = "progress"
			ch.rail = rail
		}
	}
	actions := h.actions
	h.actions = func() {
		if ct.ID != bots.IndexID {
			ch.reader.buttons(c, pal)
		}
		// The bot's two panels are one switch: the window's segmented
		// control, the panel shown raised; a press on it folds it away.
		segmentTrack(c, pal, "bot-panels", func() {
			for _, item := range []struct{ id, label string }{{"progress", tx("协作进度")}, {"settings", tx("设定")}} {
				if item.id == "settings" && ct.ID == bots.IndexID {
					continue
				}
				if segment(c, pal, "bot-panel:"+item.id, item.label, item.label, rail == item.id) {
					ch.narrowPanel = !wide
					ch.rail = item.id
					if rail == item.id {
						ch.rail = "closed"
					}
				}
			}
		})
		if actions != nil {
			actions()
		}
	}
	pageHeader(c, pal, h)
	docked := rail == "settings" || rail == "progress" || rail == "detail"
	if !wide && docked {
		ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
			if smallButton(c, btnGhost, tx("返回对话")).AlignSelf(ui.Start).Clicked() {
				ch.closeRail()
			}
			s.botPanel(c, pal, ct, ch, work, rail)
		})
		return
	}
	body := func() {
		if !s.botReview(c, pal, ch, work) {
			messages()
		}
		ui.Column(c).Padding(0, 32, 20).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Width(pal.chatW()).MaxWidthPercent(100).Gap(8).Children(func() {
				s.botAttention(c, pal, ch, work)
				composer()
			})
		})
	}
	if !docked {
		ui.Column(c).Grow(1).MinHeight(0).Children(body)
		return
	}
	// The bot's panel is the window's one docked pane, as files and the
	// task overview are; a card's plan wants more room than its settings,
	// and its diff, two columns, takes room from the conversation.
	width, own, room := &s.bots.paneW, paneOwn(s.bots.paneW), paneRest
	if rail == "detail" {
		width, own = &s.bots.detailW, flowDetailW
		if ch.detail != nil && ch.detail.kind == flowDetailDiff {
			width, own, room = &s.bots.diffW, flowDiffW, flowDiffRoom
		}
		if *width != 0 {
			own = *width
		}
	}
	s.paneDockIn(c, pal, "bot-rail:"+rail, width, own, room, body, func() {
		s.botPanel(c, pal, ct, ch, work, rail)
	})
}

// botComposer is a bot's box: its own page's, and the board's detail of a
// card it holds (compact). A bot decides who and how it runs; the box carries
// the files, names the bot where a task's executor chip stands, and offers the
// one thing that is the owner's to pick, the model it thinks with.
func (s *Shell) botComposer(c *ui.Context, pal *palette, ct app.Contact, ch *botChat, input *string, draft, placeholder string, compact bool) {
	picks := s.picksModel(ct)
	s.botSlashMenu(c, pal, ct, input)
	composerCard(c, pal, composerSpec{
		editor: s.chatEditor(nil, nil, &ch.editor, func() []chatLine { return botLines(s.bots.convs[botPage(ct.Home, ct.ID)]) }),
		input:  input, draft: draft, placeholder: placeholder, lines: 1,
		busy: ch.sending, disabled: ct.Status == "disabled", compact: compact,
		files: s.draftFiles(input),
		history: func() []string {
			// The bot conversation's own words, for the box's prediction.
			var out []string
			for _, m := range s.bots.convs[botPage(ct.Home, ct.ID)].Messages {
				if m.From == "me" && strings.TrimSpace(m.Text) != "" {
					out = append(out, m.Text)
				}
			}
			return out
		},
		send: func(text string) {
			full, err := s.withAttachments(input, text)
			if err != nil {
				setDraft(input, text)
				ch.err = tx(err.Error())
				return
			}
			// An answer typed under a request goes back to the conversation,
			// where the bot's reply comes.
			ch.review = nil
			s.sendBot(ct, ch, full)
		},
		lead: func(fit composerFit) {
			b := composerSquare(c, pal, icPlus, tx("加到这条消息"))
			b.PopoverMenuButton(func(mn *ui.Menu) {
				if s.canAttach() && mn.Item(tx("添加附件…")).Chosen() {
					s.pickAttachments(input)
				}
				visualMenu(mn, input)
			})
			s.pendingAttachments(c, pal, input)
			lockedRun(c, pal, fit, ct.Name,
				fmt.Sprintf(tx("这条消息交给「%s」：它按自己的设定跑，执行者和权限都在它的设定里"), ct.Name),
				func() { s.botFace(c, ct, 16) })
		},
		trail: func(fit composerFit) {
			if picks {
				s.botModelChip(c, pal, ct, ch, fit)
			}
		},
	})
}

// botRail is a bot's settings in its page's pane: what it is set to do and
// with what, the work it has in hand, and the way to give it a schedule.
func (s *Shell) botRail(c *ui.Context, pal *palette, ct app.Contact, ch *botChat) {
	prof := s.bots.profiles[ct.Home+"/"+ct.ID]
	waiting, running := s.botWork(ct)
	paneHead(c, pal, paneSpec{title: fmt.Sprintf(tx("%s 的设定"), ct.Name), closeLabel: tx("收起设定"), close: func() {
		ch.rail = "closed"
	}})
	paneBody(c, "bot-settings-body", 4, func() {
		if prof.CanAutomate && s.App != nil && !s.isRemote() && s.manageable(ct) && smallButton(c, btnSecondary, tx("编辑设定与记忆")).Clicked() {
			s.openBotEditor(ct)
		}
		railRow(c, pal, tx("负责"), ct.Signature)
		railRow(c, pal, tx("设备"), deviceTitle(ct.HomeName))
		if s.picksModel(ct) {
			s.railModelRow(c, pal, ct, ch)
		}
		if prof.Runtime != "" {
			railRowTip(c, pal, tx("执行者"), s.panelExecutorLabel(prof.Runtime), tx(tipExecutor))
		}
		if prof.CanAutomate {
			s.railExecutors(c, pal, ct, prof, ch)
		} else if len(prof.Executors) > 0 {
			var names []string
			for _, e := range prof.Executors {
				names = append(names, s.panelExecutorLabel(e))
			}
			railRowTip(c, pal, tx("可交给"), strings.Join(names, "、"), tx(tipDelegates))
		}
		if len(prof.Skills) > 0 {
			// The skills it brought are counted, not named: their
			// names are the folders they live in, which say nothing
			// to the person reading the panel.
			railRow(c, pal, tx("技能"), fmt.Sprintf(tx("%d 个"), len(prof.Skills)))
		}
		if len(prof.Plugins) > 0 {
			var names []string
			for _, p := range prof.Plugins {
				names = append(names, s.packageTitle(p))
			}
			railRow(c, pal, tx("插件"), strings.Join(names, "、"))
		}
		if len(prof.OrgIssues) > 0 {
			railRow(c, pal, tx("可接组织代码 Issue"), orgIssuesText(prof.OrgIssues, prof.OrgIssuesOn))
		}
		cards := append(append(append([]app.BoardItem{}, waiting...), running...), s.botQueued(ct)...)
		if len(cards) > 0 {
			ui.Box(c).Height(1).Background(pal.hairline).Margin(8, 0)
			railGroup(c, pal, tx("手上的任务"))
			for _, it := range cards {
				s.railCardRow(c, pal, ct, it)
			}
		}
		ui.Box(c).Height(1).Background(pal.hairline).Margin(8, 0)
		railGroup(c, pal, tx("自动化"))
		var sched []bots.Trigger
		for _, tr := range prof.Triggers {
			if tr.Kind == "schedule" {
				sched = append(sched, tr)
			}
		}
		for _, tr := range sched {
			railRow(c, pal, tx("定时"), cronText(tr.Cron, tr.TZ)+" · "+tr.Card)
		}
		if prof.CanAutomate {
			if s.bots.auto.open {
				s.botAutomationForm(c, pal, ct)
			} else if usableButton(c, btnSecondary, tx("给它加自动化"), true).Clicked() {
				s.bots.auto = botAutomation{open: true, at: "09:00"}
			}
		}
		s.botShareRail(c, pal, ct)
		s.botRemovalRail(c, pal, ct)
	})
}

// railModelRow is the 模型 line of a bot's settings: the same words its chip
// under the box shows, opening the same panel (one state for both).
func (s *Shell) railModelRow(c *ui.Context, pal *palette, ct app.Contact, ch *botChat) {
	t := c.Theme()
	_, picked, cur, curModel := s.botModel(ct, ch)
	row := reach(ui.Row(c).Key("rail:model"), 20).Gap(8).AlignItems(ui.Center).Cursor(ui.CursorPointer).
		Focusable().Label(tx("模型：") + s.modelTitle(curModel)).Radius(radM)
	if row.Hovered() {
		row.Background(pal.hover)
	}
	row.Children(func() {
		ui.Text(c, tx("模型")).FontSize(12).TextColor(pal.subtle).Width(40).Shrink(0)
		ui.Row(c).Gap(4).AlignItems(ui.Center).Grow(1).MinWidth(0).Children(func() {
			ui.Text(c, s.modelTitle(curModel)).FontSize(12).TextColor(t.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			if !picked {
				ui.Text(c, tx("默认")).FontSize(10.5).TextColor(pal.subtle).Padding(2, 4).Radius(radS).Background(pal.hover).Shrink(0)
			}
			ui.Icon(c, icChevron).Size(11, 11).TextColor(pal.subtle).Shrink(0)
		})
	})
	if row.Clicked() {
		ch.modelRail = !ch.modelRail
		ch.modelChip = false
	}
	ui.PopoverBase(c, row, &ch.modelRail, func(panel ui.Element) {
		floatSurface(c, pal, panel.AttachTo(row, ui.AnchorBottomLeft, ui.AnchorTopLeft).Margin(4, 0, 0, 0).Width(312).Padding(4))
		s.botModelPanel(c, pal, ct, ch, cur, curModel, !picked, s.defaultModelName())
	})
}

// railExecutors shows only what the owner has granted. Bot IDs and runtime
// kinds have separate namespaces (a Codex contact can coexist with Codex).
func (s *Shell) railExecutors(c *ui.Context, pal *palette, ct app.Contact, prof app.BotProfile, ch *botChat) {
	ui.Row(c).Gap(8).AlignItems(ui.Start).Children(func() {
		ui.Text(c, tx("可交给")).FontSize(12).TextColor(pal.subtle).Width(40).Shrink(0).Padding(4, 0).Tooltip(tx(tipDelegates))
		ui.Row(c).Wrap().Gap(4).Grow(1).MinWidth(0).Children(func() {
			// A bot is told from a runtime of the same name by its picture,
			// not by a word in front of its name.
			remove := func(key, name string, face func(), ready bool) bool {
				label := tx("移除 ") + name
				chip := chipButton(c, pal, key, label, ready).MaxWidth(sidePanelW - 80).Tooltip(label)
				chip.Children(func() {
					if face != nil {
						face()
					}
					ui.Text(c, name).FontSize(12).SingleLine().Ellipsis("…").MinWidth(0)
					ui.Icon(c, icX).Size(11, 11).TextColor(pal.subtle).Shrink(0)
				})
				return chip.Clicked() && !ch.savingAccess
			}
			for _, id := range ct.Assign {
				target, ok := s.contact(botPage(ct.Home, id))
				name, ready := target.Name, ok && target.Status != "disabled"
				if id == "*" {
					name, ready = tx("全部"), true
				} else if !ok {
					name = id + tx("（不可用）")
				}
				var face func()
				if ok {
					face = func() { s.botFace(c, target, 16) }
				}
				if remove("bot:"+id, name, face, ready) {
					s.changeBotAccess(ch, func() (bots.Bot, error) { return s.App.SetBotAssignee(ct.ID, id, false) })
				}
			}
			// Every executor the bot is given sits in this one row, ready or
			// not, so the card that names one and this list never disagree.
			for _, k := range prof.Executors {
				if s.isRuntimeReady(k) {
					if remove("runtime:"+k, s.panelExecutorLabel(k), nil, true) {
						s.removeBotExecutor(ct, prof, ch, k)
					}
				} else if s.railMissingExecutor(c, pal, k) && !ch.savingAccess {
					s.removeBotExecutor(ct, prof, ch, k)
				}
			}
			if ch.savingAccess {
				ui.Spinner(c).Size(14, 14).TextColor(pal.subtle)
				return
			}
			add := chipButton(c, pal, "add-access", tx("添加 Bot 或运行时"), false)
			add.Children(func() {
				ui.Icon(c, icPlus).Size(12, 12).TextColor(pal.subtle)
				ui.Text(c, tx("添加")).FontSize(12)
			})
			add.PopoverMenuButton(func(m *ui.Menu) { s.botAccessMenu(m, ct, prof, ch) })
		})
	})
}

func (s *Shell) removeBotExecutor(ct app.Contact, prof app.BotProfile, ch *botChat, k string) {
	next := slices.DeleteFunc(slices.Clone(prof.Executors), func(e string) bool { return e == k })
	s.changeBotAccess(ch, func() (bots.Bot, error) { return s.App.SetBotExecutors(ct.ID, next) })
}

// The brain only receives the other personal bots on this device. Each
// runtime is keyed by its exact registered kind, including native modes.
func (s *Shell) botAccessMenu(m *ui.Menu, ct app.Contact, prof app.BotProfile, ch *botChat) {
	m.Item(tx("可交给的 Bot")).Disabled(true)
	hasBot := false
	for _, other := range s.otherContacts() {
		if other.Home != ct.Home || other.ID == ct.ID || other.Source == bots.SourceOrg ||
			other.Status == "disabled" || slices.Contains(ct.Assign, "*") || slices.Contains(ct.Assign, other.ID) {
			continue
		}
		hasBot = true
		if m.Item(other.Name).Chosen() {
			s.changeBotAccess(ch, func() (bots.Bot, error) { return s.App.SetBotAssignee(ct.ID, other.ID, true) })
		}
	}
	if !hasBot {
		m.Item(tx("暂无其他 Bot")).Disabled(true)
	}
	m.Separator()
	m.Item(tx("运行时")).Disabled(true)
	for _, rt := range s.readyRuntimes() {
		if slices.Contains(prof.Executors, rt.Kind) {
			continue
		}
		if m.Item(s.runtimeTitle(rt.Kind)).Chosen() {
			next := append(slices.Clone(prof.Executors), rt.Kind)
			s.changeBotAccess(ch, func() (bots.Bot, error) { return s.App.SetBotExecutors(ct.ID, next) })
		}
	}
	if m.Item(tx("运行时设置…")).Chosen() {
		s.page, s.prefs.tab = PageSettings, tabAgents
		s.setSectionOpen("agents:runtimes", true)
	}
}

// Both edits write the same bot.json. Keep them in order and refresh the
// contact and profile together, including after a failed save.
func (s *Shell) changeBotAccess(ch *botChat, save func() (bots.Bot, error)) {
	ch.savingAccess = true
	go func() {
		b, err := save()
		s.post(func() {
			ch.savingAccess = false
			if err != nil {
				s.notice = tx("没改成：") + describe(err)
			} else {
				// A second edit may precede the asynchronous contact refresh.
				key := b.Home + "/" + b.ID
				if p, ok := s.bots.profiles[key]; ok {
					p.Executors = b.Hands.Executors
					s.bots.profiles[key] = p
				}
				for i, ct := range s.bots.contacts {
					if ct.Home == b.Home && ct.ID == b.ID {
						s.bots.contacts[i].Assign = b.Permissions.Assign
						break
					}
				}
			}
			s.loadContacts()
		})
	}()
}

// railMissingExecutor is an executor the bot is given that this device has
// not got: a chip in the waiting tone beside the ready ones, saying what is
// missing and the way to drop it. A plugin that is there but not ready
// links to its settings; one not installed leaves the install to the card
// in the conversation that asks for it, the one place that offers it.
func (s *Shell) railMissingExecutor(c *ui.Context, pal *palette, kind string) bool {
	t := c.Theme()
	base := strings.TrimSuffix(kind, "-native")
	state, word := tx("未安装"), ""
	if _, ok := s.runtimePlugin(base); ok {
		state, word = tx("未就绪"), tx("设置")
	}
	name := s.panelExecutorLabel(kind)
	if base != kind {
		name = strings.TrimSuffix(s.panelExecutorLabel(base), runtimeModeSuffix("managed")) + runtimeModeSuffix("native")
	}
	remove := false
	ink := inkOn(t, pal.waiting, pal.content)
	ui.Row(c).Key("missing:"+kind).Height(btnS.h).Padding(0, 4, 0, 8).Gap(4).AlignItems(ui.Center).Radius(radM).
		Border(1, pal.waitEdge).Background(pal.waitFill).MaxWidth(sidePanelW - 48).Children(func() {
		ui.Icon(c, icAlert).Size(11, 11).TextColor(ink).Shrink(0)
		ui.Text(c, name).FontSize(12).SingleLine().Ellipsis("…").MinWidth(0)
		ui.Text(c, state).FontSize(12).TextColor(ink).Shrink(0)
		if word != "" {
			railInlineLink(c, pal, "install:"+kind, word, func() { s.railInstallExecutor(base) })
		}
		remove = smallIconButton(c, pal, icX, tx("移除 ")+name).Clicked()
	})
	return remove
}

// railInlineLink is a word in a bot's rail that does something, said as a
// link: no frame, no fill, the accent ink and a hand cursor, so it never
// reads as one more button between the rows.
func railInlineLink(c *ui.Context, pal *palette, key any, label string, on func()) {
	t := c.Theme()
	e := reach(ui.Row(c).Key(key), 20).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().Label(label).Shrink(0)
	e.Children(func() {
		ui.Text(c, label).FontSize(12).FontWeight(550).TextColor(t.Accent)
	})
	if e.Clicked() {
		on()
	}
}

// railInstallExecutor installs an executor the bot's settings name, from the
// one button the runtime's own settings page offers; a runtime whose page has
// nothing to press takes the user to the place that sets it up instead.
func (s *Shell) railInstallExecutor(kind string) {
	r, ok := s.runtimePlugin(kind)
	if !ok {
		s.page, s.prefs.tab = PageSettings, tabAgents
		return
	}
	pages := s.contributions(r.Name, "settings_page")
	if pageID, btnID, form, has := s.runtimeInstallAction(r.Name, pages); has {
		s.submitWithTimeout(r.Name, pageID, form, btnID, runtimeInstallTimeout)
		return
	}
	s.openPluginFrom(r.Name, PageSettings, tabAgents, "Agent")
}

// railGroup is a heading inside a bot's rail: the work it has, its
// schedules. One step under the rail's own title and above its rows.
func railGroup(c *ui.Context, pal *palette, label string) {
	ui.Text(c, label).FontSize(11).FontWeight(600).TextColor(pal.subtle).Padding(2, 0, 2)
}

// railRow is one line of a bot's settings: what it is, and what it says.
func railRow(c *ui.Context, pal *palette, label, value string) {
	railRowTip(c, pal, label, value, "")
}

// The panel's two words are the app's own (设置 › 执行者); what they mean
// waits on the word, not in a paragraph under the rows.
const (
	tipExecutor  = "替它干活的程序"
	tipDelegates = "它能把活交给的 Bot 和执行者"
)

// railRowTip is railRow with the label's meaning on the label.
func railRowTip(c *ui.Context, pal *palette, label, value, tip string) {
	if strings.TrimSpace(value) == "" {
		return
	}
	ui.Row(c).Gap(8).AlignItems(ui.Start).Children(func() {
		l := ui.Text(c, label).FontSize(12).TextColor(pal.subtle).Width(40).Shrink(0)
		if tip != "" {
			l.Tooltip(tip)
		}
		ui.Text(c, value).FontSize(12).TextColor(c.Theme().Text).Grow(1).MinWidth(0).LineHeight(1.5)
	})
}

// railCardRow is one of a bot's cards on its page: how it is going and what
// it is about.
func (s *Shell) railCardRow(c *ui.Context, pal *palette, ct app.Contact, it app.BoardItem) {
	t := c.Theme()
	r := reach(ui.Row(c).Key("rail:"+it.ID), 20).Gap(8).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().Label(it.Title).Radius(6)
	if r.Hovered() {
		r.Background(pal.hover)
	}
	r.Children(func() {
		m, word := itemMark(it)
		stateMark(c, pal, m)
		ui.Text(c, it.Title).FontSize(12).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		ui.Text(c, word).FontSize(10.5).TextColor(t.TextMuted).Shrink(0)
	})
	if r.Clicked() {
		s.openBot(ct)
	}
}

// cronText is a trigger's cron in words: 每天 09:00, 工作日 09:00.
func cronText(cron, tz string) string {
	f := strings.Fields(cron)
	if len(f) != 5 {
		return cron
	}
	at := f[1] + ":" + f[0]
	if len(f[1]) == 1 {
		at = "0" + f[1] + ":" + f[0]
	}
	if len(f[0]) == 1 {
		at = "0" + at
	}
	switch {
	case f[4] == "1-5":
		return tx("工作日 ") + at
	case f[2] == "*" && f[3] == "*" && f[4] == "*":
		return tx("每天 ") + at
	}
	return cron
}

// botAutomationForm is the small form a bot's page opens to give it a
// schedule: what to do, every day or every working day, at a time.
func (s *Shell) botAutomationForm(c *ui.Context, pal *palette, ct app.Contact) {
	t := c.Theme()
	form := &s.bots.auto
	cardBox(c, pal, cardPlain).Gap(8).Padding(12, 12).Children(func() {
		ui.Text(c, tx("交给 ")+ct.Name).FontSize(12).FontWeight(600)
		textField(c, pal, &form.what, btnM, !form.busy).Placeholder(tx("做什么，比如：查昨天新开的 PR"))
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			days := chipButton(c, pal, "auto-daily", tx("每天"), !form.weekday)
			days.Children(func() { ui.Text(c, tx("每天")).FontSize(12) })
			if days.Clicked() {
				form.weekday = false
			}
			week := chipButton(c, pal, "auto-work", tx("工作日"), form.weekday)
			week.Children(func() { ui.Text(c, tx("工作日")).FontSize(12) })
			if week.Clicked() {
				form.weekday = true
			}
			textField(c, pal, &form.at, btnS, !form.busy).Width(72)
		})
		if form.err != "" {
			ui.Text(c, form.err).FontSize(11.5).TextColor(t.Danger)
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if usableButton(c, btnPrimary, tx("保存"), !form.busy).Clicked() && !form.busy {
				s.addBotAutomation(ct)
			}
			if usableButton(c, btnSecondary, tx("取消"), !form.busy).Clicked() && !form.busy {
				*form = botAutomation{}
			}
			if form.busy {
				ui.Spinner(c)
			}
		})
	})
}

// addBotAutomation writes the form's schedule trigger to the bot's bot.json.
func (s *Shell) addBotAutomation(ct app.Contact) {
	form := &s.bots.auto
	what := strings.TrimSpace(form.what)
	if what == "" {
		form.err = tx("写一句要它做什么。")
		return
	}
	cron, err := scheduleCron(form.at, form.weekday)
	if err != nil {
		form.err = tx(err.Error())
		return
	}
	form.busy, form.err = true, ""
	tr := bots.Trigger{Kind: "schedule", Cron: cron, Card: what}
	go func() {
		_, err := s.App.AddBotTrigger(ct.ID, tr)
		s.post(func() {
			form.busy = false
			if err != nil {
				form.err = describe(err)
				return
			}
			*form = botAutomation{}
			s.loadContacts()
		})
	}()
}

// scheduleCron turns 09:00 (and whether it is working days) into a cron.
func scheduleCron(at string, weekday bool) (string, error) {
	parts := strings.Split(strings.TrimSpace(at), ":")
	if len(parts) != 2 {
		return "", errors.New(tx("时间写成 09:00 这样。"))
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return "", errors.New(tx("时间写成 00:00 到 23:59 之间。"))
	}
	if weekday {
		return fmt.Sprintf("%d %d * * 1-5", m, h), nil
	}
	return fmt.Sprintf("%d %d * * *", m, h), nil
}

// botMessageList is the virtualized list of a bot's conversation: it builds
// only the messages in view (plus a small overscan), follows the end as new
// replies arrive, and keeps the user's place while scrolled up.
func (s *Shell) botMessageList(c *ui.Context, pal *palette, ct app.Contact, ch *botChat, conv bots.Conversation) {
	ch.reader.bar(c, pal, true, func() []chatLine { return botLines(conv) })
	msgs := conv.Messages
	introCount := 0
	if len(msgs) == 0 {
		introCount = 1
	}
	// A question is answered once the owner wrote after it.
	lastMe := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].From == "me" {
			lastMe = i
			break
		}
	}
	live := s.liveDraft(ct)
	liveCount := 0
	if live != nil {
		liveCount = 1
	}
	var drafts []bots.Page
	if isMaker(ct) && (s.App == nil || ct.Home == s.App.Identity.ID) && !botUnanswered(msgs) {
		// What this device's Loom made waits here for the owner's yes; a
		// paired device's Loom keeps its own. Mid-interview nothing is made
		// yet: while Loom's question stands unanswered, no result card.
		drafts = s.bots.drafts
	}

	// What the bot did stands between the messages it was done between. A
	// reply being written says by itself that the bot is at work.
	said := make([]botSaid, len(msgs))
	for i, m := range msgs {
		said[i] = botSaid{m.TS, m.From == "me"}
	}
	groups := s.botStepGroups(s.botTurnsOf(ct), said, live != nil)

	// The lines about one piece of work (its plan, its device, each
	// executor started, its delivery) are one card where the latest of them
	// stands.
	flows, flowOf := s.botFlows(ct, msgs)

	type listRow struct {
		msg   int
		steps *botStepGroup
		flow  *botFlow
	}
	rows := make([]listRow, 0, len(msgs)+len(groups))
	for i, g := 0, 0; i <= len(msgs); i++ {
		for ; g < len(groups) && groups[g].slot == i; g++ {
			rows = append(rows, listRow{steps: &groups[g]})
		}
		if i >= len(msgs) {
			continue
		}
		if f := flowOf[i]; f >= 0 {
			if flows[f].last == i {
				rows = append(rows, listRow{msg: i, flow: &flows[f]})
			}
			continue
		}
		rows = append(rows, listRow{msg: i})
	}

	msgStart := introCount
	liveStart := msgStart + len(rows)
	draftStart := liveStart + liveCount
	total := draftStart + len(drafts)

	rowKey := func(i int) any {
		switch {
		case i < msgStart:
			return "intro"
		case i < liveStart:
			row := rows[i-msgStart]
			if row.steps != nil {
				return row.steps.key()
			}
			if row.flow != nil {
				return "flow:" + row.flow.card.ID
			}
			if id := msgs[row.msg].ID; id != "" {
				return "msg:" + id
			}
			return row.msg
		case i < draftStart:
			return "live"
		default:
			return "draft:" + drafts[i-draftStart].Draft
		}
	}

	if ch.reader.reveal {
		for i, row := range rows {
			if row.steps == nil && row.flow == nil && botLineID(msgs[row.msg], row.msg) == ch.reader.target {
				ch.list.ScrollIntoView(i + msgStart)
				if !ch.reader.finding {
					ch.reader.reveal = false
				}
				break
			}
		}
	}
	ui.List(c.Key(s.page), &ch.list, total).
		Grow(1).
		Padding(28, 32, 32).
		Gap(16).
		ItemKey(rowKey).
		Rows(func(r ui.ListRow) {
			rc := r.Context
			i := r.Index
			ui.Column(rc).AlignItems(ui.Center).Children(func() {
				ui.Column(rc).Width(pal.chatW()).MaxWidthPercent(100).Children(func() {
					switch {
					case i < msgStart:
						s.botIntro(rc, pal, ct, total == msgStart)
					case i < liveStart:
						row := rows[i-msgStart]
						if row.steps != nil {
							s.botSteps(rc, pal, row.steps)
							return
						}
						if row.flow != nil {
							s.botFlowCard(rc, pal, ct, ch, row.flow, rowKey(i))
							return
						}
						mi := row.msg
						answered := mi < lastMe
						if msgs[mi].From == "me" && !answered {
							// The owner's last word still counts as on its way
							// only while the bot has said nothing after it.
							answered = botAnswered(msgs, mi)
						}
						id := botLineID(msgs[mi], mi)
						if msgs[mi].From == "me" && ch.reader.showHit(rc, id) || msgs[mi].From != "me" && ch.reader.markdownHit(rc, id, pal.reply) {
							return
						}
						s.botMessage(rc, pal, ct, ch, msgs[mi], rowKey(i), answered)
					case i < draftStart:
						s.draftReply(rc, pal, ct, live)
					default:
						s.draftPage(rc, pal, drafts[i-draftStart])
					}
				})
			})
		})
}

// botAnswered reports whether the bot said something after message i.
func botAnswered(msgs []bots.Message, i int) bool {
	for j := i + 1; j < len(msgs); j++ {
		if msgs[j].From != "me" {
			return true
		}
	}
	return false
}

// botUnanswered reports whether the bot's last word asks the owner something
// that has not been answered: an interview question, an offer to go on. A
// draft made before the interview ends waits for the answer.
func botUnanswered(msgs []bots.Message) bool {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].From == "me" {
			return false
		}
		return botAsks(msgs[i])
	}
	return false
}

// botAsks reports whether a message of the bot's asks the owner to choose.
func botAsks(m bots.Message) bool {
	if m.Kind == "question" {
		return true
	}
	if len(m.Card) == 0 {
		return false
	}
	var c struct {
		Kind string `json:"kind"`
	}
	return json.Unmarshal(m.Card, &c) == nil && c.Kind == "choice"
}

// botIntro is shown in an empty bot conversation before any messages exist.
// Alone, it stands as the new-task page's opening does: centered on the
// column and lowered toward the middle of the page, so the page above the
// composer is one composition rather than a corner of words and a field of
// paper.
func (s *Shell) botIntro(c *ui.Context, pal *palette, ct app.Contact, alone bool) {
	col := ui.Column(c).Key("intro").Padding(32, 0, 8).Gap(8)
	if alone {
		_, h := c.Size()
		col.Padding(max(32, (h-560)/3), 0, 8).AlignItems(ui.Center)
	}
	col.Children(func() {
		s.botFace(c, ct, 44)
		openingTitle(c, ct.Name)
		if ct.Signature != "" {
			body := openingBody(c, ct.Signature)
			if alone {
				body.TextAlign(ui.Center)
			}
		}
		where := fmt.Sprintf(tx("运行在「%s」"), deviceTitle(ct.HomeName))
		if ct.Source == bots.SourceFirstParty {
			where = tx("Alcove 自带 · ") + where
		} else if ct.Source == bots.SourceLocalAgent {
			where = tx("本机 Agent · ") + where
		}
		ui.Text(c, where).FontSize(12.5).TextColor(pal.subtle)
		ui.Text(c, tx("在下面给它发消息，它接的活会出现在「看板」里。")).FontSize(12.5).TextColor(pal.subtle)
	})
}

// botMarkdown is how a bot's conversation renders its markdown.
func (s *Shell) botMarkdown(pal *palette, ch *botChat) *markdown.Options {
	if ch.md == nil || ch.md.Theme != pal.md.Theme {
		ch.md = &markdown.Options{Theme: pal.md.Theme, OnLink: pal.md.OnLink, Code: s.replyBlocks(pal, func() *string { return &ch.input }, false)}
	}
	ch.md.Block = pal.md.Block
	return ch.md
}

// botMessage is one line of a bot's conversation: the owner's on the
// right, the bot's as text or a card.
func (s *Shell) botMessage(c *ui.Context, pal *palette, ct app.Contact, ch *botChat, msg bots.Message, key any, answered bool) {
	t := c.Theme()
	if msg.From == "me" {
		bubble := ui.Column(c).Key(key).Gap(4).AlignItems(ui.End).Selectable()
		ch.reader.capture(bubble)
		bubble.Children(func() {
			// design-value: 气泡: 圆角按气泡的高度取
			chatText(c, pal, msg.Text, true).Padding(8, 16).Radius(14).Background(pal.userMsg).MaxWidth(540)
			// Only a message the bot has not answered is still on its way;
			// a reply under it settles the line.
			if msg.Status == "queued" && !answered {
				ui.Text(c, tx("排队中，还没送到它那里")).FontSize(12).TextColor(t.TextMuted)
			}
		})
		return
	}
	md := s.botMarkdown(pal, ch)
	if len(msg.Card) == 0 {
		ui.Column(c).Key(key).Children(func() {
			if s.localReceipt(ct, msg) && s.dispatchReceipt(c, pal, dailySource, msg.ID, msg.Text, msg.TS) {
				return
			}
			ch.reader.capture(markdown.View(c, openUIMessage(msg.Text, false), md))
		})
		return
	}
	var choice struct {
		Kind    string   `json:"kind"`
		Options []string `json:"options"`
		Round   int      `json:"round"`
		Of      int      `json:"of"`
	}
	if json.Unmarshal(msg.Card, &choice) == nil && choice.Kind == "choice" {
		s.choiceCard(c, pal, ct, ch, msg, choice.Options, choice.Round, choice.Of, key, answered)
		return
	}
	var cd card
	json.Unmarshal(msg.Card, &cd)
	cardBox(c, pal, cardPlain).Key(key).Gap(8).Padding(12, 16).Children(func() {
		if cd.Title != "" {
			ui.Text(c, cd.Title).FontSize(13.5).Bold()
		}
		if cd.Body != "" {
			markdown.View(c, openUIMessage(cd.Body, false), md)
		}
		if cd.Title == "" && cd.Body == "" && msg.Text != "" {
			// A card that carries no text of its own (Loom's add-contact,
			// whose trial evidence is the message): the message is it.
			markdown.View(c, openUIMessage(msg.Text, false), md)
		}
		if len(cd.Actions) == 0 {
			return
		}
		// A card that names an executor this device has not got says so
		// where its buttons are, and cannot start until it is installed:
		// installing takes the start's place, which comes back once it is.
		missing := s.cardMissingExecutors(ct, cd.Title+"\n"+cd.Body)
		for _, k := range missing {
			ui.Text(c, fmt.Sprintf(tx("这台设备还没装 %s，装好才能开始"), s.panelExecutorLabel(k))).FontSize(12).TextColor(t.TextMuted)
		}
		busy := ch.busy[msg.ID]
		ui.Row(c).Gap(8).Padding(4, 0, 0).AlignItems(ui.Center).Children(func() {
			for _, k := range missing {
				if pushButton(c, btnPrimary, btnM, tx("安装 ")+s.panelExecutorLabel(k), true, tintNone).Key("card-install:" + k).Clicked() {
					s.railInstallExecutor(k)
				}
			}
			for _, a := range cd.Actions {
				// The start stands where the install is until there is
				// something to start with: not a grey button between them.
				if len(missing) > 0 && a.Style == "primary" {
					continue
				}
				usable := !busy
				if chatCardButton(c, a.Style, a.Label, usable).Key(a.ID).Clicked() && usable {
					s.botCardAction(ct, ch, msg.ID, a.ID)
				}
			}
			if busy {
				ui.Spinner(c)
			}
		})
	})
}

// cardMissingExecutors are the executors a card's own words name that this
// device has not got: the card says it runs on Claude Code, so the card is
// where the installing has to be said.
func (s *Shell) cardMissingExecutors(ct app.Contact, words string) []string {
	prof, ok := s.bots.profiles[ct.Home+"/"+ct.ID]
	if !ok {
		return nil
	}
	var out []string
	for _, k := range prof.Executors {
		if s.runtimeKindReady(k) {
			continue
		}
		if name := s.panelExecutorLabel(k); name != "" && strings.Contains(words, name) {
			out = append(out, k)
		}
	}
	return out
}

// sendBot sends text to a contact; the message shows once the app has it.
func (s *Shell) sendBot(ct app.Contact, ch *botChat, text string) {
	if strings.TrimSpace(text) == "" || ch.sending {
		return
	}
	ch.sending, ch.err = true, ""
	ch.list.ScrollToEnd()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_, err := s.App.SendToBot(ctx, ct.Home, ct.ID, text)
		s.post(func() {
			ch.sending = false
			if err != nil {
				ch.err = tx("没发出去：") + err.Error()
				if ch.input == "" {
					setDraft(&ch.input, text) // the box cleared it on send
				}
				return
			}
			s.loadContacts()
		})
	}()
}

// botCardAction sends a card's button to the bot's brain.
func (s *Shell) botCardAction(ct app.Contact, ch *botChat, msgID, action string) {
	ch.busy[msgID], ch.err = true, ""
	go func() {
		err := s.App.BotCardAction(context.Background(), ct.Home, ct.ID, msgID, action)
		s.post(func() {
			delete(ch.busy, msgID)
			if err != nil {
				ch.err = tx(err.Error())
			}
			s.loadContacts()
		})
	}()
}

// choiceCard is a bot's question with options to pick (Loom's interview,
// its spec's 按这个做): the question, and a button per option that sends
// it as the owner's answer. Answered, the buttons rest.
func (s *Shell) choiceCard(c *ui.Context, pal *palette, ct app.Contact, ch *botChat, msg bots.Message, options []string, round, of int, key any, answered bool) {
	text := stripStepPrefix(msg.Text)
	// The text lists the options numbered, for where no buttons are drawn.
	lines := strings.Split(text, "\n")
	for len(lines) > 0 && len(options) > 0 {
		last := strings.TrimSpace(lines[len(lines)-1])
		if last == "" || strings.HasSuffix(last, ". "+options[len(options)-1]) || numberedOption(last, options) {
			lines = lines[:len(lines)-1]
			continue
		}
		break
	}
	text = strings.Join(lines, "\n")
	cardBox(c, pal, cardPlain).Key(key).Gap(8).Padding(12, 16).Children(func() {
		// Where the bot asks in several rounds, the bar says which one this
		// is: a question does not carry （1/5） in its words.
		if of > 1 && round > 0 {
			stepBar(c, pal, round, of)
		}
		markdown.View(c, text, pal.md)
		if len(options) == 0 {
			return
		}
		ui.Row(c).Gap(8).Wrap().Children(func() {
			for i, o := range options {
				style := ""
				if i == 0 && o == bots.ConfirmWords {
					style = "primary"
				}
				if cardButton(c, style, o, !(answered || ch.sending)).Key(i).Clicked() && !answered && !ch.sending {
					s.sendBot(ct, ch, o)
				}
			}
		})
		if !answered {
			ui.Text(c, tx("点一个，或者在下面直接说。")).FontSize(12).TextColor(pal.subtle)
		}
	})
}

// stepPrefix is a round the bot numbers in its own words, as bots that ask
// in several rounds do: （1/5）, (2/5).
var stepPrefix = regexp.MustCompile(`^\s*[（(]\s*\d+\s*/\s*\d+\s*[)）]\s*`)

// stripStepPrefix takes that number off the text: the step bar says it.
func stripStepPrefix(text string) string {
	return stepPrefix.ReplaceAllString(text, "")
}

// stepBar is how many questions a bot's interview has, and which one this
// is: one tick per step, the one being asked in the accent.
func stepBar(c *ui.Context, pal *palette, round, of int) {
	t := c.Theme()
	ui.Row(c).Key("steps").Gap(4).AlignItems(ui.Center).Children(func() {
		ui.Text(c, fmt.Sprintf(tx("第 %d 步，共 %d 步"), round, of)).FontSize(11.5).TextColor(pal.subtle).Shrink(0)
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			for i := 1; i <= of; i++ {
				dot := ui.Box(c).Size(8, 8).Radius(radS).Shrink(0)
				if i == round {
					dot.Background(t.Accent)
				} else if i < round {
					dot.Background(pal.subtle)
				} else {
					dot.Background(pal.hairline)
				}
			}
		})
	})
}

// numberedOption reports whether a line is one of the options, numbered.
func numberedOption(line string, options []string) bool {
	_, rest, ok := strings.Cut(line, ". ")
	if !ok {
		return false
	}
	for _, o := range options {
		if rest == o {
			return true
		}
	}
	return false
}

// isMaker reports whether a contact is Loom, the bot that makes bots, on
// this device.
func isMaker(ct app.Contact) bool {
	return ct.ID == "maker" && ct.Source == bots.SourceFirstParty
}

// maker is Loom's contact, if it is one.
func (s *Shell) maker() (app.Contact, bool) {
	for _, ct := range s.bots.contacts {
		if isMaker(ct) && (s.App == nil || ct.Home == s.App.Identity.ID) {
			return ct, true
		}
	}
	return app.Contact{}, false
}

// newBotWords start Loom's interview from the sidebar's 新建 bot.
const newBotWords = "我想做一个新的 bot。"

// needsNewBotPrompt reports whether clicking 新 bot should send newBotWords:
// only on an empty conversation or after the previous draft was confirmed or
// declined. Otherwise Loom is still in the middle of a conversation (waiting
// to reply, or waiting on the owner's answer) and is just shown.
func needsNewBotPrompt(conv bots.Conversation) bool {
	if len(conv.Messages) == 0 {
		return true
	}
	last := conv.Messages[len(conv.Messages)-1]
	return strings.HasPrefix(last.ID, "added-") || strings.HasPrefix(last.ID, "declined-")
}

// newBot opens Loom's conversation and starts making a bot: the owner's
// first line goes to Loom, which interviews them from there. A
// conversation Loom is still in the middle of is just shown.
func (s *Shell) newBot() {
	ct, ok := s.maker()
	if !ok {
		s.bots.draftErr = ""
		s.notice = tx("联系人里没有 Loom：它被删除了，或者组织停用了自建 bot。")
		return
	}
	s.openBot(ct)
	page := botPage(ct.Home, ct.ID)
	ch := s.botChatState(page)
	if ch.sending || s.liveDraft(ct) != nil || len(s.bots.drafts) > 0 {
		return
	}
	if conv, ok := s.bots.convs[page]; ok {
		if needsNewBotPrompt(conv) {
			s.sendBot(ct, ch, newBotWords)
		}
		return
	}
	if s.App == nil {
		s.sendBot(ct, ch, newBotWords)
		return
	}
	if s.bots.startingNewBot {
		return
	}
	s.bots.startingNewBot = true
	go func() {
		conv, err := s.App.BotConversation(ct.Home, ct.ID)
		s.post(func() {
			s.bots.startingNewBot = false
			if err != nil {
				return
			}
			if s.bots.convs == nil {
				s.bots.convs = map[string]bots.Conversation{}
			}
			s.bots.convs[page] = conv
			ch.doc = nil
			if ch.sending || s.liveDraft(ct) != nil || len(s.bots.drafts) > 0 {
				return
			}
			if needsNewBotPrompt(conv) {
				s.sendBot(ct, ch, newBotWords)
			}
		})
	}()
}

// draftPage is the add-contact page of a bot Loom made (ADR 0012 design
// 8): who it is, what it may do (the boxes for network and sends it may do
// on its own, unticked), the check and the trial run, and the owner's
// 加为联系人 or 不要了.
func (s *Shell) draftPage(c *ui.Context, pal *palette, pg bots.Page) {
	s.botConfirmCard(c, pal, pg, false)
}

// botConfirmCard renders the add-contact confirmation card shared by Loom
// drafts and imported / organisation-distributed bots.
func (s *Shell) botConfirmCard(c *ui.Context, pal *palette, pg bots.Page, imported bool) {
	t := c.Theme()
	if s.bots.ticks == nil {
		s.bots.ticks = map[string]map[string]bool{}
	}
	ticks := s.bots.ticks[pg.Draft]
	if ticks == nil {
		// An update keeps what the bot may already do on its own: the
		// page ticks those (bots.BuildPage).
		ticks = map[string]bool{}
		for _, it := range pg.Items {
			if it.Tick != "" && it.Checked {
				ticks[it.Tick] = true
			}
		}
		s.bots.ticks[pg.Draft] = ticks
	}
	busy := s.bots.confirming == pg.Draft
	face := app.Contact{ID: pg.ID, Name: pg.Name, Avatar: pg.Avatar}
	// On the import page each is a section of the page, parted by a hairline;
	// in a conversation it is a card among the messages.
	var box ui.Element
	if imported {
		box = ui.Column(c).Padding(0, 0, 24).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
	} else {
		box = castShadow(cardBox(c, pal, cardPlain).Padding(16, 16).Border(1, t.Accent.Alpha(0.35)), pal, shadowRest)
	}
	box.Key("draft:" + pg.Draft).Gap(12).Children(func() {
		ui.Text(c, botImportHeading(pg, imported)).FontSize(12).FontWeight(600).TextColor(t.Accent)
		ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
			s.botFace(c, face, 44)
			ui.Column(c).Gap(2).Grow(1).MinWidth(0).Children(func() {
				title := pg.Name
				if pg.Base > 0 {
					title += fmt.Sprintf(tx(" · 第 %d 版"), pg.Version)
				}
				heading(c, title, headingCard)
				if pg.Signature != "" {
					ui.Text(c, pg.Signature).FontSize(12.5).TextColor(t.TextMuted)
				}
			})
		})
		ui.Column(c).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
			for i, it := range pg.Items {
				ui.Row(c).Key(i).Padding(8, 0).Gap(16).AlignItems(ui.Start).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
					lab := ui.Text(c, it.Label).FontSize(12.5).TextColor(t.TextMuted).Width(120).Shrink(0)
					if it.Expanded {
						lab.TextColor(t.Danger)
					}
					ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
						ui.Text(c, it.Value).FontSize(12.5).Selectable()
						if it.Tick != "" {
							on := ticks[it.Tick]
							ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
								if toggle(c, &on).Label(tx("允许它不问就做")).Changed() {
									ticks[it.Tick] = on
								}
								ui.Text(c, tx("允许它不问就做")).FontSize(12).TextColor(t.TextMuted)
							})
						}
					})
				})
			}
		})
		if pg.Trial != nil {
			ui.Text(c, fmt.Sprintf(tx("试跑第 %d 轮：%d/%d 个例子通过"), pg.Trial.Round, pg.Trial.Passed, len(pg.Trial.Cases))).FontSize(12.5).TextColor(t.TextMuted)
		}
		for _, w := range pg.Check.Warnings {
			ui.Text(c, tx("注意：")+w).FontSize(12).TextColor(pal.waiting)
		}
		for _, e := range pg.Check.Errors {
			ui.Text(c, e).FontSize(12).TextColor(t.Danger)
		}
		if s.bots.draftErr != "" && !busy {
			ui.Text(c, s.bots.draftErr).FontSize(12.5).TextColor(t.Danger)
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if usableButton(c, btnPrimary, tx("加为联系人"), !(busy || !pg.Check.OK)).Clicked() && !busy && pg.Check.OK {
				if imported {
					s.confirmImport(pg, ticks)
				} else {
					s.confirmDraft(pg, ticks)
				}
			}
			if usableButton(c, btnSecondary, tx("不要了"), !busy).Clicked() && !busy {
				if imported {
					s.declineImport(pg)
				} else {
					s.declineDraft(pg)
				}
			}
			if busy {
				ui.Spinner(c)
			}
		})
	})
}

// confirmDraft adds the bot Loom made as a contact.
func (s *Shell) confirmDraft(pg bots.Page, ticks map[string]bool) {
	s.bots.confirming, s.bots.draftErr = pg.Draft, ""
	picked := map[string]bool{}
	for k, v := range ticks {
		picked[k] = v
	}
	go func() {
		b, err := s.App.ConfirmBotDraft(context.Background(), pg.Draft, pg.Stamp, picked)
		s.post(func() {
			s.bots.confirming = ""
			if err != nil {
				s.bots.draftErr = tx(err.Error())
			} else {
				delete(s.bots.ticks, pg.Draft)
				s.notice = fmt.Sprintf(tx("「%s」已经加进助手。"), b.SoulName)
			}
			s.loadContacts()
		})
	}()
}

// declineDraft turns the add-contact page down.
func (s *Shell) declineDraft(pg bots.Page) {
	s.bots.confirming, s.bots.draftErr = pg.Draft, ""
	go func() {
		err := s.App.DeclineBotDraft(pg.Draft)
		s.post(func() {
			s.bots.confirming = ""
			if err != nil {
				s.bots.draftErr = tx(err.Error())
			}
			s.loadContacts()
		})
	}()
}
