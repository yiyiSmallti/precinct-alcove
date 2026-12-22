package shell

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// workspaceView is a workspace's page: its home or the task chosen in the
// sidebar, on the sheet, and beside it the browser on a sheet of its own,
// or Index's alcove.
func (s *Shell) workspaceView(c *ui.Context, pal *palette, v *wsView) {
	tk := v.tasks[v.current]
	if tk == nil {
		v.current = ""
	}
	// The home and a task's page lie on the same sheet, so that sending the
	// first message changes what is on it, not the sheet.
	s.onSheet(c, pal, func() {
		if s.drawDesk(c, pal, v) {
			return
		}
		if tk == nil {
			s.homeView(c, pal, v)
		} else {
			s.taskView(c, pal, v, tk)
		}
	})
}

// topBar is a page's title bar on the sheet: 52 DIPs, draggable where the
// window has no title bar of its own.
func topBar(c *ui.Context, pal *palette, fn func()) ui.Element {
	r := ui.Row(c).Height(52).Shrink(0).Padding(0, 12, 0, 20).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
	if c.TitleBar().Height > 0 {
		r.DragWindow()
	}
	r.Children(fn)
	return r
}

// executorName is who carries a task out, as its slips name them: Index
// by the name the user gave her, any other executor by its title.
func (s *Shell) executorName(tk *taskView) string {
	kind := tk.meta.RuntimeKind()
	if kind == "dsh" || alrt.NormalizeKind(kind) == alrt.KindIndex {
		return s.agentName()
	}
	return s.runtimeTitle(kind)
}

// jsonString is one string field of a JSON object, or "".
func jsonString(raw, key string) string {
	var m map[string]any
	if json.Unmarshal([]byte(raw), &m) != nil {
		return ""
	}
	v, _ := m[key].(string)
	return v
}

// taskView is one task's conversation under its title bar, following its
// end while it is there, with what it waits on and the composer pinned at
// its foot.
func (s *Shell) taskView(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	s.wakeTask(v, tk, "") // shown, a task asleep wakes
	if tk.isTerminal() && tk.term != nil {
		s.terminalTaskView(c, pal, v, tk)
		return
	}
	// A shell or non-Rich CLI agent the resident host runs has no rich
	// conversation view: show its live terminal screen directly.
	if tk.isTerminal() && s.isRemote() && tk.meta.Terminal != nil && (!termsess.Rich(tk.meta.Terminal.Program) || tk.hostScreenOn && !v.desk.terminalVisible(tk.meta.ID)) {
		s.hostTerminalView(c, pal, v, tk)
		return
	}
	t := c.Theme()
	sess := tk.session
	// What the task's steps did to its files, read once for the overview
	// and the thread alike.
	ch := tk.changes()
	running := sess.Running() || tk.starting
	readOnly := s.readOnly(tk)
	as, qs := v.pending(tk)
	title := headTitle(tk)
	h := head{mark: func() { s.taskCrumb(c, pal, v) }, title: title, tip: title, status: func() {
		s.taskState(c, pal, v, tk)
	}}
	s.agentHead(c, pal, v, tk, &h)
	sw := s.sheetW(c)
	wideActions := sw >= 860
	narrowHeader := sw < 680
	h.actions = func() {
		if !narrowHeader {
			tk.chat.reader.buttons(c, pal)
		}
		// The bot whose work it is (ownerOf): the one that dispatched it, or
		// whose card's hand runs it; a bot not among the contacts by name.
		if o, ok := s.ownerOf(v, tk); ok {
			ct := o.ct
			if !o.known {
				ui.Text(c, ct.Name).FontSize(12).TextColor(pal.subtle).SingleLine().MaxWidth(144).Ellipsis("…").Tooltip(ownerTitle(o, tk, 40))
			} else if smallButton(c, btnGhost, tx("返回 ")+ct.Name).MaxWidth(144).Tooltip(ownerTitle(o, tk, 40)).Clicked() {
				if ct.ID == bots.IndexID {
					s.openIndex()
				} else {
					s.openBot(ct)
				}
			}
		}
		if tk.isTerminal() && s.isRemote() && tk.meta.Terminal != nil && termsess.Rich(tk.meta.Terminal.Program) {
			termViewSwitch(c, pal, false, narrowHeader, func(toTerminal bool) {
				if toTerminal {
					v.desk.showHostScreen(tk)
				}
			})
		}
		if wideActions && tk.isTerminal() && s.isRemote() {
			s.switchAgentButton(c, pal, v, tk)
		}
		s.overviewButton(c, pal, v, tk, ch)
		s.sideToggleButton(c, pal, v)
		more := iconButton(c, pal, icMore, tx("更多操作"), false).Key("hdr-more")
		if narrowHeader {
			tk.chat.reader.opener = more
		}
		more.PopoverMenuButton(func(m *ui.Menu) {
			if narrowHeader {
				tk.chat.reader.menuItems(m)
				m.Separator()
			}
			s.deskEntry(m, v)
			if tk.isTerminal() && s.isRemote() {
				if tk.meta.Terminal != nil && tk.meta.Terminal.Exited {
					if m.Item(tx("继续")).Disabled(!s.canControlDesktop()).Chosen() {
						s.resumeHostTerminal(v, tk)
					}
				} else if m.Item(tx("终端画面")).Chosen() {
					v.desk.showHostScreen(tk)
				}
			}
			// ADR 0011「在终端里接手」: the user's own terminal on this
			// agent session; the task takes no input meanwhile.
			switch why := s.handoverBlocked(v, tk); why {
			case "":
				if m.Item(tx("在终端里打开")).Chosen() {
					s.openInTerminal(v, tk)
				}
			case "-":
			default:
				m.Item(tx("在终端里打开")).Disabled(true)
			}
			s.switchMenu(m, v, tk)
			s.gitMenu(m, v, tk)
			if !s.isRemote() && taskDir(v, tk) != "" && m.Item(tx("Git 历史")).Chosen() {
				s.openGitHistory(v, tk)
			}
			if tk.meta.Worktree == nil && s.App.LayerStatus(v.ws.ID, tk.meta.ID).Layer != nil {
				if m.Item(tx("查看改动")).Chosen() {
					s.openLayerDiff(v.ws.ID, tk.meta.ID, taskTitle(tk))
				}
			}
			if tk.meta.Worktree != nil {
				if m.Item(tx("查看改动")).Chosen() {
					s.openTaskDiff(v.ws.ID, tk.meta.ID)
				}
				busy := sess.Running() || tk.merging
				if m.Item(tx("合并到工作区")).Disabled(busy).Chosen() {
					s.mergeTask(v, tk)
				}
			}
			if m.Item(tx("从列表移除")).Disabled(sess.Running()).Chosen() {
				s.askRemoveTask(v, tk)
			}
			if tk.confirmDiscard {
				if m.Item(tx("丢弃改动并删除")).Disabled(sess.Running()).Chosen() {
					tk.confirmDiscard = false
					s.forgetDiscard(v, tk, true)
				}
			}
		})
	}
	pageHeader(c, pal, h)
	body := func() {
		tk.chat.reader.bar(c, pal, s.readerKeys(v, tk), func() []chatLine { return taskLines(tk) })
		// A card waiting on the user follows the last block at the
		// column's gap while the conversation fits the page, and is pinned
		// over the composer once it scrolls. Pinned, it takes from the room
		// what it adds to the conversation inline (pinnedCards), so a
		// conversation that fits with it inline fits beside it pinned: the
		// card goes back under the last block as soon as the conversation
		// shrinks to fit again (a step folded, the pane beside it closed),
		// and never moves in and out frame after frame, where a press on
		// 允许 would be released on a button rebuilt under another parent.
		waits := len(as)+len(qs) > 0 && !s.envBlocks(tk)
		switch {
		case !waits:
			tk.slipsPinned = false
		case tk.slipsPinned:
			tk.slipsPinned = tk.thread.rest(&tk.scroll) > 0
		default:
			tk.slipsPinned = tk.thread.rest(&tk.scroll) > 1
		}
		inline := waits && !tk.slipsPinned
		var rows []threadRow
		add := func(key string, draw func()) { rows = append(rows, threadRow{key: key, draw: draw}) }
		if len(sess.Entries) == 0 && !running {
			add("hint", func() {
				msg := tx("在下面输入，Alcove 会在这个文件夹里执行。")
				if tk.legacy {
					msg = tx("这是更新前的对话，之前的记录还在，继续输入就会接着它往下做。")
				}
				if readOnly {
					msg = tx("此任务没有保存在 Alcove 中的转录。")
				}
				ui.Text(c, msg).TextColor(t.TextMuted)
			})
		}
		rows = append(rows, s.entryRows(c, pal, v, tk, ch)...)
		if s.envBlocks(tk) {
			// The executor is what stops this task, and it says so once,
			// right under the last step: what happened, why, and the one
			// button that answers it. A turn that also failed is folded
			// in here instead of a second error above it.
			add("env", func() { s.legacyTaskNotice(c, pal, v, lastFailure(sess)) })
		}
		if inline {
			add("waits", func() { s.waitCards(c, pal, v, as, qs) })
		}
		if tk.err != "" && !s.envBlocks(tk) {
			// A send that did not go: why, and the way out.
			add("err", func() {
				s.errorCard(c, pal, "err:"+tk.meta.ID, failureOf(tk.err), func() {
					tk.err = ""
					s.send(v, tk, "继续")
				})
			})
		}
		// The foot is the column's gap: at the end, the card pinned under
		// the conversation (an approval, the composer) follows the last
		// block at the same distance as any block follows another.
		rows = s.markNewRows(c, pal, tk, rows)
		tk.thread.reveal(tk.agentReveal, rows)
		tk.thread.find(&tk.chat.reader, rows)
		s.thread(c, pal, &tk.thread, &tk.scroll, tk.meta.ID, 28, 16, foldsOpen(tk.open), rows)
		jumpToLatest(c, tk)
		ui.Column(c).Padding(0, s.chatGutter(c), 16).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Width(pal.chatW()).MaxWidthPercent(100).Gap(8).Children(func() {
				if s.envBlocks(tk) {
					// The composer knows this task's executor is gone: it is
					// disabled, and its placeholder says what it waits for.
					s.composer(c, pal, v, tk, &tk.input, "task:"+tk.meta.ID,
						tx("装好前不能发消息"), 1, false, func(string) {}, nil)
					return
				}
				if s.chatActionCard(c, pal, v, tk) {
					return
				}
				s.backgroundNote(c, v, tk)
				s.vaultCard(c, pal, v, tk)
				s.layerSlips(c, pal, v, tk)
				if !inline {
					s.pinnedCards(c, pal, v, as, qs)
				}
				s.sessionNotice(c, v)
				s.handedNotes(c, pal, v, tk)
				s.forkedNote(c, pal, v, tk)
				held := tk.meta.HeldBy != "" || tk.meta.HandedTo != ""
				if tk.meta.HeldBy != "" {
					noteBar(c, pal, icTerminal, tx("你正在终端里接手这个任务：期间它不接收输入。结束终端会话，或在那里「转成任务」，就交还给它。"), tx("去终端"), func() {
						s.openTask(v, tk.meta.HeldBy)
					})
				}
				s.recoveryBar(c, pal, v, tk)
				if !held && !readOnly {
					tk.chat.reader.quoteBar(c, pal, &tk.input)
				}
				s.waitBar(c, pal, v, tk)
				s.queueList(c, pal, v, tk, &tk.input)
				// The stop is there from the moment the message is sent: a
				// turn still starting can be stopped too (stop).
				var onStop func()
				if (sess.Running() || tk.starting && !s.isRemote()) && !tk.stopping {
					onStop = func() { s.stop(v, tk) }
				}
				// One line in the box at rest and while a turn runs (what is
				// sent then waits in the queue over the box, which says so);
				// while a card waits, it says what typing does then.
				placeholder := followUpHint(v, tk)
				if running && !held {
					s.composerRunning(c, pal, v, tk, &tk.input, "task:"+tk.meta.ID, placeholder, 1, false,
						func(text string) { s.followUpSend(v, tk, text, s.chatPrefs().SteerFollowUps) },
						func(text string) { s.followUpSend(v, tk, text, !s.chatPrefs().SteerFollowUps) },
						onStop, false)
				} else {
					s.composer(c, pal, v, tk, &tk.input, "task:"+tk.meta.ID, placeholder, 1, held, func(text string) {
						s.sendComposer(v, tk, text)
					}, onStop)
				}
				s.placeRow(c, pal, v, tk)
			})
		})
	}
	// The right column beside it: a terminal session's the resident host
	// runs here, or a task's own.
	s.sideColumn(c, pal, v, tk, func() { s.overviewLayout(c, pal, v, tk, ch, body) })
}

// taskCrumb is where a task's page sits, before its name in the header: the
// project's mark and name, in the sans of a breadcrumb, leading back to the
// project's page.
func (s *Shell) taskCrumb(c *ui.Context, pal *palette, v *wsView) {
	t := c.Theme()
	name := s.wsName(v.ws)
	ui.Row(c).Gap(4).AlignItems(ui.Center).MaxWidth(220).Children(func() {
		r := ui.Row(c).Key("task-crumb").Height(hitMin).Gap(4).Padding(0, 4).Radius(radM).AlignItems(ui.Center).Shrink(1).MinWidth(0).
			Cursor(ui.CursorPointer).Focusable().Label(name).Tooltip(shortDir(v.ws.Dir)).Transition(fade)
		ink := t.TextMuted
		if r.Hovered() {
			ink = t.Text
		}
		r.Children(func() {
			ui.Icon(c, s.wsIcon(v.ws)).Size(14, 14).TextColor(s.wsTint(c, v.ws.ID, ink)).Shrink(0)
			ui.Text(c, name).FontSize(13).TextColor(ink).SingleLine().Ellipsis("…").MinWidth(0)
		})
		if r.Clicked() {
			s.newTask(v.ws.ID)
		}
		ui.Text(c, "›").FontSize(13).TextColor(pal.subtle).Shrink(0)
	})
}

// taskState is how the task is going, beside its name in the header, in
// status.go's words: 进行中 with how long the turn has run, 等你确认, 已完成,
// 已停止, 出错 — so the page says its state without the sidebar.
func (s *Shell) taskState(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	st, ok := s.statusOf(v, tk)
	if !ok {
		return
	}
	began := tk.turnBegan()
	if st.mark != markRun || began.IsZero() || !tk.session.Running() && !tk.starting {
		statusTag(c, pal, st.mark, tx(st.word))
		return
	}
	d := max(0, s.nowT().Sub(began))
	c.After(time.Second - d%time.Second)
	clockTag(c, pal, st.mark, tx(st.word), clockWords(d))
}

// clockTag is statusTag with the turn's clock after its word, from the
// first frame the turn runs: the clock's slot is two digits' seconds wide
// from the start and its figures one width, so the tag keeps its width as
// the seconds come and go up, and the header beside it never moves.
func clockTag(c *ui.Context, pal *palette, m mark, word, clock string) {
	t := c.Theme()
	col := markColor(c, pal, m)
	ink := tagInk(t, pal, col)
	slot, _ := c.MeasureText(0, ui.Span{Text: tx("00 秒"), Size: 12, Weight: 500})
	ui.Row(c).Key("state-clock").Height(tagH).Padding(0, 8, 0, 4).Gap(4).AlignItems(ui.Center).Radius(radM).
		Background(col.Alpha(0.12)).Shrink(0).Children(func() {
		stateMark(c, pal, m)
		ui.Text(c, tx(word)+" ·").FontSize(12).FontWeight(500).TextColor(ink).SingleLine()
		ui.Text(c, clock).Key("clock").FontSize(12).FontWeight(500).FontFeatures("tnum").TextColor(ink).SingleLine().MinWidth(slot)
	})
}

// followUp is what a task's box says once the task has begun: the one
// follow-up line, the same at rest and at work.
const followUp = "追问或补充要求，输入 / 看命令"

// waitFollowUp is what the box says while the turn waits on a card above
// (an approval, a question): the card takes the answer, and what is typed
// here goes after the turn.
const waitFollowUp = "补充要求，这一轮结束后发送"

// stopFollowUp is what the box says once the user stopped the turn: it takes
// what to do instead, beside the row's 继续.
const stopFollowUp = "说说要怎么改，或点继续"

// keyFollowUp and retryFollowUp are what the box says under a turn that
// failed: with a key the service did not take, nothing goes until the key
// is fixed or another model picked; after a failure 重试 answers, the box
// can still say more first.
const (
	keyFollowUp   = "换好密钥后点重试，或换个模型再发"
	retryFollowUp = "点重试接着做，或补充要求再发"
)

// followUpHint is the box's line for a task now: what typing in it does,
// following the state the task is in.
func followUpHint(v *wsView, tk *taskView) string {
	running := tk.session.Running() || tk.starting
	if running && waitingOnUser(v, tk) {
		return tx(waitFollowUp)
	}
	if running {
		return tx(followUp)
	}
	var f *failure
	if tk.err != "" {
		ff := failureOf(tk.err)
		f = &ff
	} else if e := endedShort(tk.session); e != nil {
		if !e.IsError {
			if stoppedByUser(e) {
				return tx(stopFollowUp)
			}
			return tx(followUp)
		}
		ff := noticeFailure(noticeParts(e.Text))
		f = &ff
	}
	switch {
	case f == nil:
	case f.Action == actKey:
		return tx(keyFollowUp)
	case f.Action == actRetry:
		return tx(retryFollowUp)
	}
	return tx(followUp)
}

// waitCards are the cards a task waits on the user for: its approvals, then
// its questions.
func (s *Shell) waitCards(c *ui.Context, pal *palette, v *wsView, as []*approval, qs []*question) {
	for _, a := range as {
		s.approvalCard(c, pal, v, a, nil)
	}
	for _, q := range qs {
		s.questionCard(c, pal, v, q, nil)
	}
}

// pinnedCards are waitCards pinned over the composer: each with the gap
// it has inline, the column's, before what follows it, so pinning one takes
// from the room as much as it adds inline, and no conversation fits one
// way and scrolls the other.
func (s *Shell) pinnedCards(c *ui.Context, pal *palette, v *wsView, as []*approval, qs []*question) {
	ui.Column(c).Gap(16).Margin(0, 0, 8, 0).Children(func() { s.waitCards(c, pal, v, as, qs) })
}

// allChangesRow is the list's way into the task's whole diff, over the
// files it lists.
func (s *Shell) allChangesRow(c *ui.Context, pal *palette, v *wsView, tk *taskView, ch changes) {
	t := c.Theme()
	r := ui.Row(c).Key("all").Height(pal.rowH).Gap(8).Padding(0, 8).AlignItems(ui.Center).Radius(7).
		Cursor(ui.CursorPointer).Focusable().Label(tx("查看全部改动")).Transition(fade)
	if r.Hovered() {
		r.Background(pal.hover)
	}
	r.Children(func() {
		ui.Icon(c, icList).Size(13, 13).TextColor(t.TextMuted).Shrink(0)
		// The title bar carries the count of files and lines; the way in says
		// what it opens and no figures twice.
		ui.Text(c, tx("查看全部改动")).FontSize(12.5).Grow(1).MinWidth(0)
	})
	if r.Clicked() {
		s.filesMenu = false
		s.openTaskChanges(v, tk)
	}
	ui.Box(c).Height(1).Background(pal.hairline).Margin(4, 4)
}

// fileRows lists changed files, new ones marked 新 and edited ones 改, each
// with the lines it gained and lost and a bar of them; a click opens one.
func (s *Shell) fileRows(c *ui.Context, pal *palette, v *wsView, dir string, files []fileChange) {
	t := c.Theme()
	for _, f := range files {
		abs := absIn(dir, f.path)
		r := ui.Row(c).Key(f.path).Height(pal.rowH).Gap(8).Padding(0, 8).AlignItems(ui.Center).Radius(7).Cursor(ui.CursorPointer).Focusable().Label(f.path).Tooltip(tx("打开 ") + abs).Transition(fade)
		hot := r.Hovered()
		if hot {
			r.Background(pal.hover)
		}
		r.Children(func() {
			fileTypeIcon(c, pal, f.path, 13)
			name, where := relTo(dir, f.path), ""
			if f.outside {
				name, where = placeOf(f.path, dir)
			}
			fileName(c, pal, f, name).FontSize(12.5).Grow(1)
			fileTypeTag(c, pal, f.path)
			if f.outside {
				// Where it went is what the user allowed, said as a place;
				// its lines were written by a command and are not counted.
				ui.Text(c, where).FontSize(12).TextColor(pal.subtle).SingleLine().Shrink(0)
			} else {
				changeStat(c, pal, pal.content, f.added, f.removed)
				changeBar(c, pal, f)
			}
			if hot && !f.deleted {
				ui.Icon(c, icOpen).Size(13, 13).TextColor(t.TextMuted)
			}
		})
		if r.Clicked() && !f.deleted {
			s.openPath(v.ws.ID, abs)
		}
	}
}

// fileName is a changed file's name in the list, in the ink of a link (a
// click opens it), struck through in red for one the task removed: the
// green of added lines stays with the counts. A path is a name, set in the
// sans as every path is: the code face has no CJK, and its fallback spaces
// a name's slashes apart (../交付 / 季度.csv). Mono is for commands and code.
func fileName(c *ui.Context, pal *palette, f fileChange, name string) ui.Element {
	t := c.Theme()
	txt := ui.Text(c, name).SingleLine().Ellipsis("…").MinWidth(0)
	switch {
	case f.deleted:
		txt.TextColor(t.Danger).Strikethrough().DecorationColor(t.Danger).Tooltip(tx("已删除"))
	case f.created:
		txt.TextColor(pal.link).Tooltip(tx("新文件"))
	default:
		txt.TextColor(pal.link)
	}
	return txt
}

// changeBar is a file's added and removed lines as one bar, the done tone
// and danger in their share of it.
func changeBar(c *ui.Context, pal *palette, f fileChange) {
	const w float32 = 36
	// design-value: 胶囊: 半径是高度的一半
	const barR float32 = 1.5
	total := f.added + f.removed
	if total == 0 {
		ui.Box(c).Width(w).Height(3).Radius(barR).Background(pal.hairline).Shrink(0)
		return
	}
	if f.removed == 0 {
		ui.Box(c).Size(w, 3).Radius(barR).Background(pal.done).Shrink(0)
		return
	}
	if f.added == 0 {
		ui.Box(c).Size(w, 3).Radius(barR).Background(c.Theme().Danger).Shrink(0)
		return
	}
	green := max(2, w*float32(f.added)/float32(total))
	ui.Row(c).Size(w, 3).Radius(barR).Clip().Gap(0).Shrink(0).Children(func() {
		ui.Box(c).Size(green, 3).Background(pal.done)
		ui.Box(c).Grow(1).Height(3).Background(c.Theme().Danger)
	})
}

// queueList is what waits behind the running turn, over the box: each
// message can go back into the box to be edited, or in at once.
func (s *Shell) queueList(c *ui.Context, pal *palette, v *wsView, tk *taskView, input *string) {
	defer s.resumeEditedQueue(v, tk)
	if len(tk.queued) == 0 && len(tk.steering) == 0 && tk.pendingImmediate == "" {
		return
	}
	t := c.Theme()
	queueTray(c, len(tk.queued)+len(tk.steering), func() {
		for i, st := range tk.steering {
			ui.Row(c).Key(fmt.Sprintf("steer:%d", i)).Height(24).Gap(8).AlignItems(ui.Center).Children(func() {
				markTag(c, pal, t.Accent, tx("即将插入"))
				ui.Text(c, singleLinePreview(st)).FontSize(12.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				// The runtime reads it between two steps: a long command holds it back.
				ui.Text(c, tx("当前步骤结束后送达")).FontSize(12).TextColor(pal.subtle).Shrink(0).SingleLine()
			})
		}
		if tk.pendingImmediate != "" {
			ui.Row(c).Key("pending-immediate").Height(24).Gap(8).AlignItems(ui.Center).Children(func() {
				markTag(c, pal, t.Accent, tx("即将发送"))
				ui.Text(c, singleLinePreview(tk.pendingImmediate)).FontSize(12.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			})
		}
		for _, q := range slices.Clone(tk.queued) {
			q := q
			ui.Row(c).Key("q:"+q.id).Gap(8).AlignItems(ui.Center).Padding(4, 8, 4, 12).Radius(radL).Border(1, pal.edge).Background(pal.code).Children(func() {
				if tk.chat.editing == q.id {
					tk.queueEditor(c)
					return
				}
				tag(c, pal, tx("排队"))
				ui.Text(c, singleLinePreview(q.text)).FontSize(12.5).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				if tk.chat.deleting == q.id {
					s.queueTools(c, pal, tk, q)
					return
				}
				if tk.confirmInsert == q.id {
					// Put in at once, it cannot be taken back: the runtime
					// takes it with no way to drop it again, so the button
					// asks first.
					ui.Text(c, s.queueHint(v, tk)).FontSize(12).TextColor(t.Danger).SingleLine().Ellipsis("…").MinWidth(0)
					if smallButton(c, btnPrimary, tx("插入")).Key("insert-yes:" + q.id).Clicked() {
						tk.confirmInsert = ""
						s.promoteQueued(v, tk, q.id)
					}
					if smallButton(c, btnGhost, tx("取消")).Key("insert-no:" + q.id).Clicked() {
						tk.confirmInsert = ""
					}
					return
				}
				if smallButton(c, btnGhost, tx("撤回编辑")).Key("recall:" + q.id).Clicked() {
					s.recallQueued(tk, input, q.id)
					return
				}
				if smallButton(c, btnSecondary, tx("插入")).Tooltip(tx("立即发送") + " · " + s.queueHint(v, tk)).Key("insert:" + q.id).Clicked() {
					tk.confirmInsert = q.id
				}
				s.queueTools(c, pal, tk, q)
			})
		}
	})
}

// waitOf is what a task's prompt waits for, when it waits for its runtime to
// restart on a new spec.
func (s *Shell) waitOf(wsID, sessionID string) (app.RuntimeWait, bool) {
	for _, w := range s.App.RuntimeWaits() {
		if w.WorkspaceID == wsID && w.SessionID == sessionID {
			return w, true
		}
	}
	return app.RuntimeWait{}, false
}

// waitingFor reports whether the task's prompt waits for its runtime.
func (s *Shell) waitingFor(v *wsView, tk *taskView) bool {
	if v == nil || tk == nil {
		return false
	}
	_, ok := s.waitOf(v.ws.ID, tk.meta.ID)
	return ok
}

// waitBar says a task's message waits for the runtime: what it waits on, the
// tasks still running there (named, to open), and 现在重启 for a user who does
// not want to wait — which interrupts those tasks, so it asks first.
func (s *Shell) waitBar(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	w, ok := s.waitOf(v.ws.ID, tk.meta.ID)
	if !ok {
		return
	}
	t := c.Theme()
	var names []string
	for _, sid := range w.Occupants {
		if other := v.tasks[sid]; other != nil {
			names = append(names, taskTitle(other))
		}
	}
	ui.Row(c).Key("runwait:"+tk.meta.ID).Height(pal.rowSmallH).Gap(4).Padding(0, 4).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, icClock).Size(13, 13).TextColor(t.TextMuted).Shrink(0)
		ui.Text(c, tx("等当前任务结束后开始")).FontSize(12.5).TextColor(t.TextMuted).Shrink(0).SingleLine()
		for i, sid := range w.Occupants {
			sid := sid
			name := sid
			if i < len(names) {
				name = names[i]
			}
			if smallButton(c, btnGhost, name).Key("runwait-go:" + sid).Clicked() {
				s.openTask(v, sid)
			}
		}
		ui.Spacer(c)
		if tk.confirmRestart {
			ui.Text(c, tx("会中断正在跑的任务")).FontSize(12).TextColor(t.Danger).Shrink(0).SingleLine()
			if smallButton(c, btnDanger, tx("现在重启")).Key("runwait-yes:" + tk.meta.ID).Clicked() {
				tk.confirmRestart = false
				s.App.RestartForWaiting(v.ws.ID, tk.meta.ID)
			}
			if smallButton(c, btnGhost, tx("取消")).Key("runwait-no:" + tk.meta.ID).Clicked() {
				tk.confirmRestart = false
			}
			return
		}
		if smallButton(c, btnSecondary, tx("现在重启")).Key("runwait-ask:" + tk.meta.ID).Clicked() {
			tk.confirmRestart = true
		}
	})
}

// recallQueued takes a queued message out of the queue and puts it back in
// the box, to edit and send again.
func (s *Shell) recallQueued(tk *taskView, input *string, id string) {
	for i, q := range tk.queued {
		if q.id == id {
			tk.queued = append(tk.queued[:i], tk.queued[i+1:]...)
			if input != nil {
				// The box may hold a draft: the queued message goes after
				// it, an empty line between, so neither is lost.
				if draft := strings.TrimRight(*input, "\n"); strings.TrimSpace(draft) != "" {
					*input = draft + "\n\n" + q.text
				} else {
					*input = q.text
				}
				refocusInput = input
			}
			return
		}
	}
}

func singleLinePreview(s string) string {
	if body, files := splitAttachments(s); len(files) > 0 {
		s = fmt.Sprintf(tx("%s（%d 个附件）"), body, len(files))
	}
	return strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", " "), "\n", " "))
}

// composer is the message box with the task's run controls (the model and
// its thinking effort, and how full the context is) in its foot, and a
// round send (and stop) button in its corner. tk is nil for a task not
// started yet.
func (s *Shell) composer(c *ui.Context, pal *palette, v *wsView, tk *taskView, input *string, draft, placeholder string, lines int, busy bool, send func(string), stop func()) {
	s.composerRunning(c, pal, v, tk, input, draft, placeholder, lines, busy, send, nil, stop, false)
}

// composerRunning is composer with a send into the turn running now
// (immediate, Cmd+Enter); compact is the card for a narrow column (the
// board's detail), the same parts in the same order.
func (s *Shell) composerRunning(c *ui.Context, pal *palette, v *wsView, tk *taskView, input *string, draft, placeholder string, lines int, busy bool, send, immediate func(string), stop func(), compact bool) {
	if f := s.vault; f != nil && f.owner == s.deskFrame && f.input == input && f.ws == v.ws.ID && s.canVault(v, tk) {
		s.vaultComposer(c, pal, f, stop)
		return
	}
	disabled, unavailable := false, false
	if _, toBot := s.draftBot(v); tk == nil && !toBot {
		kind := s.settings.ProjectRuntime(v.ws.ID)
		if v.draftRuntime != "" {
			kind = v.draftRuntime
		}
		unavailable = !s.isRuntimeReady(kind) && !strings.HasPrefix(kind, draftTerminal)
	} else if tk != nil {
		disabled = tk.meta.RuntimeKind() == "dsh" && s.legacyDSHState() != legacyReady
	}
	if !compact {
		s.contextWarning(c, pal, v, tk)
	}
	s.runtimeSlashMenu(c, pal, v, tk, input)
	s.fullConfirm(c, pal, v, tk)
	var head *composerHead
	if s.showsWorkMode(v, tk) {
		head, placeholder = s.workHead(c, pal, v, tk, placeholder, stop)
	}
	// Files waiting on the box go after the text of whatever it sends. Sent
	// from further up, the message comes into view: the conversation goes to
	// its end, unless the message only waits in the queue over the box.
	attach := func(next func(string), queues bool) func(string) {
		if next == nil {
			return nil
		}
		return func(text string) {
			if s.isRemote() && len(composerAttach[input]) > 0 {
				s.remoteAttachments(v, tk, input, text, next)
				return
			}
			if tk == nil && s.sendFirstACPFiles(v, input, text) {
				return
			}
			full, err := s.withAttachments(input, text)
			if err != nil {
				setDraft(input, text)
				if tk != nil {
					tk.err = tx(err.Error())
				} else {
					v.err = tx(err.Error())
				}
				return
			}
			if s.sideQuestion(v, tk, full) {
				return
			}
			if tk != nil {
				tk.chat.seen.mark = 0
				if !queues && !s.chatPrefs().KeepPlaceOnSend {
					tk.thread.toEnd(&tk.scroll)
				}
			}
			next(full)
		}
	}
	quiet := tk != nil && waitingOnUser(v, tk)
	running, steers := tk != nil && (tk.session.Running() || tk.starting), s.chatPrefs().SteerFollowUps
	composerCard(c, pal, composerSpec{
		editor: s.taskEditor(v, tk), input: input, draft: draft, placeholder: placeholder, lines: lines,
		busy: busy || unavailable, disabled: disabled || s.remote.uploading[input] || s.isRemote() && s.remote.activeRole == mesh.RoleReadOnly, files: s.draftFiles(input),
		send: attach(send, running && !steers), immediate: attach(immediate, running && steers), suggest: s.suggestionFor(tk, compact), stop: stop, stopTip: workStopTip(tk), stopQuiet: quiet,
		history: func() []string { return userWords(tk) },
		head:    head, compact: compact, newTask: tk == nil, fly: !compact && s.composerFlies(v, tk),
		lead: func(fit composerFit) {
			s.addToMessage(c, pal, v, tk, input)
			s.executorChip(c, pal, v, tk, fit)
			s.runSettingsChip(c, pal, v, tk, fit)
			if tk == nil {
				s.directoryChip(c, pal, v, fit)
			}
		},
		trail: func(fit composerFit) {
			if _, toBot := s.draftBot(v); tk != nil || !toBot {
				s.runTrail(c, pal, v, tk, fit)
			}
		},
	})
}

// composerFlies reports whether the box goes from the new task's page to its
// task's as one box (composerMatch): on the new task's page while it holds
// something to send, and on the task's page while its first message is on
// its way. Nowhere else does the box move with the page: a pane opening
// beside it narrows it where it stands.
func (s *Shell) composerFlies(v *wsView, tk *taskView) bool {
	if tk == nil {
		return strings.TrimSpace(v.draft) != ""
	}
	return s.sendingShown(v, tk) && userMessages(tk.session.Entries) == 0
}

// messageBox is the rounded input with its send (and stop) button, shared by
// plugin conversations and terminals; lead and trail, if any, stand left and
// right of its foot.
func messageBox(c *ui.Context, pal *palette, input *string, draft, placeholder string, lines int, busy bool, send func(string), stop func(), lead, trail func(composerFit), disabled bool, files composerFiles, editor editorHook, history func() []string) {
	composerCard(c, pal, composerSpec{
		editor: editor,
		input:  input, draft: draft, placeholder: placeholder, lines: lines,
		busy: busy, disabled: disabled, send: send, stop: stop,
		lead: lead, trail: trail, files: files, history: history,
	})
}

// refocusInput is the composer to give the keyboard back to in the next
// frame, its caret at the end (UI thread); composerGen counts how often
// each was, its editor made anew each time (the only way to move a caret).
var (
	refocusInput *string
	composerGen  = map[*string]int{}
)

// focusInput is the composer to give the keyboard to as it stands, its
// words, caret and undo history kept, in the next view that shows it (UI
// thread); a view that does not show it forgets it.
var focusInput *string

// entryRows are the conversation's rows: the user's messages on the right,
// the replies as text, and each turn's work as one line that opens into its
// steps. A turn still at work is one line of what is going on now. Only the
// rows in view are drawn, so nothing here reads what a step holds.
func (s *Shell) entryRows(c *ui.Context, pal *palette, v *wsView, tk *taskView, ch changes) []threadRow {
	es := displayEntries(tk)
	var rows []threadRow
	add := func(key string, draw func()) { rows = append(rows, threadRow{key: key, draw: draw}) }
	// What became of the pull request stands after the turn it was seen at.
	notices := func(turn int, last bool) {
		if s.chatPrefs().HidePRNotices {
			return
		}
		for i, n := range tk.pr.watch.Notices {
			if n.Turn == turn || last && n.Turn > turn {
				add(fmt.Sprintf("pr-notice:%d:%d", n.At.UnixNano(), i), func() { prNotice(c, pal, n) })
			}
		}
	}
	prTurn := 0
	turn := ""
	// The answers given before any message of the user's, drawn once.
	untold := true
	// A confirmation of a plan on its way stands as the line it becomes.
	going := s.planGoing(v, tk)
	pending := s.planPending(v, tk)
	for i := 0; i < len(es); {
		e := es[i]
		if e.Kind == events.User {
			notices(prTurn, false)
			prTurn++
		}
		if planConfirm(e) {
			// The plan the user confirmed: no message of theirs, the
			// card's line in its place, the plan behind it.
			turn = e.Key
			before, after := es[:i], es[i+1:]
			add("plan:"+e.Key, func() { s.planLine(c, pal, v, tk, e.Key, planBefore(before), after) })
			i++
			continue
		}
		if e.Kind == events.User {
			turn = e.Key
			after := es[i+1:]
			// A turn with nothing back yet (an approval answered before its
			// call is in the transcript) still shows what the user chose.
			bare := len(after) == 0 || after[0].Kind == events.User
			add("user:"+e.Key, func() {
				s.userEntry(c, pal, v, tk, e, after)
				if bare {
					s.decidedLines(c, pal, tk, e.Key, map[int]bool{})
				}
			})
			i++
			continue
		}
		j := i
		for j < len(es) && es[j].Kind != events.User {
			j++
		}
		run, last, of := es[i:j], j == len(es), turn
		// A plan the turn ends on is drawn in its card while it waits, and
		// behind the line that took the card's place once confirmed.
		plan := !last && planConfirm(es[j]) || last && (going || pending)
		if of == "" {
			untold = false
		}
		from := i
		i = j
		if plan && onlyPlan(run) && !tk.decidedIn(of) {
			if _, hit := tk.chat.reader.activeHit(run[0].Key); !hit {
				continue // a turn that is only that plan draws nothing
			}
		}
		if last {
			tk.noteIntents(turnBlocks(turnSegments(run)))
		}
		add("turn:"+run[0].Key, func() {
			placed := map[int]bool{}
			s.turnTrace(c, pal, v, tk, run, last, of, ch, placed, plan)
			s.chatReplyActions(c, v, tk, from, j)
			s.decidedLines(c, pal, tk, of, placed)
		})
		rows[len(rows)-1].run = run
	}
	notices(prTurn, true)
	// The message on its way stands where the transcript will put it, in
	// the user's own bubble, from the moment it is sent.
	echo := s.sendingShown(v, tk)
	switch {
	case echo && going:
		add("sending", func() { s.planLine(c, pal, v, tk, "sending", planBefore(es), nil) })
	case echo:
		if text, _ := splitAttachments(tk.sending); text != "" {
			add("sending", func() { userBubble(c, pal, text) })
		}
	}
	if pending {
		add("plan-actions", func() { s.planActions(c, pal, v, tk) })
	}
	// Nothing came back yet (a worktree is being made, the runtime is
	// starting, the first token is on its way): the reply's head row says
	// who is on it and for how long.
	if (len(es) == 0 || es[len(es)-1].Kind == events.User || echo) && tk.liveHere() &&
		(tk.session.Running() || tk.starting) {
		add("reply-head", func() { s.replyHead(c, pal, v, tk, nil) })
	}
	// A quiet command or a long model call can leave even a previously
	// answered turn looking finished. Report elapsed silence without
	// assuming failure or resending a prompt that may still be executing.
	if tk.session.Running() && !tk.stopping && !tk.turnAt.IsZero() && !tk.lastProgress.IsZero() && !v.waiting(tk) {
		now := s.nowT()
		quiet := now.Sub(tk.lastProgress)
		c.After(time.Minute - quiet%time.Minute)
		if quiet >= time.Minute {
			elapsed := now.Sub(tk.turnAt).Truncate(time.Minute)
			line := fmt.Sprintf(tx("已运行 %s · 过去 %s没有新输出"), tookWords(elapsed), tookWords(quiet.Truncate(time.Minute)))
			add("turn-quiet", func() {
				ui.Text(c, line).Key("turn-quiet").FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…")
			})
		}
	}
	if untold && tk.decidedIn("") {
		add("decided", func() { s.decidedLines(c, pal, tk, "", map[int]bool{}) })
	}
	return rows
}

// userEntry is one message of the user's in the conversation: the round it
// began, a bot's dispatch or brief, or their own words and files. after is
// the transcript after it.
func (s *Shell) userEntry(c *ui.Context, pal *palette, v *wsView, tk *taskView, e *events.Entry, after []*events.Entry) {
	bubble := tk.chat.reader.mark(c, ui.Column(c).Key(e.Key).Gap(4).Selectable(), e.Key)
	tk.chat.reader.capture(bubble)
	bubble.Children(func() {
		if e.WorkRound > 0 {
			roundDivider(c, pal, e, after)
			if e.WorkRound > 1 {
				return
			}
		}
		s.entryThumbs(c, e)
		if tk.chat.reader.showHit(c, e.Key) {
			return
		}
		// A rebuilt session's first message shows only what the user wrote.
		text, files := splitAttachments(agents.StripRebuild(e.Text))
		if d, ok := dispatchFor(tk, e); ok {
			ui.Text(c, s.dispatchSource(v, tk)+tx(" 派发 · ")+d.Title).FontSize(13).FontWeight(600)
			chatStyle(ui.Text(c, d.requirement()).Selectable(), pal, true)
			if d.Trigger.Text != "" && d.Trigger.Text != d.requirement() {
				k := "original:" + e.Key
				if smallButton(c, btnGhost, map[bool]string{true: tx("收起原始请求"), false: tx("查看原始请求")}[tk.open[k]]).Clicked() {
					tk.open[k] = !tk.open[k]
				}
				if tk.open[k] {
					ui.Text(c, d.Trigger.Text).FontSize(13).Selectable()
				}
			}
			return
		}
		if e.From != "" {
			s.briefEntry(c, pal, v, tk, e)
			return
		}
		s.userAttachments(c, pal, v, files)
		if text != "" {
			userBubble(c, pal, text)
		}
		s.chatUserActions(c, v, tk, len(displayEntries(tk))-len(after)-1)
	})
}

// onlyPlan reports whether a turn is nothing but the words it ends on.
func onlyPlan(run []*events.Entry) bool {
	return len(run) == 1 && run[0].Kind == events.Assistant
}

// decidedIn reports whether the user answered an approval in a turn.
func (tk *taskView) decidedIn(turn string) bool {
	return slices.ContainsFunc(tk.decided, func(d decision) bool { return d.turn == turn })
}

// noteIntents keeps what the words before each stretch of work said it would
// do: a command that says nothing of itself reads as that.
func (tk *taskView) noteIntents(blocks []turnBlock) {
	for _, b := range blocks {
		if len(b.Texts) == 0 || len(b.Steps) == 0 {
			continue
		}
		said := statedIntent(b.Texts[len(b.Texts)-1].Text)
		if said == "" {
			continue
		}
		if tk.intents == nil {
			tk.intents = map[string]string{}
		}
		for _, e := range b.Steps {
			if e.Kind == events.Tool {
				tk.intents[e.Key] = said
				break
			}
		}
	}
}

// userBubble is a message of the user's, on the right in their own color.
func userBubble(c *ui.Context, pal *palette, text string) {
	ui.Row(c).Children(func() {
		ui.Spacer(c)
		// design-value: 气泡: 圆角按气泡的高度取, 末角留话尾
		fadeBlock(chatText(c, pal, text, true).Padding(8, 16).Radius(14, 14, 6, 14).Background(pal.userMsg).MaxWidth(540))
	})
}

// sendingShown reports whether the task's message on its way is still to
// come back in the transcript: it was sent, the turn is starting (or the
// message waits for the runtime), and no message of the user's came since.
func (s *Shell) sendingShown(v *wsView, tk *taskView) bool {
	if tk.sending == "" || userMessages(tk.session.Entries) > tk.sentUsers {
		return false
	}
	return tk.starting || tk.session.Running() || s.waitingFor(v, tk)
}

// userMessages counts the user's messages in a transcript.
func userMessages(es []*events.Entry) int {
	n := 0
	for _, e := range es {
		if e.Kind == events.User {
			n++
		}
	}
	return n
}

// decidedLines draws the answers the user gave on approvals in one turn
// that are not drawn yet (placed) where their card stood.
func (s *Shell) decidedLines(c *ui.Context, pal *palette, tk *taskView, turn string, placed map[int]bool) {
	for _, d := range tk.decided {
		if d.turn == turn && !placed[d.n] {
			placed[d.n] = true
			s.decidedLine(c, pal, tk, d)
		}
	}
}

// decidedAt places the answers given on the calls among steps: the step
// the answer let through carries it (decisionMark) in its own row, so the
// choice and the work it let through are one row, not two that say the same.
func (s *Shell) decidedAt(tk *taskView, steps []*events.Entry, placed map[int]bool) {
	for _, e := range steps {
		if d, ok := tk.decisionFor(e); ok {
			placed[d.n] = true
		}
	}
}

// decisionFor is the answer the user gave on the card of a step's call,
// while its turn goes on: once the turn is over, the answer is the turn's
// line of its own (decidedLine), not a tag on the step it let through.
func (tk *taskView) decisionFor(e *events.Entry) (decision, bool) {
	if e.Kind != events.Tool || e.CallID == "" {
		return decision{}, false
	}
	for _, d := range tk.decided {
		if d.call == e.CallID {
			return d, !tk.turnOver(d.turn)
		}
	}
	return decision{}, false
}

// turnOver reports whether the turn a user message's key starts is over:
// the task runs no longer, a turn came after it, or one is on its way.
func (tk *taskView) turnOver(turn string) bool {
	es := tk.session.Entries
	return !tk.session.Running() || turn != lastTurnKey(es) || tk.sending != "" && userMessages(es) <= tk.sentUsers
}

// decisionMark is the user's answer on a step's card, after the step's words:
// 已允许 in the tone of work done, 已拒绝 in the stopped one; what it let
// through is its tooltip.
func decisionMark(c *ui.Context, pal *palette, d decision) {
	t := c.Theme()
	col := pal.done
	if d.choice != "允许" {
		col = pal.stopped
	}
	ui.Text(c, d.answerLabel()).FontSize(10.5).FontWeight(600).Padding(1, 4).Radius(radS).Shrink(0).SingleLine().
		TextColor(tagInk(t, pal, col)).Background(col.Alpha(0.12)).Tooltip(d.answerText())
}

// decisionTag is, on a folded stretch's line, the answer given on one of its
// steps, as that step's own row says it.
func (s *Shell) decisionTag(c *ui.Context, pal *palette, tk *taskView, steps []*events.Entry) {
	for _, e := range steps {
		if d, ok := tk.decisionFor(e); ok {
			decisionMark(c, pal, d)
			return
		}
	}
}

// decidedLine is one answer the user gave on an approval, the receipt of
// it a turn keeps (你允许了：写到 …, or 你拒绝了), a quiet row of the turn on
// its grid: the permission's shield in the marks' column and its words
// where theirs start, opening, like any step, into what it let through.
func (s *Shell) decidedLine(c *ui.Context, pal *palette, tk *taskView, d decision) {
	t := c.Theme()
	key := fmt.Sprintf("decided:%d", d.n)
	open := tk.open[key]
	ui.Column(c).Key(key).Gap(2).Children(func() {
		row := fadeBlock(timelineRow(c).Label(d.expandLabel()).Cursor(ui.CursorPointer).Focusable().Transition(fade))
		if row.Hovered() {
			row.Background(pal.hover)
		}
		row.Children(func() {
			ui.Row(c).Size(slotW, slotW).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				ui.Icon(c, icShield).Size(12, 12).TextColor(pal.subtle)
			})
			ui.Text(c, d.answerText()).FontSize(12.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			stepChevron(c, pal, open)
			ui.Spacer(c)
		})
		if row.Clicked() {
			tk.open[key] = !open
		}
		if open {
			stepBody(c, func() {
				if d.command {
					terminal(c, pal, shortHomePaths(shortDir(d.doing)), "", "")
					return
				}
				codeBox(c, pal, d.doing, true)
			})
		}
	})
}

// settled reports whether a turn's work is all done: nothing streaming, no
// call at work, and words already came back.
func settled(run []*events.Entry) bool {
	answered := false
	for _, e := range run {
		if e.Streaming || e.Busy() {
			return false
		}
		if e.Kind == events.Assistant {
			answered = true
		}
	}
	return answered
}

// turnTrace draws one turn as a timeline: the model's words and the work
// that followed them, in the order they happened. Each stretch of work is
// one line that opens into its steps. A finished turn that did work opens
// with one line of all of it, its work open under it until the next turn
// starts and then folding into it, over what the user let through on its
// cards, the answer it ended on and the files it changed: the result reads
// apart from the work that led to it, and stays with its turn. plan is a
// turn whose last words are a plan its card (or the line that took the
// card's place) shows.
func (s *Shell) turnTrace(c *ui.Context, pal *palette, v *wsView, tk *taskView, run []*events.Entry, last bool, turn string, ch changes, placed map[int]bool, plan bool) {
	key := "turn:" + run[0].Key
	all := run
	// The thinking the turn opened with is its reply's head row, the one
	// that said 正在思考 before it came, and it stays over the rest of the
	// turn, folded or not.
	var think *events.Entry
	if run[0].Kind == events.Reasoning && strings.TrimSpace(run[0].Text) != "" {
		think, run = run[0], run[1:]
	}
	headOnly := func() {
		if think != nil {
			ui.Column(c).Key(key).Gap(12).Children(func() { s.replyHead(c, pal, v, tk, think) })
		}
	}
	if len(run) == 0 {
		headOnly()
		return
	}
	blocks := turnBlocks(turnSegments(run))
	running := last && (tk.session.Running() || tk.starting)
	live := running && tk.liveHere()
	// A runtime can still say running once the turn has answered. Work in
	// flight is what makes a turn live: the words are out, so the group is
	// done and says what it did, not what it is doing.
	if live && settled(all) && run[len(run)-1].Kind == events.Assistant {
		live = false
	}
	// The last stretch of words is the turn's conclusion; the words before
	// it are narration, drawn as the plain text they are.
	concl := -1
	agentsAt := -1
	liveAt := -1 // the block whose work is going on now
	total := 0
	for i := range blocks {
		if len(blocks[i].Texts) > 0 {
			concl = i
		}
		if len(blocks[i].Agents) > 0 {
			agentsAt = i
		}
		if len(blocks[i].Steps) > 0 {
			liveAt = i
		}
		total += len(blocks[i].Agents)
		for _, e := range blocks[i].Steps {
			if e.Kind == events.Tool {
				total++
			}
		}
	}
	// Only the work the turn ends on is going on now: once the model
	// speaks after it, that stretch is done and folds like any other.
	if !live || liveAt < agentsAt || liveAt != len(blocks)-1 {
		liveAt = -1
	}
	tk.noteIntents(blocks)
	// The plan the turn ends on is not drawn here; a turn that is only that
	// plan draws nothing at all.
	var hide *events.Entry
	if plan && concl >= 0 {
		hide = blocks[concl].Texts[len(blocks[concl].Texts)-1]
		if _, hit := tk.chat.reader.activeHit(hide.Key); hit {
			hide = nil // reveal even a plan behind a confirmation line
		} else if b := blocks[0]; len(blocks) == 1 && len(b.Texts) == 1 && len(b.Steps)+len(b.Agents) == 0 && b.Notice == nil {
			headOnly()
			return
		}
	}
	// How a finished turn ended other than completed: the notice it ends on.
	var tail *events.Entry
	if !running && len(blocks) > 0 {
		tail = blocks[len(blocks)-1].Notice
	}
	what, marked := "", false
	if tail != nil && stoppedByUser(tail) {
		what = s.markCut(v, tk, run, turn)
		for _, e := range run {
			marked = marked || e.Kind == events.Tool && tk.cut[e.Key]
		}
	}
	// A turn whose subagents still run, or with a call still at work (a
	// message put in before its end), is not over, however it ended.
	finished := !running && total > 0 && !(last && tk.session.AgentsRunning() > 0)
	for _, e := range run {
		finished = finished && !(e.Busy() && !tk.cut[e.Key])
	}
	// The answer a completed turn ended on: its last words, with no work
	// after them.
	ans := -1
	if finished && tail == nil && concl == len(blocks)-1 && len(blocks[concl].Steps) == 0 && len(blocks[concl].Agents) == 0 {
		ans = concl
	}
	md := s.replyMarkdown(pal, v, tk)
	caret := caretOn(run, live && !waitingOnUser(v, tk))
	// text draws a block's words: the conclusion in the reply's markdown,
	// narration as the plain text it is; words still coming end on a caret.
	text := func(b turnBlock, conclusion bool) {
		for _, e := range b.Texts {
			if e == hide {
				continue
			}
			e := e
			// The caret stands while these are the last words that show:
			// once a call follows them in a row of its own, that row speaks.
			writing := e == caret
			para := tk.chat.reader.mark(c, fadeBlock(ui.Column(c).Key(e.Key)).Selectable(), e.Key)
			tk.chat.reader.capture(para)
			para.Children(func() {
				hit := false
				s.inEntry(tk, e.Key, func() { hit = tk.chat.reader.markdownHit(c, e.Key, md) })
				if hit {
					return
				}
				reply, _ := workMarker(e.Text)
				msg := openUIMessage(reply, e.Streaming)
				switch {
				case !conclusion && !strings.ContainsAny(msg, "`~*_[]"):
					if writing {
						reply += streamCaret
					}
					orphanless(c, chatStyle(ui.Text(c, reply).TextColor(c.Theme().Text).Selectable(), pal, false), reply, pal.chatSize, para.LayoutBounds().W)
				case e.Streaming || writing:
					if writing {
						msg += streamCaret
					}
					s.inEntry(tk, e.Key, func() { tk.chat.reader.capture(markdown.Stream(c, msg, tk.liveMD)) })
				default:
					s.inEntry(tk, e.Key, func() { tk.chat.reader.capture(markdown.View(c, msg, md)) })
				}
			})
		}
	}
	// draw lays blocks out in order, the long turn's first ones behind one
	// line: 281 steps would render the same stretch every frame.
	draw := func(idx []int) {
		if n := len(idx) - turnBlocksShown; n > 0 && !tk.open["turnold:"+key] {
			s.turnOld(c, pal, tk, key, n)
			// A late approval can still point into the folded history.
			for _, i := range idx[:n] {
				if i == agentsAt {
					s.agentGroup(c, pal, v, tk, blocks[i].Agents)
				}
			}
			idx = idx[n:]
		}
		for _, i := range idx {
			b := blocks[i]
			if b.Notice != nil {
				// A turn the user stopped ends on 你停下了这一轮, with the way
				// on beside it: that is the whole state of the task.
				if stoppedByUser(b.Notice) {
					var resume func()
					if last && !running && b.Notice == tail {
						resume = func() { s.send(v, tk, "继续") }
					}
					s.stopRow(c, pal, b.Notice, what, marked, resume)
					continue
				}
				s.noticeRow(c, pal, v, tk, b.Notice, what, nil)
				continue
			}
			text(b, i == concl && !finished)
			// Work under the words the caret stands on has nothing to show
			// yet (a call still being written, the thinking): the caret
			// says the turn is at it, and no 正在思考 under the words reads
			// as if it came before them.
			if len(b.Steps) > 0 {
				s.decidedAt(tk, b.Steps, placed)
				if caret == nil || !slices.Contains(b.Texts, caret) {
					s.stepGroup(c, pal, v, tk, b.Steps, i == liveAt, ch)
				}
			}
			if len(b.Agents) > 0 {
				s.agentGroup(c, pal, v, tk, b.Agents)
			}
		}
	}
	// A finished turn of more than one step opens with its summary's line,
	// and its work shows under it while open: the latest turn's until the
	// next one starts, so what the user just watched stays where it was;
	// an earlier one's folded, unless it stopped or ended on an error or a
	// sub-agent of it failed, or the user opened some of its work while it
	// ran. A failed command does not open it: its summary wears the warning
	// mark, and a click shows which step failed.
	stopped := finished && tail != nil && stoppedByUser(tail)
	_, wrong := s.answeredBy(v, blocks)
	summed := finished && !stopped && (turnCount(tk, blocks).total != 1 || wrong)
	logKey := "log:" + all[0].Key
	open := true
	if summed {
		var seen bool
		if open, seen = tk.open[logKey]; !seen {
			open = last && !s.sendingShown(v, tk) || tail != nil || openedIn(tk, all)
			for _, b := range blocks {
				for _, e := range b.Agents {
					open = open || e.AgentStatus == "error"
				}
			}
		}
	}
	targeted := false
	if id := tk.chat.reader.target; id != "" {
		for _, line := range all {
			if line.Key == id {
				open, targeted = true, true
				if !tk.open["turnold:"+key] {
					// Not a fold the user pressed: the list holds no line
					// for it, and leaves no room under the end.
					tk.open["turnold:"+key] = true
					tk.thread.folds = foldsOpen(tk.open)
				}
				break
			}
		}
	}
	col := ui.Column(c).Key(key).Gap(12)
	shown := float32(0)
	if open {
		shown = 1
	}
	shown = col.Animate("open", shown, foldTime)
	if targeted {
		shown = 1 // the find anchor needs the full height on its first frame
	}
	col.Children(func() {
		if think != nil {
			s.replyHead(c, pal, v, tk, think)
		}
		if stopped {
			// A turn the user stopped says so once, in the row it ends on
			// with 继续 (noticeRow): no line over its work says it again,
			// and its work stays where it stood, each stretch on its line.
			work := make([]int, 0, len(blocks))
			for i := range blocks {
				if blocks[i].Notice != tail {
					work = append(work, i)
				}
			}
			draw(work)
			s.decidedLines(c, pal, tk, turn, placed)
			s.turnFiles(c, pal, v, tk, run, turn)
			draw([]int{len(blocks) - 1})
			return
		}
		if !finished {
			all := make([]int, len(blocks))
			for i := range blocks {
				all[i] = i
			}
			draw(all)
			// Words coming in say by themselves that the turn is at work.
			if live && liveAt < 0 && caret == nil && (agentsAt < 0 || tk.session.AgentsRunning() == 0) {
				s.liveRow(c, pal, v, tk)
			}
			if !running && last && !tk.isTerminal() && endedShort(tk.session) == nil && lastTurn(tk.session).didNothing() {
				var replies []*events.Entry
				for _, b := range blocks {
					replies = append(replies, b.Texts...)
				}
				s.idleTurnLine(c, pal, v, tk, replies)
			}
			return
		}
		if summed {
			s.turnSummary(c, pal, v, tk, blocks, turn, logKey, open)
		}
		var work []int
		for i := range blocks {
			if i != ans && (tail == nil || blocks[i].Notice != tail) {
				work = append(work, i)
			}
		}
		if open || shown > 0 {
			foldPanel(c, shown, 12, func() { draw(work) })
		}
		// What the user let through, or turned down, on the turn's cards
		// stays in the turn as a line of its own, folded or not.
		s.decidedLines(c, pal, tk, turn, placed)
		ui.Column(c).Key("result").Gap(8).Children(func() {
			if ans >= 0 {
				text(blocks[ans], true)
			}
			s.turnFiles(c, pal, v, tk, run, turn)
		})
		if tail != nil {
			draw([]int{len(blocks) - 1})
		}
	})
}

// foldTime is how long a turn's work takes to fold into its summary's line,
// or to open out of it.
const foldTime = 200 * time.Millisecond

// foldPanel draws fn in a column shown as tall as what fn draws times p,
// from 0 (folded) to 1 (open), clipping the rest: as a turn's work folds,
// what is under it comes up with it, as ui.Collapsible's panel does,
// rather than at once. The column takes the gap before it, its parent's,
// with it as it folds.
func foldPanel(c *ui.Context, p, gap float32, fn func()) {
	clip := ui.Column(c).Key("fold").Shrink(0)
	var inner ui.Element
	clip.Children(func() {
		inner = ui.Column(c).Gap(gap).Shrink(0)
		inner.Children(fn)
	})
	if p < 1 {
		clip.ClipY().Height(p*inner.LayoutBounds().H).Margin(-gap*(1-p), 0, 0, 0)
	}
}

// openedIn reports whether the user opened any of a turn's work: a fold, a
// step, the thinking or its subagents.
func openedIn(tk *taskView, run []*events.Entry) bool {
	for _, e := range run {
		for _, k := range []string{"fold:", "step:", "think:", "agents:"} {
			if tk.open[k+e.Key] {
				return true
			}
		}
	}
	return false
}

// streamCaret ends words still coming in, so a reply half written does not
// read as one cut short.
const streamCaret = "▏"

// caretOn is the words a turn at work ends on while nothing after them
// shows: the last reply, when all that follows it is thinking or a call the
// model is still writing, which have no row yet. Their caret stands for
// the turn's live line, which would sit under words that came before it.
func caretOn(run []*events.Entry, live bool) *events.Entry {
	if !live {
		return nil
	}
	for i := len(run) - 1; i >= 0; i-- {
		switch e := run[i]; {
		case e.Kind == events.Assistant:
			if strings.TrimSpace(e.Text) == "" {
				return nil
			}
			return e
		case e.Kind == events.Reasoning, e.Kind == events.Tool && e.Streaming:
		default:
			return nil
		}
	}
	return nil
}

// turnBlocksShown is how much of a long turn draws: the blocks before the
// last this many fold into one line above them.
const turnBlocksShown = 20

// turnOld is the fold a long turn keeps its first blocks behind, and a
// click to draw them all.
func (s *Shell) turnOld(c *ui.Context, pal *palette, tk *taskView, key string, n int) {
	t := c.Theme()
	k := "turnold:" + key
	fold := tk.open[k]
	label := txn("前面还有 %d 段 · 展开", n)
	row := timelineRow(c).Key(k).Label(label).Cursor(ui.CursorPointer).Focusable().Transition(fade)
	if row.Hovered() {
		row.Background(pal.hover)
	}
	row.Children(func() {
		stepGutter(c, pal, gutterNone)
		ui.Text(c, label).FontSize(12.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		stepChevron(c, pal, fold)
		ui.Spacer(c)
	})
	if row.Clicked() {
		tk.open[k] = !fold
	}
}

// stepGroup is one stretch of a turn's work under the words it followed:
// what it did in a line, and a click to see each step. The stretch at work
// shows its steps themselves (liveSteps).
func (s *Shell) stepGroup(c *ui.Context, pal *palette, v *wsView, tk *taskView, steps []*events.Entry, live bool, ch changes) {
	if live {
		s.liveSteps(c, pal, v, tk, steps, ch)
		return
	}
	t := c.Theme()
	key := "fold:" + steps[0].Key
	what, calls, failed, stopped := tk.foldSummary(steps)
	// A stop cut a step short: that is no failure of the work.
	for _, e := range steps {
		if tk.cut[e.Key] && e.Kind == events.Tool {
			if e.IsError {
				failed--
			}
			stopped++
		}
	}
	// A failure the work went on past (a later step of the turn worked)
	// is not where it stopped: it keeps its red on its own row, and the
	// group's line stays neutral, saying 1 条失败 in the muted ink.
	blocked := tk.blockingIn(steps)
	// A stretch of work with a failure in it stays folded like any other:
	// its line says 失败 in red, and a click shows the step and what it
	// printed. Opened, it stays as the user left it.
	open := tk.open[key]
	var thoughts []*events.Entry
	for _, e := range steps {
		if e.Kind == events.Reasoning {
			thoughts = append(thoughts, e)
		}
	}
	switch {
	case calls == 0 && len(thoughts) == 0:
		return
	case calls == 0:
		what = s.thinkLabel(c, tk, thoughts)
	case calls == 1:
		// One call reads as its own row did while it ran: the same words.
		for _, e := range steps {
			if e.Kind == events.Tool && commandTool(e.ToolName) {
				what, _ = s.stepLabel(v, tk, e)
				if open {
					what = shownOutcome(e, what)
				}
			}
		}
	}
	// How long the work took, when the window saw each of its calls run.
	var took time.Duration
	timed := calls > 0
	for _, e := range steps {
		if e.Kind != events.Tool {
			continue
		}
		d, ok := s.stepTime(tk, e)
		timed = timed && ok
		took += d
	}
	// One step a stop cut short says so in its mark alone, as its row does:
	// the stop's row under it says what was cut.
	parts := []string{what}
	if stopped > 0 && calls > 1 {
		parts = append(parts, fmt.Sprintf(tx("%d 个已停止"), stopped))
	}
	failWords := ""
	// An open group shows its failed steps, each already saying 失败 once:
	// the count belongs to the folded line alone.
	if failed > 0 && !open {
		failWords = fmt.Sprintf(tx("%d 条失败"), failed)
	}
	label := strings.Join(parts, " · ")
	if failWords != "" {
		label += " · " + failWords
	}
	ui.Column(c).Key(key).Gap(2).Children(func() {
		row := fadeBlock(timelineRow(c).Label(label).Cursor(ui.CursorPointer).Focusable().Transition(fade))
		if row.Hovered() {
			row.Background(pal.hover)
		}
		row.Children(func() {
			// A stretch the work stopped in never reads as done, and its
			// mark is the failed step's own, one colour for one failure; a
			// stretch it got past has no mark of done nor of failure.
			switch {
			case calls == 0:
				stepGutter(c, pal, gutterThink)
			case blocked == 0 && stopped == 0 && (failed > 0 || anyExited(steps)):
				stepGutter(c, pal, gutterNone)
			default:
				stepGutter(c, pal, groupGutter(blocked, stopped))
			}
			ink, failInk := t.TextMuted, pal.subtle
			if blocked > 0 {
				ink = inkOn(t, t.Danger, pal.content)
				failInk = ink
			}
			ui.Text(c, strings.Join(parts, " · ")).FontSize(12.5).TextColor(ink).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			if failWords != "" {
				ui.Text(c, "· "+failWords).FontSize(12.5).TextColor(failInk).SingleLine().Shrink(0)
			}
			if timed {
				ui.Text(c, clockWords(took)).FontSize(11.5).FontFeatures("tnum").TextColor(pal.subtle).Shrink(0)
			}
			s.decisionTag(c, pal, tk, steps)
			stepChevron(c, pal, open)
			ui.Spacer(c)
		})
		if row.Clicked() {
			tk.open[key] = !open
		}
		switch {
		case open && calls == 1 && len(thoughts) == 0:
			// One call's line is that step's own row: it opens straight to
			// what the step ran and printed, not to a row saying it again.
			for _, e := range steps {
				if e.Kind == events.Tool {
					ui.Column(c).Key("detail:" + e.Key).Children(func() {
						stepBody(c, func() { s.stepDetail(c, pal, v, tk, e, false) })
					})
				}
			}
		case open:
			s.turnSteps(c, pal, v, tk, steps, ch, false)
		}
	})
}

// liveSteps is the stretch of work going on now, one row per call in the
// words of what it is for: the call at work turns with its own clock, and
// between calls one line says what the turn is doing, with the turn's. Its
// last few calls show; the thinking keeps its own folded line, and a call
// waiting on its approval is left to its card, which says the same.
func (s *Shell) liveSteps(c *ui.Context, pal *palette, v *wsView, tk *taskView, steps []*events.Entry, ch changes) {
	key := "fold:" + steps[0].Key + "·live"
	rows := settledCalls(pendingOut(v, tk, callsOnly(steps)))
	asking := waitingOnUser(v, tk)
	if len(rows) == 0 && asking {
		return
	}
	busy := false
	for _, e := range rows {
		busy = busy || e.Busy()
	}
	ui.Column(c).Key(key).Gap(2).Children(func() {
		if len(rows) > 3 {
			all := "all:" + key
			label := fmt.Sprintf(tx("最近 3 条 · 展开全部 %d 条"), len(rows))
			if tk.open[all] {
				label = tx("只看最近 3 条")
			}
			if smallButton(c, btnGhost, label).AlignSelf(ui.Start).Clicked() {
				tk.open[all] = !tk.open[all]
			}
			if !tk.open[all] {
				rows = recentSteps(rows, 3)
			}
		}
		if len(rows) > 0 {
			s.turnSteps(c, pal, v, tk, rows, ch, true)
		}
		if !busy && !asking {
			s.liveLine(c, pal, v, tk)
		}
	})
}

// callsOnly is a stretch of work without its thinking: the calls a group at
// work shows while the model's thinking keeps its own folded line.
func callsOnly(steps []*events.Entry) []*events.Entry {
	out := make([]*events.Entry, 0, len(steps))
	for _, e := range steps {
		if e.Kind == events.Tool {
			out = append(out, e)
		}
	}
	return out
}

// settledCalls are the calls of a stretch the model has finished writing: a
// call still being written does not know yet what it is for, so its row
// waits for its words rather than standing as a bare 运行命令 that changes
// once they come; the turn's line says it is getting the step ready.
func settledCalls(steps []*events.Entry) []*events.Entry {
	kept := make([]*events.Entry, 0, len(steps))
	for _, e := range steps {
		if !e.Streaming {
			kept = append(kept, e)
		}
	}
	return kept
}

// pendingOut is a stretch of work without the calls waiting on their
// approval: their card stands in the conversation and says the same, and the
// row comes back once the answer is in.
func pendingOut(v *wsView, tk *taskView, steps []*events.Entry) []*events.Entry {
	as, _ := v.pending(tk)
	if len(as) == 0 {
		return steps
	}
	waiting := make(map[string]bool, len(as))
	for _, a := range as {
		if a.req.CallID != "" {
			waiting[a.req.CallID] = true
		}
	}
	kept := steps[:0]
	for _, e := range steps {
		if !waiting[e.CallID] {
			kept = append(kept, e)
		}
	}
	return kept
}

// recentSteps is the last n of a stretch of work: what a group at work
// shows while the calls before them rest collapsed.
func recentSteps(steps []*events.Entry, n int) []*events.Entry {
	if len(steps) <= n {
		return steps
	}
	return steps[len(steps)-n:]
}

// stepCount counts a turn's steps (its calls and its subagents): how many,
// how many failed with the work stopping there (blocking) and how many the
// user's stop cut short.
type stepCount struct{ total, failed, stopped int }

func turnCount(tk *taskView, blocks []turnBlock) stepCount {
	var n stepCount
	for _, b := range blocks {
		n.total += len(b.Agents)
		for _, e := range b.Agents {
			if e.AgentStatus == "error" {
				n.failed++
			}
		}
		for _, e := range b.Steps {
			if e.Kind != events.Tool {
				continue
			}
			n.total++
			switch {
			case tk.cut[e.Key]:
				n.stopped++
			case tk.blocking(e) || e.AgentStatus == "error":
				n.failed++
			}
		}
	}
	return n
}

// anyExited reports whether a stretch holds a command that ended on a
// non-zero exit the runtime did not mark failed (exitedNonZero): its line
// wears no check of done either.
func anyExited(steps []*events.Entry) bool {
	for _, e := range steps {
		if _, ok := exitedNonZero(e); ok {
			return true
		}
	}
	return false
}

// blockingIn counts the steps of a stretch the work stopped on (blocking):
// a failure a later step got past, or one a stop cut short, is not one.
func (tk *taskView) blockingIn(steps []*events.Entry) int {
	n := 0
	for _, e := range steps {
		if e.Kind == events.Tool && !tk.cut[e.Key] && (tk.blocking(e) || e.AgentStatus == "error") {
			n++
		}
	}
	return n
}

// groupGutter is the mark of a group of steps, read from the steps under
// it alone: the warning of a failed one, else the stop of one cut short,
// else done. How the turn itself ended is its own row's to say (the stop's,
// the error's), so a group never wears a mark its steps contradict.
func groupGutter(failed, stopped int) rowState {
	switch {
	case failed > 0:
		return gutterFail
	case stopped > 0:
		return gutterStop
	}
	return gutterDone
}

// turnSummary opens every finished turn of more than one step, over the
// answer it ended on: how many steps it took and how long it ran, after the
// mark its steps add up to (groupGutter), the same for the first turn and
// every one after it. A turn of one step has no such line (a fold of 共 1
// 步 over it says nothing the step does not) unless the line has a model
// to name (turnTrace decides), and shows its step. A click opens its work or
// folds it again. What the task has cost is the one cumulative figure in
// 看板's preview (taskTokens), never a turn's own line, which only the
// latest request's usage would back. The model that answered is in the
// line's tooltip, and stands in the line only when it is not the one the
// chip asked for.
func (s *Shell) turnSummary(c *ui.Context, pal *palette, v *wsView, tk *taskView, blocks []turnBlock, turn, key string, open bool) {
	t := c.Theme()
	answered, wrong := s.answeredBy(v, blocks)
	steps := turnCount(tk, blocks)
	parts := []string{txn("共 %d 步", steps.total)}
	if took := tk.turnTook[turn]; took >= 2*time.Second {
		parts = append(parts, tookWords(took))
	}
	label := strings.Join(parts, " · ")
	act := tx("展开步骤")
	if open {
		act = tx("收起步骤")
	}
	tip := act
	if answered != "" {
		tip += fmt.Sprintf(tx(" · 由 %s 回答"), s.modelTitle(answered))
	}
	row := fadeBlock(timelineRow(c).Key("foot:" + key).Label(label + " " + act).Tooltip(tip).
		Cursor(ui.CursorPointer).Focusable().Transition(fade))
	if row.Hovered() {
		row.Background(pal.hover)
	}
	mark := groupGutter(steps.failed, steps.stopped)
	for _, b := range blocks {
		if mark == gutterDone && anyExited(b.Steps) {
			mark = gutterNone
		}
	}
	row.Children(func() {
		stepGutter(c, pal, mark)
		ui.Text(c, label).FontSize(12.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…").MinWidth(0)
		if wrong {
			s.turnModelMark(c, pal, v, answered)
		}
		stepChevron(c, pal, open)
		ui.Spacer(c)
	})
	if row.Clicked() {
		tk.open[key] = !open
	}
}

// answeredBy is the model that answered a turn, as its replies name it, and
// whether it is another than the one the chip asks for.
func (s *Shell) answeredBy(v *wsView, blocks []turnBlock) (string, bool) {
	var replies []*events.Entry
	for _, b := range blocks {
		replies = append(replies, b.Texts...)
	}
	answered := turnModel(replies)
	asked := s.askedModel(v)
	return answered, answered != "" && asked != "" && !sameModel(answered, asked)
}

// markCut marks the steps of a turn the user stopped that the stop cut
// short (its last call, if it failed or never finished, and any call left
// unfinished), so their mark reads cut short rather than failed or still at
// work, and says what was cut: that call's words, or what was on its way
// when the stop came (stopWhat), when the runtime dropped a call never made.
func (s *Shell) markCut(v *wsView, tk *taskView, run []*events.Entry, turn string) string {
	what := ""
	lastCall := true
	for i := len(run) - 1; i >= 0; i-- {
		e := run[i]
		if e.Kind != events.Tool || e.Agent != "" {
			continue
		}
		if !e.Done || (lastCall && e.IsError) {
			if tk.cut == nil {
				tk.cut = map[string]bool{}
			}
			tk.cut[e.Key] = true
			if what == "" {
				what, _ = s.stepLabel(v, tk, e)
			}
		}
		lastCall = false
	}
	if what == "" {
		what = tk.stopWhat[turn]
	}
	return what
}

// lastCut is what the stop that ended the task's last turn cut short, as its
// stop row says it ("" when nothing was).
func (s *Shell) lastCut(v *wsView, tk *taskView) string {
	es := tk.session.Entries
	start := 0
	for i := len(es) - 1; i >= 0; i-- {
		if es[i].Kind == events.User {
			start = i + 1
			break
		}
	}
	return s.markCut(v, tk, es[start:], lastTurnKey(es))
}

// timelineRow is a row of a turn's timeline on its grid: every row (a step,
// a fold, the thinking, an answer given on a card, the live line, the stop,
// a turn's summary) starts on the prose's left edge with its mark's slot,
// then its words, and a row that opens ends its words with its chevron
// (stepChevron). Marks and words each stand in one column whatever row they
// are in, the marks on the edge the prose starts at, so nothing moves
// sideways as one row takes another's place (正在思考 becoming 思考 N 秒);
// a row with no mark keeps the slot. The pill it lights under the pointer
// reaches 4 DIPs past it.
func timelineRow(c *ui.Context) ui.Element {
	return ui.Row(c).Height(24).Gap(slotGap).Padding(0, 4).Margin(0, -4).Radius(6).AlignItems(ui.Center)
}

// The grid's slots: a mark's width, and the gap after it.
const (
	slotW   float32 = 12
	slotGap float32 = 8
)

// stepBody is what a row of the timeline opens into, under its words'
// column: a command, a diff, what a call printed.
func stepBody(c *ui.Context, body func()) {
	ui.Column(c).Key("detail").Padding(2, 0, 4, slotW+slotGap).Children(body)
}

// turnModel is the model that answered the turn, as the runtime named it in
// its replies ("" when it names none).
func turnModel(replies []*events.Entry) string {
	for i := len(replies) - 1; i >= 0; i-- {
		if replies[i].Model != "" {
			return replies[i].Model
		}
	}
	return ""
}

// askedModel is the model the task's chip asks for, "" when the window names
// none (an organisation's workspace runs with what the organisation gives).
func (s *Shell) askedModel(v *wsView) string {
	if v == nil || v.ws.OwnerName() != workspace.Personal {
		return ""
	}
	if m, _, ok := s.pickedModel(v.tasks[v.current]); ok {
		return m.ID
	}
	def := s.defaultCred()
	if def == nil {
		return ""
	}
	m, _ := s.runModel(*def)
	return m.ID
}

// sameModel reports whether two names are one model: a route names it
// provider/model where a service names it model.
func sameModel(a, b string) bool {
	if a == b {
		return true
	}
	return strings.HasSuffix(a, "/"+b) || strings.HasSuffix(b, "/"+a)
}

// turnModelMark is the model that answered, small after a turn's line; when
// the chip asked for another one, it says so, for the answer is not the
// model the window chose.
func (s *Shell) turnModelMark(c *ui.Context, pal *palette, v *wsView, answered string) {
	t := c.Theme()
	asked := s.askedModel(v)
	word := s.modelTitle(answered)
	// Two releases of one model read alike by their friendly names: the
	// mismatch keeps the releases, or it would name one model twice.
	got, want := s.modelTitle(answered), s.modelTitle(asked)
	if got == want {
		got, want = s.modelRelease(answered), s.modelRelease(asked)
	}
	if asked != "" && !sameModel(answered, asked) {
		word = tx("实际 ") + got + tx("（选的 ") + want + tx("）")
	}
	e := ui.Text(c, word).FontSize(11.5).TextColor(pal.subtle).Shrink(0).SingleLine()
	if asked != "" && !sameModel(answered, asked) {
		e.TextColor(t.Danger).Tooltip(tx("这一轮是 ") + got + tx(" 答的，不是芯片选的 ") + want)
	}
}

// idleTurnLine is a turn that ended having done nothing, where a turn's
// summary line stands: it says so, names the model that answered, and sends
// the task on again — the task is stuck, not done.
func (s *Shell) idleTurnLine(c *ui.Context, pal *palette, v *wsView, tk *taskView, replies []*events.Entry) {
	t := c.Theme()
	answered := turnModel(replies)
	key := "idle:" + tk.meta.ID
	timelineRow(c).Key(key).Height(28).Children(func() {
		stepGutter(c, pal, gutterFail)
		ui.Text(c, tx(wordIdle)).FontSize(13).TextColor(t.Danger).SingleLine()
		ui.Text(c, tx("没有调用任何工具")).FontSize(12).TextColor(pal.subtle).Shrink(0)
		if answered != "" {
			s.turnModelMark(c, pal, v, answered)
		}
		if smallButton(c, btnSecondary, tx("继续")).Key(key + ":go").Clicked() {
			s.send(v, tk, "继续")
		}
		ui.Spacer(c)
	})
}

// turnSteps is a turn's work opened: each step in a word, the thinking as
// it was written, and a click on a call opens what it printed.
// flat lays the steps out with no thread of their own: the stretch at work,
// whose steps stand in the turn's column with no line over them.
func (s *Shell) turnSteps(c *ui.Context, pal *palette, v *wsView, tk *taskView, steps []*events.Entry, ch changes, flat bool) {
	list := func() {
		for _, e := range tk.failedFirst(steps) {
			e := e
			switch e.Kind {
			case events.Reasoning:
				s.thinkingRow(c, pal, tk, e)
			case events.Compaction:
				timelineRow(c).Key(e.Key).Children(func() {
					stepGutter(c, pal, gutterNone)
					ui.Text(c, tx("压缩了上下文")).FontSize(12.5).TextColor(pal.subtle)
				})
			default:
				s.stepRow(c, pal, v, tk, e, ch)
			}
		}
	}
	if flat {
		ui.Column(c).Key("steps").Gap(1).Children(list)
		return
	}
	// The steps of a fold hang from its mark by a thread, each on the grid
	// again from its fold's words' column.
	const thread = slotW / 2
	ui.Column(c).Key("steps").Padding(0, 0, 2, 0).Children(func() {
		ui.Column(c).Gap(1).Margin(0, 0, 0, thread-1).Padding(2, 0, 2, slotW+slotGap-thread).
			BorderWidth(0, 0, 0, 1).BorderColor(pal.hairline).Children(list)
	})
}

// failedFirst puts the steps that failed at the top of their group, in the
// order they failed, and the rest after them as they came: the group is open
// because something failed, so that is what the reader sees first.
func (tk *taskView) failedFirst(steps []*events.Entry) []*events.Entry {
	failed := 0
	for _, e := range steps {
		if tk.unresolved(e) {
			failed++
		}
	}
	if failed == 0 || failed == len(steps) {
		return steps
	}
	out := make([]*events.Entry, 0, len(steps))
	for _, e := range steps {
		if tk.unresolved(e) {
			out = append(out, e)
		}
	}
	for _, e := range steps {
		if !tk.unresolved(e) {
			out = append(out, e)
		}
	}
	return out
}

// stepRow is one tool call of a turn's work in a word: what the call says
// it does, else the first part of its command, and the lines it changed; a
// click opens what it printed.
func (s *Shell) stepRow(c *ui.Context, pal *palette, v *wsView, tk *taskView, e *events.Entry, ch changes) {
	t := c.Theme()
	key := "step:" + e.Key
	note := tk.commandNote(e)
	// A call that failed stays one line, marked 失败: the exit code and
	// what it printed show on a click, never by themselves.
	open := tk.open[key]
	brief, mono := s.stepLabel(v, tk, e)
	cut := tk.cut[e.Key]
	if open {
		brief = shownOutcome(e, brief)
	}
	busy := e.Busy() && !cut
	_, exited := exitedNonZero(e)
	row := fadeBlock(timelineRow(c).Key(key).Label(brief).Cursor(ui.CursorPointer).Focusable().Transition(fade))
	if row.Hovered() {
		row.Background(pal.hover)
	}
	row.Children(func() {
		// Every step's state stands in the one gutter before its words: the
		// spinner while it runs, a check once it is done, so the words never
		// move as it ends.
		switch {
		case cut:
			stepGutter(c, pal, gutterStop)
		case busy:
			stepGutter(c, pal, gutterRun)
		case note == recoveredCommand:
			stepGutter(c, pal, gutterDone)
		case note != "":
			stepGutter(c, pal, gutterNone)
		case e.IsError:
			stepGutter(c, pal, gutterFail)
		case exited:
			stepGutter(c, pal, gutterNone)
		default:
			stepGutter(c, pal, gutterDone)
		}
		// The step at work stands out; the ones done step back.
		txt := ui.Text(c, brief).FontSize(12.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		path, isPath := stepBrief(e)
		if isPath && mono && path != brief && v != nil {
			txt.Tooltip(absIn(taskDir(v, tk), path))
		}
		if busy {
			txt.TextColor(t.Text).FontWeight(500)
		}
		// How long it has been at it follows its words, and how long it took
		// once it is done.
		if d, ok := s.stepTime(tk, e); ok {
			ui.Text(c, clockWords(d)).FontSize(11.5).FontFeatures("tnum").TextColor(pal.subtle).Shrink(0)
		}
		// A failed step says so in a word, not only in its icon's color —
		// once: an open command's block already reads 命令失败（代码 N）. A
		// step a stop cut short says it in its mark alone: the stop's row
		// under it says what was cut. A step the user answered on its card
		// carries the answer (已允许) rather than a row of its own.
		d, decided := tk.decisionFor(e)
		switch {
		case decided:
			decisionMark(c, pal, d)
		case note != "":
			markTag(c, pal, pal.subtle, tx(note))
		case e.IsError && !cut && !(open && failedCommand(e)):
			markTag(c, pal, t.Danger, tx("失败"))
		}
		// What the step touched, after its words: the file's type, and the
		// lines it gained and lost. The row says all of it, so the diff
		// under it goes straight to the lines.
		if isPath && mono && toolVerb(e.ToolName) != "运行命令" {
			fileTypeTag(c, pal, path)
		}
		if st, ok := ch.steps[e.Key]; ok && !e.Streaming {
			changeStat(c, pal, pal.content, st.added, st.removed)
		}
		stepChevron(c, pal, open)
		ui.Spacer(c)
	})
	if row.Clicked() {
		tk.open[key] = !open
	}
	if open {
		ui.Column(c).Key("detail:" + e.Key).Children(func() {
			stepBody(c, func() { s.stepDetail(c, pal, v, tk, e, note != "" || cut) })
		})
	}
}

// stepLabel is a step's row in words, the same from the moment it starts to
// after it ends: what the call says it does, else the words of its command,
// else what the model said it was about to do; its paths read from the
// task's folder (or ~). mono reports that the words are a path.
func (s *Shell) stepLabel(v *wsView, tk *taskView, e *events.Entry) (string, bool) {
	brief, mono := stepBrief(e)
	if commandTool(e.ToolName) && tk.commandNote(e) == "" {
		brief += commandOutcome(e)
	}
	if brief == "" {
		brief = tx(toolVerb(e.ToolName))
	}
	if strings.HasPrefix(brief, tx("运行命令")) && tk != nil {
		if said := tk.intents[e.Key]; said != "" {
			brief, mono = said+strings.TrimPrefix(brief, tx("运行命令")), false
		}
	}
	// A file the user attached is in Alcove's data: by its name.
	if s.App != nil && mono && strings.HasPrefix(brief, filepath.Join(s.App.Layout.Root, "attachments")+string(filepath.Separator)) {
		return tx("附件 ") + filepath.Base(brief), false
	}
	dir := ""
	if v != nil {
		dir = taskDir(v, tk)
	}
	// A file outside the task's folder is named as a place, not as a path
	// out of it (placeOf); the row's tooltip has the path.
	if name, where := placeOf(brief, dir); mono && where != "" {
		return name + " · " + where, mono
	}
	return workPaths(brief, dir), mono
}

// statedIntent is what the words before a step said it was about to do: their
// last sentence, short.
func statedIntent(text string) string {
	reply, _ := workMarker(text)
	parts := strings.FieldsFunc(strings.TrimSpace(reply), func(r rune) bool { return strings.ContainsRune("。！？!?\n", r) })
	for i := len(parts) - 1; i >= 0; i-- {
		if p := strings.Trim(strings.TrimSpace(parts[i]), "，,：:；;—"); p != "" && !strings.ContainsAny(p, "`*[]") {
			return clip(p, 60)
		}
	}
	return ""
}

// stepTime is how long a step has run, while it runs, or how long it took
// once it is done or cut short (trackSteps), when the window saw it run.
func (s *Shell) stepTime(tk *taskView, e *events.Entry) (time.Duration, bool) {
	if at, ok := tk.stepAt[e.Key]; ok && e.Busy() {
		return max(0, s.nowT().Sub(at)), true
	}
	d, ok := tk.stepTook[e.Key]
	return d, ok
}

// rowState is the state a step's row shows in its gutter.
type rowState uint8

const (
	gutterNone rowState = iota
	gutterRun
	gutterDone
	gutterFail
	gutterStop  // cut short by the user's stop
	gutterThink // the model's thinking, with no call
)

// stepChevron is the chevron of a row of the turn's timeline that opens,
// right after its words (timelineRow), turned down while the row is open.
func stepChevron(c *ui.Context, pal *palette, open bool) {
	ui.Row(c).Size(slotW, slotW).Shrink(0).AlignItems(ui.Center).Justify(ui.Start).Children(func() {
		arrow := ui.Icon(c, icChevron).Size(10, 10).TextColor(pal.subtle).Shrink(0)
		target := float32(-90)
		if open {
			target = 0
		}
		arrow.Rotate(arrow.AnimateTo("turn", target, ui.Snappy))
	})
}

// stepGutter is the one column every row of a turn's timeline keeps for its
// state, right after the chevron: one width whatever stands in it, so a row's
// words start at the same place running, done, failed or with no mark.
func stepGutter(c *ui.Context, pal *palette, g rowState) {
	t := c.Theme()
	ui.Row(c).Size(slotW, slotW).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		switch g {
		case gutterRun:
			ui.Spinner(c).Size(11, 11).TextColor(t.TextMuted)
		case gutterDone:
			ui.Icon(c, icCheck).Size(12, 12).TextColor(pal.subtle)
		case gutterFail:
			ui.Icon(c, icAlert).Size(12, 12).TextColor(t.Danger)
		case gutterStop:
			stateMark(c, pal, markStop)
		case gutterThink:
			ui.Icon(c, icBulb).Size(12, 12).TextColor(pal.subtle)
		}
	})
}

// stepBrief is a tool call in a word for its turn's list: what the call
// says it does (a command's own 说明 first), else a sentence made of the
// command, or the file it touched; mono reports that the word is a path.
// A command's line never carries the command itself: that, its paths and
// its exit code are behind the click.
func stepBrief(e *events.Entry) (brief string, mono bool) {
	if w := botToolWords(e); w != "" {
		return w, false
	}
	if d := strings.TrimSpace(jsonString(e.Args, "description")); d != "" {
		if sensitiveTerminalLine.MatchString(d) {
			return tx("运行命令"), false
		}
		return oneLine(d), false
	}
	switch toolVerb(e.ToolName) {
	case "运行命令":
		if w := commandWords(firstString(e.Args, "command", "cmd")); w != "" {
			return w, false
		}
		return tx("运行命令"), false
	case "读取文件", "写入文件", "修改文件", "查看目录":
		// The user's home is ~ in a step, as in any path the window shows.
		return shortDir(oneLine(argPath(e.Args))), true
	}
	return entrySummary(*e), true
}

// stepDoing is a step at work in the words of what it is for: what a
// command says it does, else the verb alone; another call's verb and what
// it works on. A command itself, and arguments the model is still writing,
// never stand in the line: the command is behind the step's click.
func stepDoing(e *events.Entry) string {
	if w := botToolWords(e); w != "" {
		return w
	}
	verb := tx(toolVerb(e.ToolName))
	if commandTool(e.ToolName) {
		if d := strings.TrimSpace(jsonString(e.Args, "description")); d != "" && !sensitiveTerminalLine.MatchString(d) {
			return clip(oneLine(d), 60)
		}
		return verb
	}
	if e.Streaming {
		return verb
	}
	return strings.TrimSpace(verb + " " + clip(entrySummary(*e), 60))
}

// shownOutcome is a step's words once its command block is open under them:
// the block's head says 命令失败（代码 N）, so the words do not say it again.
func shownOutcome(e *events.Entry, brief string) string {
	if !failedCommand(e) {
		return brief
	}
	return strings.TrimSuffix(brief, commandOutcome(e))
}

// A pipeline can succeed even though an early command was missing.
func commandOutcome(e *events.Entry) string {
	if !e.Done {
		return ""
	}
	if strings.Contains(e.Result, "command not found:") || strings.Contains(e.Result, ": command not found") {
		return tx(" · 未找到命令")
	}
	if code, ok := commandExit(e); e.IsError && ok {
		return tx(" · 命令失败（代码 ") + code + "）"
	}
	if code, ok := exitedNonZero(e); ok {
		return tx(" · 命令失败（代码 ") + code + "）"
	}
	return ""
}

// exitedNonZero is a command the runtime did not mark failed whose result
// still ends on a non-zero exit (dsh's 「exit status 1」, or its exit code):
// its row says how it ended and wears no check of done.
func exitedNonZero(e *events.Entry) (string, bool) {
	if e.IsError || !e.Done || !commandTool(e.ToolName) {
		return "", false
	}
	if e.ExitCode != nil {
		return strconv.Itoa(*e.ExitCode), *e.ExitCode != 0
	}
	out := strings.TrimRight(e.Result, "\n")
	last := out[strings.LastIndex(out, "\n")+1:]
	if !exitLine.MatchString(last) {
		return "", false
	}
	code, ok := exitStatus(last)
	return code, ok && strings.Trim(code, "0") != ""
}

// commandWords is a command in a person's words: 运行 and what it runs, the
// lead and at most one word after it, never a flag or a path. A command the
// model gave no description for still reads as a sentence, and the paths in
// it stay behind the click.
func commandWords(cmd string) string {
	// A path under the home folder is no secret, however long: it reads
	// as ~ before the line is checked for one.
	head := shortHomePaths(shortDir(commandHead(innerCommand(cmd))))
	if sensitiveTerminalLine.MatchString(head) {
		return tx("运行命令")
	}
	words := strings.Fields(head)
	if len(words) == 0 {
		return ""
	}
	// A shell's own word (a loop, a test, a group) names no program: the
	// sentence would be a stub of the command.
	switch words[0] {
	case "for", "while", "until", "if", "case", "do", "then", "function", "select", "{", "(", "[", "[[", "!":
		return ""
	}
	keep := []string{words[0]}
	for _, w := range words[1:] {
		// A flag, a path or a shell's own word is not part of the sentence.
		if strings.HasPrefix(w, "-") || strings.ContainsAny(w, "/\\&|;<>") {
			break
		}
		keep = append(keep, w)
		break
	}
	return tx("运行 ") + strings.Join(keep, " ")
}

// commandHead is the first of a command's parts: what stands before the
// &&, ; or | that joins it to the rest.
func commandHead(cmd string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(cmd), "\n")
	for _, sep := range []string{"&&", ";", "|"} {
		if i := strings.Index(first, sep); i >= 0 {
			first = first[:i]
		}
	}
	return strings.TrimSpace(first)
}

// tookWords says how long a turn took, in the unit a person would say it.
func tookWords(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf(tx("%d 秒"), max(1, int(d.Round(time.Second)/time.Second)))
	case d < time.Hour:
		return fmt.Sprintf(tx("%d 分钟"), int(d.Round(time.Minute)/time.Minute))
	}
	return fmt.Sprintf(tx("%d 小时 %d 分钟"), int(d/time.Hour), int(d/time.Minute)%60)
}

// liveHere reports whether the conversation itself says what a task at work
// is doing: a terminal session with the program's screen of its own says it
// there instead.
func (tk *taskView) liveHere() bool { return !tk.isTerminal() || tk.term == nil }

// thinkingRow is one stretch of the model's thinking among a turn's steps:
// folded to its first words, as it is by default, or opened in full.
func (s *Shell) thinkingRow(c *ui.Context, pal *palette, tk *taskView, e *events.Entry) {
	txt := strings.TrimSpace(e.Text)
	if txt == "" {
		return
	}
	t := c.Theme()
	key := "think:" + e.Key
	open := tk.open[key]
	label := s.thinkLabel(c, tk, []*events.Entry{e})
	ui.Column(c).Key(key).Children(func() {
		row := fadeBlock(timelineRow(c).Label(label).Cursor(ui.CursorPointer).Focusable().Transition(fade))
		if row.Hovered() {
			row.Background(pal.hover)
		}
		row.Children(func() {
			stepGutter(c, pal, gutterThink)
			ui.Text(c, label).FontSize(12.5).TextColor(t.TextMuted).Shrink(0)
			if !open {
				ui.Text(c, oneLine(txt)).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			}
			stepChevron(c, pal, open)
			ui.Spacer(c)
		})
		if row.Clicked() {
			tk.open[key] = !open
		}
		if open {
			ui.Text(c, txt).FontSize(12.5).LineHeight(1.55).TextColor(t.TextMuted).Selectable().Padding(2, 0, 4, slotW+slotGap)
		}
	})
}

// thinkLabel is stretches of the model's thinking in words: how long they
// went on (思考 N 秒, counting while one still does), or 思考 alone when the
// window did not see them come in.
func (s *Shell) thinkLabel(c *ui.Context, tk *taskView, es []*events.Entry) string {
	var took time.Duration
	for _, e := range es {
		d, ok := s.thinkTime(tk, e)
		if !ok {
			return tx("思考")
		}
		if _, live := tk.stepAt[e.Key]; live {
			c.After(time.Second - d%time.Second)
		}
		took += d
	}
	return tx("思考 ") + clockWords(took)
}

// thinkTime is how long a stretch of thinking has gone on while it still
// does, or went on once it ended (trackSteps), when the window saw it.
func (s *Shell) thinkTime(tk *taskView, e *events.Entry) (time.Duration, bool) {
	if at, ok := tk.stepAt[e.Key]; ok {
		return max(0, s.nowT().Sub(at)), true
	}
	d, ok := tk.stepTook[e.Key]
	return d, ok
}

// replyHead is the row the executor's reply opens on, from the moment the
// message is sent: its picture and name in the timeline's columns, then
// what it is doing — 正在思考 and the seconds the turn has run, until its
// thinking comes in, when the same row, in the same place and at the same
// height, says how long it has thought and opens into what it thought.
// think is the thinking the turn opened with, nil before it comes.
func (s *Shell) replyHead(c *ui.Context, pal *palette, v *wsView, tk *taskView, think *events.Entry) {
	t := c.Theme()
	name := s.executorName(tk)
	key, label, thought, open := "reply-head", name, "", false
	if think != nil {
		key = "think:" + think.Key
		open = tk.open[key]
		thought = s.thinkLabel(c, tk, []*events.Entry{think})
		label = name + " · " + thought
	}
	ui.Column(c).Key(key).Children(func() {
		row := fadeBlock(timelineRow(c).Key("head").Label(label))
		if think != nil {
			row.Cursor(ui.CursorPointer).Focusable().Transition(fade)
			if row.Hovered() {
				row.Background(pal.hover)
			}
		}
		row.Children(func() {
			// The picture stands in the marks' column, a little larger
			// than a mark, so the name starts where the words do.
			ui.Row(c).Size(slotW, slotW).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				s.executorMark(c, tk.meta.RuntimeKind(), 16)
			})
			ui.Text(c, name).FontSize(12.5).FontWeight(600).TextColor(t.Text).SingleLine().Shrink(0)
			dot := func() { ui.Text(c, "·").FontSize(12.5).TextColor(pal.subtle).Shrink(0) }
			switch {
			case think != nil:
				dot()
				ui.Text(c, thought).FontSize(12.5).FontFeatures("tnum").TextColor(t.TextMuted).SingleLine().Shrink(0)
				stepChevron(c, pal, open)
			case waitingOnUser(v, tk):
				// A card the turn waits on says what for, right under it.
			default:
				dot()
				ui.Text(c, tx(wordThinking)).FontSize(12.5).TextColor(t.TextMuted).SingleLine().Shrink(0)
				if began := tk.turnBegan(); !began.IsZero() {
					dot()
					d := max(0, s.nowT().Sub(began))
					c.After(time.Second - d%time.Second)
					ui.Text(c, clockWords(d)).Key("turn-clock").FontSize(12).FontFeatures("tnum").TextColor(pal.subtle).
						Tooltip(tx("这一轮已运行的时间")).SingleLine().Shrink(0)
				}
			}
			ui.Spacer(c)
		})
		if think == nil {
			return
		}
		if row.Clicked() {
			tk.open[key] = !open
		}
		if open {
			ui.Text(c, strings.TrimSpace(think.Text)).FontSize(12.5).LineHeight(1.55).TextColor(t.TextMuted).Selectable().Padding(2, 0, 4, slotW+slotGap)
		}
	})
}

// replyMarkdown is how the task's replies are drawn: pictures they name by
// a path in the task's folder (or anywhere, by an absolute one) show.
func (s *Shell) replyMarkdown(pal *palette, v *wsView, tk *taskView) *markdown.Options {
	dir := taskDir(v, tk)
	if tk.md == nil || tk.mdBase != pal.md || tk.mdDir != dir {
		draft := func() *string {
			if s.readOnly(tk) || s.envBlocks(tk) || tk.meta.HeldBy != "" || tk.meta.HandedTo != "" {
				return nil
			}
			return &tk.input
		}
		options := func(streaming bool) *markdown.Options {
			return &markdown.Options{Theme: pal.md.Theme, Extensions: pal.md.Extensions,
				OnLink: s.replyLink(pal.md.OnLink, v, dir), LoadImage: markdown.FileImages(dir), Code: s.replyBlocks(pal, draft, streaming)}
		}
		tk.md, tk.liveMD = options(false), options(true)
		tk.mdBase, tk.mdDir = pal.md, dir
	}
	tk.md.Block, tk.liveMD.Block = pal.md.Block, pal.md.Block
	return tk.md
}

// liveRow is a turn at work between its steps as one line, in the place
// the next will stand: the thinking orb while it works, and the 等你 diamond when
// what it is doing is waiting on the user, which is not work. Before
// anything comes back, the reply's head row (replyHead) says it instead.
func (s *Shell) liveRow(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	// A card the turn waits on says what it waits for, right under it.
	if as, qs := v.pending(tk); len(as)+len(qs) > 0 {
		return
	}
	ui.Column(c).Key("live").Children(func() { s.liveLine(c, pal, v, tk) })
}

// liveLine is what a turn at work is doing now in one line; its mark, the
// thinking orb (orb.go), stands where the steps' do. How long the turn has run is said once: a task's
// header chip counts it (taskState), so the line under it does not; a bot's
// turn, with no such header, counts it here once it is more than a moment.
func (s *Shell) liveLine(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	t := c.Theme()
	asking := waitingOnUser(v, tk)
	timelineRow(c).Key("live-line").Children(func() {
		// Its mark stands in the steps' gutter, on the prose's edge, so the
		// rows that replace it start where it started.
		if asking {
			stateMark(c, pal, markWait)
		} else {
			thinkingOrb(c, pal, liveOrb(tk))
		}
		ui.Text(c, nowLine(v, tk, moodWorking)).FontSize(12.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		if !asking && tk.botTurn && !tk.turnAt.IsZero() {
			if d := s.nowT().Sub(tk.turnAt); d < liveClockAfter {
				c.After(liveClockAfter - d)
			} else {
				ui.Text(c, "·").FontSize(12.5).TextColor(pal.subtle).Shrink(0)
				s.turnClock(c, pal, tk)
			}
		}
		ui.Spacer(c)
	})
}

// liveClockAfter is how long a turn runs before its live line counts the
// seconds: a wait of a moment needs no clock.
const liveClockAfter = 3 * time.Second

// waitingOnUser is a live turn held on an approval or a question: it is not
// working, so it gets the 等你 mark and no running clock.
func waitingOnUser(v *wsView, tk *taskView) bool {
	as, qs := v.pending(tk)
	return len(as)+len(qs) > 0 || v.waiting(tk)
}

// turnClock is how long the turn now running has run, right after the words
// that say what it is doing, ticking each second: a spinner alone does not
// say whether the work is a few seconds in or has been going for minutes.
func (s *Shell) turnClock(c *ui.Context, pal *palette, tk *taskView) {
	if tk.turnAt.IsZero() {
		return
	}
	d := max(0, s.nowT().Sub(tk.turnAt))
	c.After(time.Second - d%time.Second)
	ui.Text(c, clockWords(d)).Key("turn-clock").FontSize(12).FontFeatures("tnum").TextColor(pal.subtle).
		Tooltip(tx("这一轮已运行的时间")).SingleLine().Shrink(0)
}

// clockWords is a running turn's or step's time to the second. Both clocks
// read it, cut down to the whole second (and never under 1, which would read
// as not started), so a step never reads longer than the turn it runs in.
func clockWords(d time.Duration) string {
	n := max(1, int(d/time.Second))
	switch {
	case n < 60:
		return fmt.Sprintf(tx("%d 秒"), n)
	case n < 3600:
		return fmt.Sprintf(tx("%d 分 %02d 秒"), n/60, n%60)
	}
	return fmt.Sprintf(tx("%d 小时 %02d 分"), n/3600, n/60%60)
}

// noticeRow is how a turn that did not complete ended, on its own line,
// with why under it, to read and copy.
// noticeRow draws a turn's notice: what happened, and for a failure the way
// out, with the service's own words behind 详情. resume, when not nil, is the
// way on for a turn the user stopped themselves.
func (s *Shell) noticeRow(c *ui.Context, pal *palette, v *wsView, tk *taskView, e *events.Entry, what string, resume func()) {
	t := c.Theme()
	head, why := noticeParts(e.Text)
	if e.IsError {
		f := noticeFailure(head, why)
		if tk != nil && s.envBlocks(tk) {
			// A task whose own executor is gone says that once, in the one
			// card at its foot. The turn the card speaks for is not repeated
			// here; a turn before it keeps its words, muted and without a
			// mark, as a record.
			if n := len(tk.session.Entries); n > 0 && tk.session.Entries[n-1] == e {
				return
			}
			s.quietFailure(c, pal, "err:"+e.Key, f)
			return
		}
		var retry func()
		if resume == nil && tk != nil {
			retry = func() { s.retryTurn(v, tk) }
		}
		s.errorCard(c, pal, "err:"+e.Key, f, retry)
		return
	}
	if stoppedByUser(e) {
		s.stopRow(c, pal, e, what, false, resume)
		return
	}
	ui.Column(c).Key(e.Key).Gap(2).Children(func() {
		timelineRow(c).Tooltip(e.Text).Children(func() {
			stepGutter(c, pal, gutterNone)
			ui.Text(c, head).FontSize(12.5).FontWeight(500).TextColor(t.Text.Mix(t.TextMuted, 0.35)).SingleLine().Ellipsis("…").Selectable().MinWidth(0)
		})
		if why != "" {
			ui.Text(c, why).FontSize(12.5).LineHeight(1.5).TextColor(t.TextMuted).Selectable().Padding(0, 0, 0, slotW+slotGap)
		}
	})
}

// stopRow is a turn the user stopped: one quiet row of its timeline, not a
// card, that says so, with the way on right after the words. The task rests
// here and the box takes what to do next as well, so 继续 is no main action.
// The step the stop cut short says so in its own mark (marked): the row then
// has no mark and does not name the step again; where no step shows it, the
// row keeps the mark and says what was cut (what).
func (s *Shell) stopRow(c *ui.Context, pal *palette, e *events.Entry, what string, marked bool, resume func()) {
	t := c.Theme()
	head, why := noticeParts(e.Text)
	line := ""
	switch {
	case marked:
	case what != "":
		line = tx("中断了「") + clip(what, 60) + "」"
	case why != "":
		line = why
	}
	timelineRow(c).Key("stop:" + e.Key).Tooltip(e.Text).Children(func() {
		g := gutterStop
		if marked {
			g = gutterNone
		}
		stepGutter(c, pal, g)
		ui.Text(c, head).FontSize(12.5).TextColor(t.TextMuted).SingleLine().Shrink(0)
		if line != "" {
			ui.Text(c, "· "+line).FontSize(12.5).TextColor(pal.subtle).SingleLine().Ellipsis("…").Selectable().Shrink(1).MinWidth(0)
		}
		if resume != nil {
			if smallButton(c, btnSecondary, tx("继续")).Key("stop:"+e.Key+":go").Margin(0, 0, 0, 8).Tooltip(tx("从停下的地方接着做")).Shrink(0).Clicked() {
				resume()
			}
		}
		ui.Spacer(c)
	})
}

// retryTurn sends the turn that failed again: the user's message as they
// sent it when the turn did nothing before it failed (the model never took
// it in), else 继续, on from where its work stopped.
func (s *Shell) retryTurn(v *wsView, tk *taskView) {
	tk.err = ""
	text := "继续"
	es := tk.session.Entries
	for i := len(es) - 1; i >= 0; i-- {
		e := es[i]
		if e.Kind == events.User {
			if strings.TrimSpace(e.Text) != "" && e.WorkRound == 0 && !planConfirm(e) {
				text = e.Text
			}
			break
		}
		if e.Kind != events.Notice {
			break
		}
	}
	s.send(v, tk, text)
}

// turnFiles closes a finished turn that changed files, under its answer:
// the files its steps wrote and edited and those its commands wrote
// outside the workspace with the user's leave, each with the lines it
// took, and a click to open one. It stays with its turn when the next one
// starts.
func (s *Shell) turnFiles(c *ui.Context, pal *palette, v *wsView, tk *taskView, run []*events.Entry, turn string) {
	prefs := s.chatPrefs()
	if prefs.ShowOpenedPRs {
		s.openedPRs(c, pal, run)
	}
	if prefs.HideTurnFiles {
		return
	}
	dir := taskDir(v, tk)
	ch := filesChanged(tk, run, dir)
	files := ch.files
	if len(files) == 0 {
		return
	}
	cardBox(c, pal, cardPlain).Key("files:" + turn).Children(func() {
		ui.Row(c).Padding(8, 12, 1).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icPencil).Size(13, 13).TextColor(pal.subtle).Shrink(0)
			ui.Text(c, tx("改动的文件")).FontSize(12.5).FontWeight(600).SingleLine().Shrink(0)
			ui.Spacer(c)
			changeSummary(c, pal, pal.content, len(files), ch.added, ch.removed)
		})
		ui.Column(c).Padding(4, 4, 4).Children(func() {
			s.fileRows(c, pal, v, dir, files)
		})
	})
}

// filesChanged is the one list of the files a run of a task's entries
// changed, which every count of them reads (a turn's 改动的文件, the task
// overview's 本任务改动): what its steps and its subagents' steps wrote and
// edited, with the lines each took (changesIn), then what its commands wrote
// outside the task's folder with the user's leave (outsideWrites), marked
// outside — 工作区外, its lines not counted.
func filesChanged(tk *taskView, run []*events.Entry, dir string) changes {
	all := make([]*events.Entry, 0, len(run))
	for _, e := range run {
		all = append(all, e)
		all = append(all, e.AgentEntries...)
	}
	ch := changesIn(all)
	for _, p := range outsideWrites(tk, run, dir) {
		ch.files = append(ch.files, fileChange{path: p, outside: true})
	}
	return ch
}

// outsideWrites are the files a turn's commands wrote outside the task's
// folder with the user's leave: an approval let the call through, it went
// through, and its command names the file it writes (writeTarget).
func outsideWrites(tk *taskView, run []*events.Entry, dir string) []string {
	var out []string
	seen := map[string]bool{}
	for _, d := range tk.decided {
		if d.choice != "允许" || d.call == "" {
			continue
		}
		for _, e := range run {
			if e.Kind != events.Tool || e.CallID != d.call || !e.Done || e.IsError {
				continue
			}
			to := writeTarget(firstString(e.Args, "command", "cmd"))
			if to == "" || !filepath.IsAbs(to) || seen[to] {
				continue
			}
			if _, in := pathUnder(dir, to); in {
				continue
			}
			seen[to] = true
			out = append(out, to)
		}
	}
	return out
}

func threadColor(c *ui.Context, pal *palette) ui.Color {
	return pal.hairline.Mix(c.Theme().TextMuted, 0.12)
}

func (tk *taskView) foldSummary(steps []*events.Entry) (what string, calls, failed, stopped int) {
	type kind struct {
		verb, last string
		// own is what the one call says it does, when it says: it reads
		// as the whole phrase, no verb before it.
		own string
		n   int
	}
	var kinds []*kind
	seen := map[string]*kind{}
	for _, e := range steps {
		if e.Kind != events.Tool {
			continue
		}
		calls++
		switch {
		case tk.unresolved(e) || e.AgentStatus == "error":
			failed++
		case e.AgentStatus == "stopped":
			stopped++
		}
		verb := toolVerb(e.ToolName)
		k := seen[verb]
		if k == nil {
			k = &kind{verb: verb}
			seen[verb] = k
			kinds = append(kinds, k)
		}
		k.n++
		k.last = entrySummary(*e)
		k.own = ""
		if d := strings.TrimSpace(jsonString(e.Args, "description")); commandTool(e.ToolName) && d != "" && !sensitiveTerminalLine.MatchString(d) {
			k.own = oneLine(d)
		}
	}
	parts := make([]string, 0, len(kinds))
	for _, k := range kinds {
		if k.n == 1 && k.own != "" {
			parts = append(parts, k.own)
			continue
		}
		parts = append(parts, foldPhrase(k.verb, k.n, k.last))
	}
	return strings.Join(parts, "，"), calls, failed, stopped
}

// foldWords are, for the calls a fold sums up, the verb in the past and
// what one of them is counted in.
var foldWords = map[string][2]string{
	"运行命令": {"运行了", "条命令"}, "读取文件": {"读了", "个文件"}, "写入文件": {"写了", "个文件"},
	"修改文件": {"改了", "个文件"}, "查看目录": {"查看了", "个目录"}, "搜索": {"搜索了", "次"},
	"访问网页": {"访问了", "个网页"}, "打开网页": {"打开了", "个网页"}, "子代理": {"交给了", "个子代理"},
	"用技能": {"用了", "个技能"},
}

// foldPhrase is one kind of call in a fold's line: what the one call was
// done to (a file by its name), or how many there were.
func foldPhrase(verb string, n int, what string) string {
	w, known := foldWords[verb]
	// A path in what it worked on reads from the home folder, as ~.
	what = shortHomePaths(what)
	if n == 1 && what != "" {
		switch verb {
		case "读取文件", "写入文件", "修改文件":
			what = filepath.Base(what)
		case "子代理":
			return tx("派子代理") + what
		case "用技能":
			return tx("用了技能") + " " + what
		}
		if known {
			return tx(w[0]) + " " + what
		}
		return tx(verb) + " " + what
	}
	if known {
		return fmt.Sprintf("%s %d %s", tx(w[0]), n, tx(w[1]))
	}
	return fmt.Sprintf(tx("%s %d 次"), tx(verb), n)
}

func (s *Shell) stepDetail(c *ui.Context, pal *palette, v *wsView, tk *taskView, e *events.Entry, quiet bool) {
	t := c.Theme()
	dir := taskDir(v, tk)
	verb := toolVerb(e.ToolName)
	var args map[string]any
	complete := !e.Streaming && json.Unmarshal([]byte(e.Args), &args) == nil
	str := func(keys ...string) string {
		for _, k := range keys {
			if v, _ := args[k].(string); v != "" {
				return v
			}
		}
		return ""
	}
	label := func(text string) { ui.Text(c, text).FontSize(11.5).FontWeight(600).TextColor(pal.subtle) }
	// fileLine names the file a call touched, unless the step's own row
	// already did: then the detail only offers the way to it.
	fileLine := func(p string) {
		if stepNamesFile(e, p) {
			s.openAction(c, v, dir, p)
			return
		}
		s.pathLine(c, pal, v, dir, p)
	}
	failure := func() {
		if e.IsError && e.Result != "" {
			ui.Text(c, clip(e.Result, 4000)).FontSize(12).Font(pal.mono).TextColor(t.TextMuted).Selectable()
		}
	}
	ui.Column(c).Gap(8).Children(func() {
		switch {
		case verb == "运行命令" && complete && str("command", "cmd") != "":
			out := e.Result
			if out == "" {
				out = e.Output
			}
			// A command that failed says its exit code in the block's own
			// head, beside the command it belongs to, so the result below it
			// does not name the code again.
			exit := ""
			if e.IsError && !quiet {
				exit = exitWord(e.Result)
				if e.ExitCode != nil {
					exit = fmt.Sprintf(tx("命令失败（代码 %d）"), *e.ExitCode)
				}
			} else if quiet && e.ExitCode != nil {
				out = strings.TrimRight(out, "\n") + fmt.Sprintf(tx("\n退出状态 %d"), *e.ExitCode)
			}
			terminal(c, pal, shortHomePaths(shortDir(str("command", "cmd"))), out, exit)
			if e.IsError && !quiet {
				s.stepOut(c, pal, v, tk, e)
			}
		case verb == "修改文件" && complete:
			path := argPath(e.Args)
			key := "diff:" + e.Key
			// The step's own row names the file and says what changed in it,
			// so the diff goes straight to its lines.
			switch edits, _ := args["edits"].([]any); {
			case str("old_string", "new_string") != "":
				s.diffOfText(c, pal, v, tk, dir, path, key, str("old_string"), str("new_string"), true)
			case len(edits) > 0:
				for i, ed := range edits {
					m, _ := ed.(map[string]any)
					old, _ := m["old_string"].(string)
					new, _ := m["new_string"].(string)
					p := path
					if i > 0 {
						p = "" // one head names the file, for every edit of it
					}
					ui.Column(c).Key(i).Children(func() {
						s.diffOfText(c, pal, v, tk, dir, p, fmt.Sprintf("%s:%d", key, i), old, new, true)
					})
				}
			case str("patch", "input", "diff") != "":
				s.diffOfPatch(c, pal, v, tk, dir, path, key, str("patch", "input", "diff"), true)
			default:
				fileLine(path)
				codeBox(c, pal, clip(prettyArgs(e.Args), 2000), true)
			}
			failure()
		case verb == "读取文件" && complete && !e.IsError && isImagePath(argPath(e.Args)):
			// The model looked at a picture: so does the person.
			abs := absIn(dir, argPath(e.Args))
			fileLine(argPath(e.Args))
			if img := s.thumbFile(abs); img != nil {
				ui.Image(c, img).Fit(ui.Contain).MaxWidth(420).MaxHeight(320).Radius(8).Label(filepath.Base(abs))
			}
		case verb == "读取文件" && complete:
			fileLine(argPath(e.Args))
			if e.Result != "" {
				box := codeBox(c, pal, headLines(e.Result, 40), true)
				if e.IsError {
					box.TextColor(t.Danger)
				}
			}
		case verb == "写入文件" && complete:
			fileLine(argPath(e.Args))
			codeBox(c, pal, headLines(str("content"), 40), true)
			failure()
		case verb == "用技能":
			// The skill's words went to the model; the person sees where it
			// is. The engine's skill tool returns the words beside the folder.
			if dir := jsonString(e.Result, "dir"); dir != "" {
				label(tx("技能目录"))
				codeBox(c, pal, shortHomePaths(dir), true)
			}
			failure()
		default:
			// An argument alone is on the step's line already.
			if e.Args != "" && (!complete || len(args) > 1) {
				label(tx("参数"))
				if e.Streaming {
					liveCodeBox(c, pal, "…"+events.Tail(e.Args, 2000))
				} else {
					codeBox(c, pal, clip(prettyArgs(e.Args), 2000), true)
				}
			}
			if e.Result == "" && e.Output != "" {
				label(tx("输出（运行中）"))
				codeBox(c, pal, tailLines(e.Output, 40), true)
			}
			if e.Result != "" {
				label(tx("输出"))
				box := codeBox(c, pal, clip(e.Result, 4000), true)
				if e.IsError {
					box.TextColor(t.Danger)
				}
			}
		}
	})
}

// stepOut is the way out of a step that failed: ask Index to run it again,
// or to go about it another way. Either is a message to the task, which is
// what actually retries the work.
func (s *Shell) stepOut(c *ui.Context, pal *palette, v *wsView, tk *taskView, e *events.Entry) {
	cmd := firstString(e.Args, "command", "cmd")
	// The work went on past it: to run it again, or another way, is moot.
	if tk == nil || cmd == "" || s.readOnly(tk) || tk.gotPast(e) {
		return
	}
	ui.Row(c).Key("redo:" + e.Key).Gap(8).AlignItems(ui.Center).Children(func() {
		if smallButton(c, btnSecondary, tx("再跑一次")).Clicked() {
			s.send(v, tk, "再跑一次："+oneLine(cmd))
		}
		if smallButton(c, btnSecondary, tx("换个做法")).Clicked() {
			s.send(v, tk, "刚才那条命令失败了，换个做法接着做。")
		}
	})
}

// taskDir is where the task's tool paths are relative to: its worktree
// checkout, or the workspace folder.
func taskDir(v *wsView, tk *taskView) string {
	if tk != nil && tk.meta.Worktree != nil {
		return tk.meta.Worktree.Dir()
	}
	return v.ws.Dir
}

// failedCommand reports that a failed step's open detail already says the
// failure: its command block's head reads 命令失败（代码 N）.
func failedCommand(e *events.Entry) bool {
	if !e.IsError || toolVerb(e.ToolName) != "运行命令" {
		return false
	}
	var args map[string]any
	if json.Unmarshal([]byte(e.Args), &args) != nil {
		return false
	}
	cmd, _ := args["command"].(string)
	alt, _ := args["cmd"].(string)
	return cmd != "" || alt != ""
}

// stepNamesFile reports that the step's own row already names the file, so
// the detail under it need not say it a second time.
func stepNamesFile(e *events.Entry, p string) bool {
	brief, mono := stepBrief(e)
	if !mono || p == "" {
		return false
	}
	return shortHomePaths(shortDir(brief)) == shortHomePaths(shortDir(p))
}

// openAction is the way to the file when the row above already named it: the
// one thing the detail still owes the reader.
func (s *Shell) openAction(c *ui.Context, v *wsView, dir, p string) {
	if p == "" || s.OpenPath == nil {
		return
	}
	abs := absIn(dir, p)
	ui.Row(c).Justify(ui.End).Children(func() {
		if smallButton(c, btnGhost, tx("打开")).Clicked() {
			s.openPath(v.ws.ID, abs)
		}
	})
}

// pathLine names the file a call touched, with a way to open it.
func (s *Shell) pathLine(c *ui.Context, pal *palette, v *wsView, dir, p string) {
	if p == "" {
		return
	}
	abs := absIn(dir, p)
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		fileTypeIcon(c, pal, p, 13)
		ui.Text(c, relTo(dir, p)).FontSize(12.5).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).Selectable()
		fileTypeTag(c, pal, p)
		if s.OpenPath != nil && smallButton(c, btnGhost, tx("打开")).Clicked() {
			s.openPath(v.ws.ID, abs)
		}
	})
}

// codeBox is text in a quiet box, in the code font when mono; it returns
// the text, to color.
func codeBox(c *ui.Context, pal *palette, text string, mono bool) ui.Element {
	var txt ui.Element
	well(c, pal).Padding(8, 12).Children(func() {
		txt = ui.Text(c, text).FontSize(12).LineHeight(1.5).Selectable()
		if mono {
			txt.Font(pal.mono).FontSize(pal.codeSize())
		}
	})
	return txt
}

// The room a tool call's arguments take while the model writes them: a
// window of argLines of them, in the code font.
const (
	argLines = 6
	argLead  = 1.5
)

// liveCodeBox is a box of a fixed height for what is still being written,
// in the code font: the newest at its bottom and what runs over the top
// cut, so that the box keeps its height as the text comes in.
func liveCodeBox(c *ui.Context, pal *palette, text string) {
	well(c, pal).Padding(8, 12).Children(func() {
		ui.Column(c).Height(argLines * argLead * pal.codeSize()).Clip().Reverse().Children(func() {
			ui.Text(c, text).FontSize(pal.codeSize()).LineHeight(argLead).Font(pal.mono).Selectable()
		})
	})
}

// terminal shows a command and what it printed, as a terminal would, in
// one ink whether or not it failed.
// exitWord is how a failed command's exit code reads, in the user's words;
// a result that does not say one still says the command failed.
func exitWord(result string) string {
	if code, ok := exitStatus(result); ok {
		return tx("命令失败（代码 ") + code + "）"
	}
	return tx("这条命令失败了")
}

// exitLine is a line of a result that only names its exit code, the same
// thing the block's head says beside the command.
var exitLine = regexp.MustCompile(`(?i)^\s*(exit status|exit code:?|退出码)\s*\d+\s*$`)

// dropExitLine takes that line off a result: the head already says it.
func dropExitLine(out string) string {
	if !exitLine.MatchString(strings.TrimSpace(out)) && !strings.Contains(out, "\n") {
		return out
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	keep := lines[:0]
	for _, l := range lines {
		if exitLine.MatchString(l) {
			continue
		}
		keep = append(keep, l)
	}
	return strings.Join(keep, "\n")
}

// exitStatus is the exit code a command's result reports ("exit status 1",
// "Exit code: 2"), if it reports one.
func exitStatus(result string) (string, bool) {
	low := strings.ToLower(result)
	for _, p := range []string{"exit status ", "exit code ", "exit code: ", tx("退出码 ")} {
		if i := strings.Index(low, p); i >= 0 {
			rest := result[i+len(p):]
			n := 0
			for n < len(rest) && rest[n] >= '0' && rest[n] <= '9' {
				n++
			}
			if n > 0 {
				return rest[:n], true
			}
		}
	}
	return "", false
}

// exit is how a failed command reads in the block's head ("" for a command
// that worked).
func terminal(c *ui.Context, pal *palette, cmd, out, exit string) {
	t := c.Theme()
	// A command's block: a terminal's dark ground in the dark, and in the
	// light a sheet of its own with a line round it, so the page is not
	// cut open by a slab of black.
	box := ui.Column(c).Padding(8, 12, 12).Gap(4).Radius(radL).Background(pal.term)
	if pal.termEdge.A > 0 {
		box.Border(1, pal.termEdge)
	}
	box.Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Start).Children(func() {
			ui.Text(c, "$").FontSize(pal.codeSize()).Font(pal.mono).TextColor(pal.termText.Alpha(0.45))
			ui.Text(c, cmd).FontSize(pal.codeSize()).Font(pal.mono).TextColor(pal.termText).Selectable().Grow(1).MinWidth(0)
			if exit != "" {
				ui.Text(c, exit).FontSize(11.5).FontFeatures("tnum").Shrink(0).TextColor(t.Danger)
			}
		})
		if exit != "" {
			out = dropExitLine(out)
		}
		if out = tailLines(out, 80); strings.TrimSpace(out) != "" {
			col := pal.termText.Alpha(0.72)
			ui.Text(c, out).FontSize(pal.codeSize()).Font(pal.mono).LineHeight(1.45).TextColor(col).Selectable()
		}
	})
}

// limitLines splits text into lines, the last saying how many more there
// are past n.
func limitLines(text string, n int) []string {
	if text == "" {
		return nil
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) > n {
		more := len(lines) - n
		lines = append(lines[:n], txn("…（还有 %d 行）", more))
	}
	return lines
}

// headLines is the first n lines of text, saying how many more there are.
func headLines(text string, n int) string {
	return strings.Join(limitLines(text, n), "\n")
}

// The room the reasoning takes under its line while it is written: a
// window of thinkLines of its text, and the gap between it and the step
// under it. thinkH is the window's height, its padding included.
const (
	thinkLines = 5
	thinkFont  = 12.5
	thinkLead  = 1.55
	thinkPadH  = 12
	thinkH     = thinkLines*thinkFont*thinkLead + thinkPadH
	// thinkGrow is the key of the window's height, which animates.
	thinkGrow = "think"
)

func endedShort(sess *events.Session) *events.Entry {
	for i := len(sess.Entries) - 1; i >= 0; i-- {
		switch e := sess.Entries[i]; e.Kind {
		case events.Notice:
			return e
		case events.User:
			return nil
		}
	}
	return nil
}

// noticeParts splits a notice into what happened and why, the "（…）" the
// runtime events put after it ("" without one).
func noticeParts(text string) (head, why string) {
	head, why, _ = strings.Cut(text, "（")
	return head, strings.TrimSpace(strings.TrimSuffix(why, "）"))
}

// liveBox shows text that is still growing under a step's line: a
// command's output as in a terminal (term), else in a quiet box, in the
// code font when mono.
func liveBox(c *ui.Context, pal *palette, text string, term, mono bool) {
	t := c.Theme()
	box := ui.Column(c).Padding(8, 12).Radius(radL)
	col := t.TextMuted
	if term {
		box.Background(pal.term)
		if pal.termEdge.A > 0 {
			box.Border(1, pal.termEdge)
		}
		col = pal.termText.Alpha(0.75)
	} else {
		box.Background(pal.code).Border(1, pal.edge)
	}
	box.Children(func() {
		txt := ui.Text(c, text).FontSize(12).LineHeight(1.45).TextColor(col)
		if mono || term {
			txt.Font(pal.mono).FontSize(pal.codeSize())
		}
	})
}

var ansi = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]")

// tailLines is the last n lines of text as a terminal would leave them:
// colors dropped, and a line rewritten with carriage returns (a progress
// bar) shown as its last state.
func tailLines(text string, n int) string {
	text = ansi.ReplaceAllString(events.Tail(text, 8<<10), "")
	lines := strings.Split(strings.TrimRight(strings.ReplaceAll(text, "\r\n", "\n"), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	for i, l := range lines {
		if j := strings.LastIndexByte(strings.TrimRight(l, "\r"), '\r'); j >= 0 {
			lines[i] = l[j+1:]
		}
	}
	return strings.Join(lines, "\n")
}

// partialStrings reads the string fields of a JSON object that may be cut
// off, as a call's arguments are while the model writes them: the last value
// may be unterminated. Other values are skipped.
func partialStrings(raw string) map[string]string {
	out := map[string]string{}
	i := strings.IndexByte(raw, '{')
	if i < 0 {
		return out
	}
	space := func(i int) int {
		for i < len(raw) && strings.IndexByte(" \t\r\n", raw[i]) >= 0 {
			i++
		}
		return i
	}
	for i++; ; i++ {
		i = space(i)
		if i >= len(raw) || raw[i] != '"' {
			return out
		}
		key, j, closed := jsonStringAt(raw, i)
		if !closed {
			return out
		}
		if i = space(j); i >= len(raw) || raw[i] != ':' {
			return out
		}
		if i = space(i + 1); i >= len(raw) {
			return out
		}
		if raw[i] == '"' {
			v, j, closed := jsonStringAt(raw, i)
			out[key] = v
			if !closed {
				return out
			}
			i = j
		} else {
			// A number, literal, array or object: up to the comma that ends it.
			depth, str := 0, false
			for ; i < len(raw); i++ {
				ch := raw[i]
				switch {
				case str && ch == '\\':
					i++
				case ch == '"':
					str = !str
				case str:
				case ch == '{' || ch == '[':
					depth++
				case ch == '}' || ch == ']':
					depth--
				}
				if !str && depth <= 0 && (ch == ',' || depth < 0) {
					break
				}
			}
		}
		if i = space(i); i >= len(raw) || raw[i] != ',' {
			return out
		}
	}
}

// jsonStringAt decodes the JSON string starting at raw[i] (a quote) and
// returns the offset after it; closed is false when raw ends inside it, and
// the string is then what it holds so far.
func jsonStringAt(raw string, i int) (string, int, bool) {
	for j := i + 1; j < len(raw); j++ {
		switch raw[j] {
		case '\\':
			j++
		case '"':
			var v string
			if json.Unmarshal([]byte(raw[i:j+1]), &v) != nil {
				v = raw[i+1 : j]
			}
			return v, j + 1, true
		}
	}
	body := raw[i:]
	// An escape cut short (\, \u00) cannot be decoded: leave it for the next
	// delta.
	if k := strings.LastIndexByte(body, '\\'); k > 0 && len(body)-k < 6 {
		body = body[:k]
	}
	var v string
	if json.Unmarshal([]byte(body+`"`), &v) != nil {
		v = body[1:]
	}
	return v, len(raw), false
}

// commandTool reports whether a tool runs a command: bash and its kin, and
// the names other runtimes give the same step (exec_command, run_command).
func commandTool(name string) bool {
	switch strings.ToLower(name) {
	case "bash", "shell", "exec", "sh", "zsh", "command", "terminal",
		"exec_command", "run_command", "shell_command", "execute_command":
		return true
	}
	return false
}

// toolVerb names a tool call the way a person would.
func toolVerb(name string) string {
	if commandTool(name) {
		return "运行命令"
	}
	// However the runtime prefixes its server's name.
	if _, tool, ok := strings.Cut(name, "alcove_pdf_form_"); ok {
		if tool == "fill" {
			return "填写 PDF 表单"
		}
		return "读取 PDF 表单"
	}
	switch strings.ToLower(name) {
	case "read", "read_file", "view":
		return "读取文件"
	case "write", "write_file", "create":
		return "写入文件"
	case "edit", "edit_file", "str_replace", "multiedit", "apply_patch":
		return "修改文件"
	case "ls", "list", "glob":
		return "查看目录"
	case "grep", "search":
		return "搜索"
	case "alcove_vault_request":
		return "请求凭证"
	case "alcove_vault_get":
		return "申请使用凭证"
	case "fetch", "webfetch", "web_fetch":
		return "访问网页"
	case "browser_open":
		return "打开网页"
	case "browser_snapshot":
		return "阅读页面"
	case "browser_click":
		return "点击"
	case "browser_type":
		return "输入"
	case "browser_press":
		return "按键"
	case "browser_scroll":
		return "滚动页面"
	case "browser_back":
		return "后退"
	case "browser_screenshot":
		return "截图"
	case "subagent":
		return "子代理"
	case "exit_plan_mode":
		return "提交计划"
	case events.SkillTool:
		return "用技能"
	}
	if verb := browserVerbs[browserToolName(name)]; verb != "" {
		return verb
	}
	return name
}

// entrySummary is what a tool entry's line shows after its verb. A click
// or an entry into a page names the element it reached, once the call is
// done and its result says so ({"result":{"clicked":"[e3] link \"关于\""}}).
func entrySummary(e events.Entry) string {
	if sum, ok := browserSummary(e); ok {
		return sum
	}
	switch strings.ToLower(e.ToolName) {
	case "alcove_vault_request", "alcove_vault_get":
		var a struct{ Name string }
		if json.Unmarshal([]byte(e.Args), &a) == nil {
			return oneLine(a.Name)
		}
		return ""
	case "subagent":
		return agentTitle(e)
	case events.SkillTool:
		return jsonString(e.Args, "name")
	case "browser_click", "browser_type":
		var r struct {
			Result struct{ Clicked, Typed string } `json:"result"`
		}
		var a struct{ Ref, Text string }
		json.Unmarshal([]byte(e.Args), &a)
		if json.Unmarshal([]byte(e.Result), &r) == nil {
			if el := r.Result.Clicked + r.Result.Typed; el != "" {
				// "[e3] link "关于我们" → /about": the element without its ref.
				if _, rest, ok := strings.Cut(el, "] "); ok {
					el = rest
				}
				if a.Text != "" {
					return oneLine(fmt.Sprintf("“%s” → %s", a.Text, el))
				}
				return oneLine(el)
			}
		}
		if a.Text != "" {
			return oneLine(fmt.Sprintf("“%s” → %s", a.Text, a.Ref))
		}
		return a.Ref
	case "browser_snapshot", "browser_back", "browser_screenshot":
		return ""
	case "exit_plan_mode":
		// The plan itself is on the question card: here its first line.
		return planHead(e.Args)
	}
	return toolSummary(e.Args)
}

// planHead is the first line of a plan handed over from plan mode, without
// its heading marks.
func planHead(args string) string {
	var a struct {
		Plan string `json:"plan"`
	}
	var plan string
	if json.Unmarshal([]byte(args), &a) == nil {
		plan = a.Plan
	} else {
		plan = partialStrings(args)["plan"]
	}
	for _, line := range strings.Split(plan, "\n") {
		if l := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#")); l != "" {
			return oneLine(l)
		}
	}
	return ""
}

// toolSummary is the one argument that says what a call does: the command,
// the path, the pattern; else the arguments squeezed onto one line.
func toolSummary(args string) string {
	keys := []string{"command", "cmd", "file_path", "path", "pattern", "url", "query", "description"}
	var m map[string]any
	if json.Unmarshal([]byte(args), &m) == nil {
		for _, k := range keys {
			if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
				return oneLine(v)
			}
		}
		return oneLine(args)
	}
	// Arguments the model is still writing: their braces and keys are
	// never words to show.
	if p := partialStrings(args); len(p) > 0 || strings.HasPrefix(strings.TrimSpace(args), "{") {
		for _, k := range keys {
			if v := p[k]; strings.TrimSpace(v) != "" {
				return oneLine(v)
			}
		}
		return ""
	}
	return oneLine(args)
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return clip(s, 200)
}

// prettyArgs indents JSON arguments; anything else is shown as it came.
func prettyArgs(args string) string {
	var v any
	if json.Unmarshal([]byte(args), &v) != nil {
		return args
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return args
	}
	return string(b)
}

// sessionNotice is the standing line over an organization workspace's
// composer: its conversations go up to the organization (ADR 0013 §3).
func (s *Shell) sessionNotice(c *ui.Context, v *wsView) {
	text, pending := s.App.SessionNotice(v.ws.ID)
	if text == "" {
		return
	}
	if pending > 0 {
		text += fmt.Sprintf(tx(" · 待上传 %d 条"), pending)
	}
	ui.Text(c, text).FontSize(12).TextColor(c.Theme().TextMuted)
}

// conversationUI is the task conversation's state kept on Shell.
type conversationUI struct {
	filesMenu bool // the list of the files the shown task changed is open
}

// workStopTip says the stop also ends a goal or loop run, which keeps going
// on its own after this turn otherwise.
func workStopTip(tk *taskView) string {
	if tk != nil && tk.run != nil {
		return tx("停止这一轮，并结束自动执行")
	}
	return ""
}

func jumpToLatest(c *ui.Context, tk *taskView) {
	n := len(displayEntries(tk))
	if !tk.thread.away(&tk.scroll) {
		tk.readingHistory = false
		return
	}
	if !tk.readingHistory || n < tk.readAt {
		tk.readAt, tk.readingHistory = n, true
	}
	label := tx("回到最新")
	if n > tk.readAt {
		label += txn(" · %d 条新进展", n-tk.readAt)
	}
	ui.Row(c).Justify(ui.Center).Children(func() {
		if smallButton(c, btnSecondary, label).Label(tx("回到最新")).Clicked() {
			tk.readingHistory = false
			tk.thread.toEnd(&tk.scroll)
		}
	})
}

// Unwrap common shell arguments only for display, without evaluating them.
func innerCommand(cmd string) string {
	parts := strings.Fields(cmd)
	if len(parts) < 3 {
		return cmd
	}
	switch filepath.Base(parts[0]) {
	case "sh", "zsh", "bash", "fish", "dash":
	default:
		return cmd
	}
	if parts[1] != "-c" && parts[1] != "-lc" && parts[1] != "-ic" {
		return cmd
	}
	body := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(cmd), parts[0])), parts[1]))
	if len(body) >= 2 && (body[0] == '"' || body[0] == 39) && body[0] == body[len(body)-1] {
		body = body[1 : len(body)-1]
	}
	return body
}
