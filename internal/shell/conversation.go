package shell

import (
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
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
		if tk == nil {
			s.homeView(c, pal, v)
		} else {
			s.taskView(c, pal, v, tk)
		}
	})
	switch {
	case v.browsing:
		s.browserPane(c, pal, v)
	case v.filePreview != nil:
		s.filePreviewPane(c, pal, v)
	}
}

// topBar is a page's title bar on the sheet: 52 DIPs, draggable where the
// window has no title bar of its own.
func topBar(c *ui.Context, pal *palette, fn func()) {
	r := ui.Row(c).Height(52).Shrink(0).Padding(0, 12, 0, 20).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
	if c.TitleBar().Height > 0 {
		r.DragWindow()
	}
	r.Children(fn)
}

// titleBar is a task's title bar, in two lines: its title in the display
// face and how it is going (head), and under them where and by whom it
// runs (meta); end holds the bar's buttons. 64 DIPs, draggable as topBar.
func titleBar(c *ui.Context, pal *palette, head, meta, end func()) {
	r := ui.Row(c).Height(64).Shrink(0).Padding(0, 12, 0, 24).Gap(12).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
	if c.TitleBar().Height > 0 {
		r.DragWindow()
	}
	r.Children(func() {
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(3).Children(func() {
			ui.Row(c).Gap(10).AlignItems(ui.Center).MinWidth(0).Children(head)
			ui.Row(c).Gap(7).AlignItems(ui.Center).MinWidth(0).Children(meta)
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(end)
	})
}

// taskMeta is the title bar's second line: the workspace, the device the
// task runs on, when it started, and its executor, then the plugin that
// started it and its worktree's branch, if any.
func (s *Shell) taskMeta(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	device := s.localDeviceName()
	if s.isRemote() {
		device = s.remote.activeName
	}
	started := ""
	if !tk.meta.CreatedAt.IsZero() {
		started = when(tk.meta.CreatedAt) + " 开始"
	}
	var parts []string
	for _, p := range []string{v.ws.Name, device, started, s.runtimeTitle(tk.meta.RuntimeKind())} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	dot := threadColor(c, pal)
	for i, p := range parts {
		if i > 0 {
			ui.Box(c).Size(3, 3).Radius(1.5).Background(dot).Shrink(0)
		}
		txt := ui.Text(c, p).FontSize(12).TextColor(pal.subtle).SingleLine()
		if i == 0 {
			// The workspace's name gives way first in a narrow window.
			txt.Ellipsis("…").Shrink(1).MinWidth(0)
		} else {
			txt.FontFeatures("tnum").Shrink(0)
		}
	}
	if tk.meta.Source != "" {
		tag(c, pal, s.sourceLabel(v.ws, tk.meta.Source))
	}
	if tk.meta.Worktree != nil {
		tag(c, pal, tk.meta.Worktree.Branch)
	}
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
	if tk.isTerminal() && tk.term != nil {
		s.terminalTaskView(c, pal, v, tk)
		return
	}
	// A shell the resident host runs has no conversation: its screen shows.
	if tk.isTerminal() && s.showsHost() && tk.meta.Terminal != nil && (tk.meta.Terminal.Program == "shell" || tk.hostScreenOn) {
		s.hostTerminalView(c, pal, v, tk)
		return
	}
	t := c.Theme()
	sess := tk.session
	// What the task's steps did to its files, read once for the title bar
	// and the thread alike.
	ch := changesIn(sess.Entries)
	running := sess.Running() || tk.starting
	readOnly := s.readOnly(tk)
	as, qs := v.pending(tk)
	short := endedShort(sess)
	titleBar(c, pal, func() {
		if id := s.localAgent(tk); id != "" {
			agentMark(c, id, 20)
		}
		ui.Text(c, taskTitle(tk)).FontSize(17).Bold().Font(pal.display).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		// The cards below ask for the answer already: while they are on the
		// page the title does not say 等你确认 a second time.
		asked := !readOnly && len(as)+len(qs) > 0
		if st, ok := s.statusOf(v, tk); ok && !(asked && st.mark == markWait) {
			statusTag(c, pal, st.mark, st.word)
		}
		s.layerPill(c, pal, v, tk)
		s.permissionPill(c, pal, tk)
		// The pull request the task is linked to, beside its title.
		if s.prLocal(tk) {
			if n := s.prLink(v, tk); n > 0 {
				tag(c, pal, fmt.Sprintf("PR #%d", n))
			}
		}
	}, func() {
		s.taskMeta(c, pal, v, tk)
	}, func() {
		// A session the resident host runs: its screen, for what only the
		// TUI asks (a plan to confirm).
		if tk.isTerminal() && s.showsHost() {
			if tk.meta.Terminal != nil && tk.meta.Terminal.Exited {
				if button(c, btnSecondary, "继续").Clicked() {
					s.resumeHostTerminal(v, tk)
				}
			} else if button(c, btnSecondary, "终端画面").Clicked() {
				tk.hostScreenOn = true
			}
		}
		if why := s.handoverBlocked(v, tk); why != "-" {
			// ADR 0011「在终端里接手」: the user's own terminal on this
			// agent session; the task takes no input meanwhile.
			b := button(c, btnSecondary, "在终端里打开").Tooltip("在你自己的终端里接着这个会话，期间任务不接收别的输入")
			if why != "" {
				b.Tooltip(why)
			}
			if b.Clicked() {
				s.openInTerminal(v, tk)
			}
		}
		if agents := subagents(tk); len(agents) > 0 && !s.fengongInline(c, v, tk) {
			// The rail has no room beside the conversation here: its count on
			// the title bar opens it over the page.
			s.fengongButton(c, pal, v, tk, agents)
		}
		s.filesChip(c, pal, v, tk, ch)
		s.homePanelToggle(c, pal, v)
		s.browserToggle(c, pal, v)
		more := iconButton(c, pal, icMore, "更多", false)
		more.PopoverMenuButton(func(m *ui.Menu) {
			if tk.meta.Worktree == nil && s.App.LayerStatus(v.ws.ID, tk.meta.ID).Layer != nil {
				if m.Item("查看改动").Chosen() {
					s.openLayerDiff(v.ws.ID, tk.meta.ID, taskTitle(tk))
				}
			}
			if tk.meta.Worktree != nil {
				if m.Item("查看改动").Chosen() {
					s.openTaskDiff(v.ws.ID, tk.meta.ID)
				}
				busy := sess.Running() || tk.merging
				if m.Item("合并到工作区").Disabled(busy).Chosen() {
					s.mergeTask(v, tk)
				}
			}
			if m.Item("从列表移除").Disabled(sess.Running()).Chosen() {
				s.removeTask(v, tk)
			}
			if tk.confirmDiscard {
				if m.Item("丢弃改动并删除").Disabled(sess.Running()).Chosen() {
					tk.confirmDiscard = false
					s.forgetDiscard(v, tk, true)
				}
			}
		})
	})
	body := func() {
		// At the end (and at first), the conversation stays at its end as it
		// grows; scrolled up, it stays put.
		if tk.scroll.Y >= tk.scroll.MaxY-1 {
			tk.scroll.Y = math.MaxFloat32
		}
		scrollFading(c, pal, &tk.scroll, func() {
			ui.Column(c).Padding(28, 32, 36).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Width(720).MaxWidthPercent(100).Gap(18).Children(func() {
					if len(sess.Entries) == 0 {
						msg := "在下面输入，Alcove 会在这个文件夹里执行。"
						if tk.legacy {
							msg = "这是更新前的对话，之前的记录还在，继续输入就会接着它往下做。"
						}
						if readOnly {
							msg = "此任务没有保存在 Alcove 中的转录。原始会话仍保留在旧版运行时的数据目录中。"
						}
						ui.Text(c, msg).TextColor(t.TextMuted)
					}
					s.entries(c, pal, v, tk, as, ch)
					// Index at the foot while she works. When she waits on the
					// user the slip over the composer says so, and where she
					// stopped, so the foot does not say it again. A subagent's
					// wait is on the rail, not on her slip: the foot says it.
					if m := s.moodOf(v, tk); m == moodWorking || m == moodAsking && v.asks(tk.meta.ID) == "" && v.agentWait(tk) != "" {
						s.indexLine(c, pal, v, tk, m)
					}
					// Only a turn that completed is summed up as done; one that
					// failed or was stopped ends on its notice.
					if !running && sess.AgentsRunning() == 0 && tk.err == "" && short == nil && len(as)+len(qs) == 0 {
						s.turnSummary(c, pal, v, tk)
					}
					if tk.err != "" {
						errorNote(c, tk.err)
					}
				})
			})
		})
		ui.Column(c).Padding(0, 32, 18).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Width(720).MaxWidthPercent(100).Gap(10).Children(func() {
				if readOnly {
					s.legacyTaskNotice(c, pal, v)
					s.composer(c, pal, v, tk, &tk.input, "运行时就绪后可继续原任务", 1, false, func(string) {}, nil)
					return
				}
				s.layerSlips(c, pal, v, tk)
				for _, a := range as {
					s.approvalCard(c, pal, v, a)
				}
				for _, q := range qs {
					s.questionCard(c, pal, v, q)
				}
				s.sessionNotice(c, v)
				s.handedNotes(c, pal, v, tk)
				held := tk.meta.HeldBy != "" || tk.meta.HandedTo != ""
				if tk.meta.HeldBy != "" {
					noteBar(c, pal, icTerminal, "你正在终端里接手这个任务：期间它不接收输入。结束终端会话，或在那里「转成任务」，就交还给它。", "去终端", func() {
						s.openTask(v, tk.meta.HeldBy)
					})
				}
				s.queuedMessagesCard(c, pal, v, tk, running)
				var onStop func()
				if sess.Running() && !tk.stopping {
					onStop = func() { s.stop(v, tk) }
				}
				placeholder := "补充要求或继续追问，输入 / 看命令和技能…"
				if tk.meta.RuntimeKind() == "dsh" {
					placeholder = "补充要求或继续追问…"
				}
				if running && !held {
					s.composerRunning(c, pal, v, tk, &tk.input, "任务进行中，回车排队，或点「立即发送」插入…", 1, false,
						func(text string) { s.queueMessage(v, tk, text) },
						func(text string) { s.sendImmediately(v, tk, text) },
						onStop)
				} else {
					s.composer(c, pal, v, tk, &tk.input, placeholder, 1, held, func(text string) {
						s.send(v, tk, text)
					}, onStop)
				}
			})
		})
	}
	// The 分工 rail beside it while it started subagents, else the panel of its
	// pull request and the files it works in: a terminal session's the resident
	// host runs here, or a task's own.
	s.taskSide(c, pal, v, tk, body)
}

// filesChip is the title bar's count of the files the task changed and of
// the lines they gained and lost; a click lists them, each with its own
// count and a bar of them, and a way into the task's whole diff.
func (s *Shell) filesChip(c *ui.Context, pal *palette, v *wsView, tk *taskView, ch changes) {
	if len(ch.files) == 0 {
		return
	}
	t := c.Theme()
	chip := chipButton(c, pal, "files", "改动的文件", s.filesMenu)
	chip.Tooltip("这个任务写入或修改的文件，和它们加了多少行、删了多少行").Gap(6)
	chip.Children(func() {
		ui.Icon(c, icPencil).Size(13, 13).TextColor(t.TextMuted)
		changeSummary(c, pal, pal.content, len(ch.files), ch.added, ch.removed)
	})
	if chip.Clicked() {
		s.filesMenu = !s.filesMenu
	}
	ui.PopoverBase(c, chip, &s.filesMenu, func(panel ui.Element) {
		floatSurface(c, pal, panel.AttachTo(chip, ui.AnchorBottomRight, ui.AnchorTopRight).Margin(6, 0, 0, 0).Width(360).Padding(6))
		ui.Column(c).MaxHeight(340).Children(func() {
			ui.Scroll(c).Children(func() {
				if s.canShowChanges(v, tk) {
					s.allChangesRow(c, pal, v, tk, ch)
				}
				s.fileRows(c, pal, v, taskDir(v, tk), ch.files)
			})
		})
		ui.Text(c, "命令行里改的文件不在这里统计，可以到工作区首页的「文件」里看。").FontSize(11).TextColor(pal.subtle).Padding(6, 8, 4)
	})
}

// allChangesRow is the list's way into the task's whole diff, over the
// files it lists.
func (s *Shell) allChangesRow(c *ui.Context, pal *palette, v *wsView, tk *taskView, ch changes) {
	t := c.Theme()
	r := ui.Row(c).Key("all").Height(30).Gap(8).Padding(0, 8).AlignItems(ui.Center).Radius(7).
		Cursor(ui.CursorPointer).Focusable().Label("查看全部改动").Transition(fade)
	if r.Hovered() {
		r.Background(pal.hover)
	}
	r.Children(func() {
		ui.Icon(c, icList).Size(13, 13).TextColor(t.TextMuted).Shrink(0)
		ui.Text(c, "查看全部改动").FontSize(12.5).Grow(1).MinWidth(0)
		changeStat(c, pal, pal.content, ch.added, ch.removed)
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
		r := ui.Row(c).Key(f.path).Height(30).Gap(8).Padding(0, 8).AlignItems(ui.Center).Radius(7).Cursor(ui.CursorPointer).Focusable().Label(f.path).Tooltip("打开 " + abs).Transition(fade)
		hot := r.Hovered()
		if hot {
			r.Background(pal.hover)
		}
		r.Children(func() {
			mark, color := "改", t.Accent
			if f.created {
				mark, color = "新", pal.done
			}
			markTag(c, pal, color, mark)
			ui.Text(c, relTo(dir, f.path)).FontSize(12.5).Font(pal.mono).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			changeStat(c, pal, pal.content, f.added, f.removed)
			changeBar(c, pal, f)
			if hot {
				ui.Icon(c, icOpen).Size(13, 13).TextColor(t.TextMuted)
			}
		})
		if r.Clicked() {
			s.openPath(v.ws.ID, abs)
		}
	}
}

// changeBar is a file's added and removed lines as one bar, the done tone
// and danger in their share of it.
func changeBar(c *ui.Context, pal *palette, f fileChange) {
	const w float32 = 36
	total := f.added + f.removed
	if total == 0 {
		ui.Box(c).Width(w).Height(3).Radius(1.5).Background(pal.hairline).Shrink(0)
		return
	}
	if f.removed == 0 {
		ui.Box(c).Size(w, 3).Radius(1.5).Background(pal.done).Shrink(0)
		return
	}
	if f.added == 0 {
		ui.Box(c).Size(w, 3).Radius(1.5).Background(c.Theme().Danger).Shrink(0)
		return
	}
	green := max(2, w*float32(f.added)/float32(total))
	ui.Row(c).Size(w, 3).Radius(1.5).Clip().Gap(0).Shrink(0).Children(func() {
		ui.Box(c).Size(green, 3).Background(pal.done)
		ui.Box(c).Grow(1).Height(3).Background(c.Theme().Danger)
	})
}

// turnSummary closes a finished turn that used tools: how many steps it
// took and the files it changed, each a click from opening.
func (s *Shell) turnSummary(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	es := tk.session.Entries
	start := 0
	for i := len(es) - 1; i >= 0; i-- {
		if es[i].Kind == events.User {
			start = i + 1
			break
		}
	}
	turn := es[start:]
	calls := 0
	for _, e := range turn {
		if e.Kind == events.Tool {
			calls++
		}
	}
	if calls == 0 {
		return
	}
	t := c.Theme()
	ch := changesIn(turn)
	cardBox(c, pal, cardPlain).Key("summary").Children(func() {
		ui.Row(c).Padding(12, 14).Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Size(28, 28).Radius(14).Background(pal.done.Alpha(0.13)).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
				ui.Icon(c, icCheck).Size(15, 15).TextColor(pal.done)
			})
			ui.Column(c).Gap(2).Grow(1).MinWidth(0).Children(func() {
				ui.Text(c, "这一轮做完了").FontSize(13.5).FontWeight(600)
				meta := fmt.Sprintf("%d 步", calls)
				if len(ch.files) > 0 {
					meta += fmt.Sprintf("，改了 %d 个文件", len(ch.files))
				}
				ui.Text(c, meta).FontSize(12.5).TextColor(t.TextMuted)
			})
		})
		if len(ch.files) > 0 {
			ui.Column(c).Padding(0, 6, 6).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
				ui.Box(c).Height(4)
				s.fileRows(c, pal, v, taskDir(v, tk), ch.files)
			})
		}
	})
}

// queuedMessagesCard lists messages queued behind the running turn (with
// send-now and remove actions) and messages currently being steered into it.
func (s *Shell) queuedMessagesCard(c *ui.Context, pal *palette, v *wsView, tk *taskView, running bool) {
	if len(tk.queued) == 0 && len(tk.steering) == 0 && tk.pendingImmediate == "" {
		return
	}
	t := c.Theme()
	cardBox(c, pal, cardPlain).Key("queued-messages").Padding(6, 10).Gap(4).Children(func() {
		for i, st := range tk.steering {
			ui.Row(c).Key(fmt.Sprintf("steer:%d", i)).Height(26).Gap(8).AlignItems(ui.Center).Children(func() {
				markTag(c, pal, t.Accent, "即将插入")
				ui.Text(c, singleLinePreview(st)).FontSize(12.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			})
		}
		if tk.pendingImmediate != "" {
			ui.Row(c).Key("pending-immediate").Height(26).Gap(8).AlignItems(ui.Center).Children(func() {
				markTag(c, pal, t.Accent, "即将发送")
				ui.Text(c, singleLinePreview(tk.pendingImmediate)).FontSize(12.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			})
		}
		for _, q := range tk.queued {
			q := q
			ui.Row(c).Key("q:" + q.id).Height(28).Gap(8).AlignItems(ui.Center).Children(func() {
				tag(c, pal, "排队中")
				ui.Text(c, singleLinePreview(q.text)).FontSize(12.5).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				actionLabel := "发送"
				if running {
					actionLabel = "立即发送"
				}
				b := ui.Row(c).Key("qsend:"+q.id).Height(22).Padding(0, 8).Radius(6).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().Label("将排队消息" + actionLabel).Transition(fade)
				if b.Hovered() {
					b.Background(pal.hover)
				}
				b.Children(func() {
					ui.Text(c, actionLabel).FontSize(11.5).FontWeight(500).TextColor(t.Accent).SingleLine()
				})
				if b.Clicked() {
					s.promoteQueued(v, tk, q.id)
				}
				if smallIconButton(c, pal, icClose, "移除排队消息").Key("qdel:" + q.id).Clicked() {
					s.removeQueued(tk, q.id)
				}
			})
		}
	})
}

func singleLinePreview(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", " "), "\n", " "))
}

// composer is the message box with the task's run controls (the model and
// its thinking effort, and how full the context is) in its foot, and a
// round send (and stop) button in its corner. tk is nil for a task not
// started yet.
func (s *Shell) composer(c *ui.Context, pal *palette, v *wsView, tk *taskView, input *string, placeholder string, lines int, busy bool, send func(string), stop func()) {
	s.composerRunning(c, pal, v, tk, input, placeholder, lines, busy, send, nil, stop)
}

func (s *Shell) composerRunning(c *ui.Context, pal *palette, v *wsView, tk *taskView, input *string, placeholder string, lines int, busy bool, send, immediate func(string), stop func()) {
	disabled, unavailable := false, false
	if tk == nil {
		kind := s.settings.RuntimeFor("")
		if v.draftRuntime != "" {
			kind = v.draftRuntime
		}
		unavailable = !s.isRuntimeReady(kind) && !strings.HasPrefix(kind, draftTerminal)
	} else {
		disabled = tk.meta.RuntimeKind() == "dsh" && s.legacyDSHState() != legacyReady
	}
	s.runtimeSlashMenu(c, pal, v, tk, input)
	s.fullConfirm(c, pal, v, tk)
	messageBoxWithMode(c, pal, input, placeholder, lines, busy || unavailable, send, immediate, stop, func() { s.runControls(c, pal, v, tk) }, disabled)
}

// messageBox is the rounded input with its send (and stop) button, shared
// by tasks and plugin conversations; controls, if any, lead its foot.
func messageBox(c *ui.Context, pal *palette, input *string, placeholder string, lines int, busy bool, send func(string), stop func(), controls func()) {
	messageBoxWithMode(c, pal, input, placeholder, lines, busy, send, nil, stop, controls, false)
}

func messageBoxState(c *ui.Context, pal *palette, input *string, placeholder string, lines int, busy bool, send func(string), stop func(), controls func(), disabled bool) {
	messageBoxWithMode(c, pal, input, placeholder, lines, busy, send, nil, stop, controls, disabled)
}

// refocusInput is the composer to give the keyboard back to in the next
// frame, its caret at the end (UI thread); composerGen counts how often
// each was, its editor made anew each time (the only way to move a caret).
var (
	refocusInput *string
	composerGen  = map[*string]int{}
)

func composerPillButton(c *ui.Context, pal *palette, label, tooltip string, ink, disabled bool) bool {
	t := c.Theme()
	bg, fg := pal.hover, t.Text
	if ink {
		bg, fg = t.Accent, t.AccentText
		if disabled {
			bg, fg = pal.selected, pal.subtle
		}
	} else if disabled {
		bg, fg = pal.hover.Alpha(0.5), pal.subtle
	}
	b := ui.Row(c).Height(30).Padding(0, 11).Radius(15).AlignItems(ui.Center).Justify(ui.Center).Label(label).Tooltip(tooltip).Shrink(0).Transition(fade)
	if !ink {
		b.Border(1, pal.hairline)
	}
	if !disabled {
		b.Cursor(ui.CursorPointer).Focusable()
		if ink {
			b.Shadow(0, 4, 12, -2, glow(c, pal, 0.35))
		}
		if b.Hovered() {
			if ink {
				bg = t.AccentHover
			} else {
				bg = pal.selected
			}
		}
	}
	b.Background(bg).Children(func() {
		ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
	})
	return !disabled && b.Clicked()
}

func messageBoxWithMode(c *ui.Context, pal *palette, input *string, placeholder string, lines int, busy bool, send, immediate func(string), stop func(), controls func(), disabled bool) {
	t := c.Theme()
	// Keyed: a card or menu showing up above it (the 「/」 menu as "/" is
	// typed) must not take the typing away.
	box := cardBox(c, pal, cardPlain).Key("message-box").Padding(12, 10, 10, 14).Gap(8).Transition(fade)
	// Typing lights the box in the accent.
	focused := box.FocusWithin()
	if focused {
		box.Border(1, t.Accent.Alpha(0.5))
	}
	castShadow(box, pal, shadowRest)
	box.Children(func() {
		// A text area reports no Submitted: Enter sends through OnTextKey,
		// Shift+Enter (any modifier) breaks the line, and an input method's
		// own Enter never reaches it.
		refocus := refocusInput == input
		if refocus {
			// Something put text in for the user (a command from the 「/」
			// menu): typing goes on here, after it.
			composerGen[input]++
			refocusInput = nil
		}
		ui.Column(c).Key(composerGen[input]).MinHeight(0).Children(func() {
			area := bareArea(c, input, 14, lines).Placeholder(placeholder).Label("消息").Disabled(disabled)
			if refocus {
				area.Focus()
			}
			area.OnTextKey(func(k ui.TextKey) bool {
				if slashKey(input, k) {
					return true
				}
				if k.Key != ui.KeyEnter {
					return false
				}
				if immediate != nil && k.Mods == ui.Cmd {
					if text := strings.TrimSpace(k.Text()); text != "" && !busy && !disabled {
						k.SetText("")
						immediate(text)
						return true
					}
					return false
				}
				if k.Mods != 0 {
					return false
				}
				if text := strings.TrimSpace(k.Text()); text != "" && !busy && !disabled {
					k.SetText("")
					send(text)
				}
				return true
			})
		})
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			hint := "↵ 发送 · ⇧↵ 换行"
			if immediate != nil {
				hint = "↵ 排队 · " + keyHint("↵", false) + " 立即发送 · ⇧↵ 换行"
			}
			if controls != nil {
				controls()
				ui.Spacer(c)
				if focused {
					ui.Text(c, hint).FontSize(11).TextColor(pal.subtle).SingleLine().Shrink(1).MinWidth(0)
				}
			} else {
				ui.Text(c, hint).FontSize(11).TextColor(pal.subtle).Grow(1).SingleLine()
			}
			text := strings.TrimSpace(*input)
			off := text == "" || busy || disabled
			if immediate != nil {
				if composerPillButton(c, pal, "排队", "排在当前回复之后发送（↵）", false, off) && !off {
					*input = ""
					send(text)
				}
				if composerPillButton(c, pal, "立即发送", withKey("立即插入当前任务发送", "↵"), true, off) && !off {
					*input = ""
					immediate(text)
				}
				if stop != nil && roundButton(c, pal, icStop, "停止", false, false) {
					stop()
				}
			} else {
				if stop != nil && roundButton(c, pal, icStop, "停止", false, false) {
					stop()
				}
				if roundButton(c, pal, icSend, "发送", true, off) && !off {
					*input = ""
					send(text)
				}
			}
		})
	})
}

// entries draws the conversation: the user's messages on the right, the
// replies as text, and between them the work as a thread of steps, each a
// line opened on a click. Steps waiting on an approval (as) are marked.
func (s *Shell) entries(c *ui.Context, pal *palette, v *wsView, tk *taskView, as []*approval, ch changes) {
	asked := map[*events.Entry]bool{}
	for _, a := range as {
		if e := tk.session.Call(a.req.CallID); e != nil {
			asked[e] = true
		}
	}
	es := tk.session.Entries
	for i := 0; i < len(es); {
		e := es[i]
		switch e.Kind {
		case events.User:
			ui.Column(c).Key(e.Key).Gap(6).Children(func() {
				s.entryThumbs(c, e)
				if e.Text != "" {
					ui.Row(c).Children(func() {
						ui.Spacer(c)
						ui.Text(c, e.Text).FontSize(14).LineHeight(1.5).Selectable().Padding(10, 15).Radius(18, 18, 6, 18).Background(pal.userMsg).MaxWidth(540)
					})
				}
			})
			i++
		case events.Assistant:
			ui.Column(c).Key(e.Key).Children(func() {
				if e.Streaming {
					markdown.Stream(c, e.Text, pal.md)
				} else {
					markdown.View(c, e.Text, pal.md)
				}
			})
			i++
		default:
			j := i
			for j < len(es) && es[j].Kind != events.User && es[j].Kind != events.Assistant {
				j++
			}
			steps := es[i:j]
			// A run of steps that is over, with the conversation gone on past
			// it, folds into one line; what is still going on, or waits on
			// the user, stays open. A run folds only once its turn is over:
			// folding it as the reply starts would close it up under the
			// reader as the text comes in.
			fold := j < len(es) && len(steps) >= 2 && settled(steps, asked) && turnOver(es[j:], asked)
			key := "fold:" + e.Key
			open := !fold || tk.open[key]
			// What went wrong outside the calls stays in view under the fold,
			// with why: a turn that failed or was stopped, a compaction that
			// failed; and a switch of permission mode. The fold's line counts
			// only the calls.
			var kept []*events.Entry
			if fold {
				for _, st := range steps {
					if st.Kind == events.Notice || st.Kind == events.ModeSwitch || st.Kind == events.Compaction && st.IsError {
						kept = append(kept, st)
					}
				}
			}
			ui.Column(c).Key("trace:" + e.Key).Children(func() {
				if fold && foldStep(c, pal, key, steps, open, len(kept) == 0) {
					tk.open[key] = !open
				}
				if !open {
					for k, st := range kept {
						if last := k == len(kept)-1; st.Kind == events.Compaction {
							s.compactionStep(c, pal, tk, st, false, last)
						} else {
							noticeStep(c, pal, st, false, last)
						}
					}
					return
				}
				for k, st := range steps {
					first, last := k == 0 && !fold, k == len(steps)-1
					switch st.Kind {
					case events.Tool:
						s.toolStep(c, pal, v, tk, st, first, last, asked[st], ch)
					case events.Reasoning:
						s.reasoningStep(c, pal, tk, st, first, last)
					case events.Compaction:
						s.compactionStep(c, pal, tk, st, first, last)
					default:
						noticeStep(c, pal, st, first, last)
					}
				}
			})
			i = j
		}
	}
}

// The thread of a task's work: each step's mark sits in a column nodeD
// wide on a hairline through the marks, its row stepH high.
const (
	nodeD = 22
	stepH = 30
)

// threadColor is the thread's line.
func threadColor(c *ui.Context, pal *palette) ui.Color {
	return pal.hairline.Mix(c.Theme().TextMuted, 0.12)
}

// step draws one step on the thread: its node, its line (what fills its
// row after the node), and what opens under it (body, if any), the thread
// running on past it to the next step. A step that opens (openable) shows
// its chevron; it reports a click on its row.
func step(c *ui.Context, pal *palette, key, label string, first, last, open, openable bool, node, line, body func()) bool {
	col := ui.Column(c).Key(key)
	thread := threadColor(c, pal)
	col.Draw(func(p *ui.Painter, r ui.Rect) {
		top, bottom := r.Y, r.Y+r.H
		if first {
			top = r.Y + stepH/2
		}
		if last {
			bottom = r.Y + stepH/2
		}
		if bottom > top {
			p.Fill(ui.Rect{X: r.X + nodeD/2 - 0.5, Y: top, W: 1, H: bottom - top}, thread, 0.5)
		}
	})
	clicked := false
	col.Children(func() {
		row := ui.Row(c).Height(stepH).Gap(8).AlignItems(ui.Center).Label(label)
		if openable {
			row.Cursor(ui.CursorPointer).Focusable()
		}
		hot := openable && row.Hovered()
		row.Children(func() {
			ui.Row(c).Size(nodeD, nodeD).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(node)
			face := ui.Row(c).Grow(1).MinWidth(0).Height(stepH-4).Padding(0, 8).Gap(10).AlignItems(ui.Center).Radius(7).Transition(fade)
			if hot {
				face.Background(pal.hover)
			}
			face.Children(func() {
				line()
				if openable {
					// A step's chevron shows on the row under the pointer and on
					// one that is open, so that the rows at rest stay quiet; a
					// fold's always shows, the way into its steps.
					ink := pal.subtle
					if !hot && !open && !strings.HasPrefix(key, "fold:") {
						ink = ui.Transparent
					}
					arrow := ui.Icon(c, icChevron).Size(12, 12).TextColor(ink).Shrink(0)
					target := float32(-90)
					if open {
						target = 0
					}
					arrow.Rotate(arrow.AnimateTo("turn", target, ui.Snappy))
				}
			})
		})
		clicked = openable && row.Clicked()
		if body != nil {
			body()
		}
	})
	return clicked
}

// stepBody insets what opens under a step's line: just under the line, and
// clear of the thread's mark.
func stepBody(c *ui.Context, body func()) {
	ui.Column(c).Padding(2, 0, 10, nodeD+8).Children(body)
}

// node is a step's mark on the thread: on paper, so that the thread
// passes under it, a disc tinted in a state's color when it has one, and
// ringed only when ring is not transparent (a step that waits on the
// user). A step at rest is its bare glyph.
func node(c *ui.Context, pal *palette, ring, tint ui.Color, mark func()) {
	d := float32(nodeD - 4)
	n := ui.Column(c).Size(d, d).Radius(d / 2).Background(tint.Over(pal.content)).AlignItems(ui.Center).Justify(ui.Center)
	if ring.A > 0 {
		n.Border(1, ring)
	}
	n.Children(mark)
}

// settled reports whether a run of steps is over: it made a tool call,
// and none of them still runs, streams, or waits on the user.
func settled(steps []*events.Entry, asked map[*events.Entry]bool) bool {
	calls := 0
	for _, st := range steps {
		if st.Busy() || st.Streaming || asked[st] {
			return false
		}
		if st.Kind == events.Tool {
			calls++
		}
	}
	return calls > 0
}

// turnOver reports whether what comes after a run of steps shows its turn
// over: a user message starts a new one, so that what came before is past,
// and until one comes, nothing there still streams or runs.
func turnOver(es []*events.Entry, asked map[*events.Entry]bool) bool {
	for _, e := range es {
		switch {
		case e.Kind == events.User:
			return true
		case e.Streaming || e.Busy() || asked[e]:
			return false
		}
	}
	return true
}

// foldStep is a run of finished steps folded into one line on the thread:
// a done mark, what the run did, and how many steps it took. A click opens
// it, its steps then following on the thread under this line; it reports
// the click. Closed, it ends the thread when alone (nothing kept in view
// under it).
func foldStep(c *ui.Context, pal *palette, key string, steps []*events.Entry, open, alone bool) bool {
	t := c.Theme()
	what, calls, _, _ := foldSummary(steps)
	count := fmt.Sprintf("%d 步", calls)
	return step(c, pal, key, "做完的 "+count, true, !open && alone, open, true, func() {
		node(c, pal, ui.Transparent, ui.Transparent, func() { ui.Icon(c, icCheck).Size(12, 12).TextColor(pal.subtle) })
	}, func() {
		ui.Text(c, what).FontSize(13).TextColor(t.Text.Mix(t.TextMuted, 0.35)).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		ui.Text(c, count).FontSize(12).FontFeatures("tnum").TextColor(pal.subtle).Shrink(0)
	}, nil)
}

// foldSummary says what a run of steps did, a phrase for each kind of call
// in the order they first came (读了 2026-07.csv，写了 report/Q3.md，运行了 3
// 条命令), with how many calls it made, how many of them failed and how many
// subagents were stopped before they finished.
func foldSummary(steps []*events.Entry) (what string, calls, failed, stopped int) {
	type kind struct {
		verb, last string
		n          int
	}
	var kinds []*kind
	seen := map[string]*kind{}
	for _, e := range steps {
		if e.Kind != events.Tool {
			continue
		}
		calls++
		switch {
		case e.IsError || e.AgentStatus == "error":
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
	}
	parts := make([]string, 0, len(kinds))
	for _, k := range kinds {
		parts = append(parts, foldPhrase(k.verb, k.n, k.last))
	}
	return strings.Join(parts, "，"), calls, failed, stopped
}

// foldWords are, for the calls a fold sums up, the verb in the past and
// what one of them is counted in.
var foldWords = map[string][2]string{
	"运行命令": {"运行了", "条命令"}, "读取文件": {"读了", "个文件"}, "写入文件": {"写了", "个文件"},
	"修改文件": {"改了", "个文件"}, "查看目录": {"查看了", "个目录"}, "搜索": {"搜索了", "次"},
	"访问网页": {"访问了", "个网页"}, "打开网页": {"打开了", "个网页"}, "子代理": {"派了", "个子代理"},
}

// foldPhrase is one kind of call in a fold's line: what the one call was
// done to (a file by its name), or how many there were.
func foldPhrase(verb string, n int, what string) string {
	w, known := foldWords[verb]
	if n == 1 && what != "" {
		switch verb {
		case "读取文件", "写入文件", "修改文件":
			what = filepath.Base(what)
		case "子代理":
			return "派子代理" + what
		}
		if known {
			return w[0] + " " + what
		}
		return verb + " " + what
	}
	if known {
		return fmt.Sprintf("%s %d %s", w[0], n, w[1])
	}
	return fmt.Sprintf("%s %d 次", verb, n)
}

func (s *Shell) toolStep(c *ui.Context, pal *palette, v *wsView, tk *taskView, e *events.Entry, first, last, asked bool, ch changes) {
	t := c.Theme()
	// A subagent's task and answer live on the 分工 rail: its line here opens
	// the card there, in view, rather than a copy of it under the line.
	agent := e.Agent != ""
	open := tk.open[e.Key]
	if agent {
		open = tk.fengong[e.Key]
	}
	var body func()
	if open && !agent {
		body = func() { stepBody(c, func() { s.stepDetail(c, pal, v, tk, e) }) }
	}
	if step(c, pal, e.Key, e.ToolName, first, last, open, true, func() {
		switch {
		case asked:
			node(c, pal, pal.subtle, ui.Transparent, func() { ui.Icon(c, stepIcon(e.ToolName)).Size(11, 11).TextColor(t.Text) })
		case e.Busy():
			node(c, pal, ui.Transparent, ui.Transparent, func() { ui.Spinner(c).Size(11, 11).TextColor(t.TextMuted) })
		default:
			node(c, pal, ui.Transparent, ui.Transparent, func() { ui.Icon(c, stepIcon(e.ToolName)).Size(12, 12).TextColor(pal.subtle) })
		}
	}, func() {
		// What the step did leads; the kind of call is a quiet word before
		// it, as wide on every row, so that the contents line up.
		ui.Text(c, toolVerb(e.ToolName)).FontSize(12).TextColor(pal.subtle).SingleLine().Width(52).Shrink(0)
		summary := entrySummary(*e)
		ink := t.Text.Mix(t.TextMuted, 0.35)
		if e.Agent != "" {
			ui.Text(c, summary).FontSize(12.5).TextColor(ink).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			ui.Text(c, agentProgress(*e)).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		} else {
			// A long command ends in an ellipsis: all of it is in the
			// tooltip, and a click opens it wrapped, with what it printed.
			txt := ui.Text(c, summary).FontSize(12).TextColor(ink).Font(pal.mono).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			if len([]rune(summary)) > 60 {
				txt.Tooltip(clip(summary, 600))
			}
		}
		// What the step did to a file, in lines, at the end of its row.
		if st, ok := ch.steps[e.Key]; ok && !e.Streaming {
			changeStat(c, pal, pal.content, st.added, st.removed)
		}
		if asked {
			ui.Text(c, "等你确认").FontSize(11.5).FontWeight(600).TextColor(t.Text).Shrink(0)
		}
	}, body) {
		if agent {
			s.fengongOpen(c, v, tk, e.Key)
		} else {
			tk.open[e.Key] = !open
		}
	}
}

// stepDetail is what a tool call did, opened under its line, shown as its
// kind reads best: a command and its output as in a terminal, an edit as
// the lines it took out and put in, a file written as its start, a
// subagent's task and answer, and anything else as its arguments and
// output.
func (s *Shell) stepDetail(c *ui.Context, pal *palette, v *wsView, tk *taskView, e *events.Entry) {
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
	failure := func() {
		if e.IsError && e.Result != "" {
			ui.Text(c, clip(e.Result, 4000)).FontSize(12).Font(pal.mono).TextColor(t.TextMuted).Selectable()
		}
	}
	ui.Column(c).Gap(8).Children(func() {
		switch {
		case e.Agent != "":
			s.agentDetail(c, pal, e)
		case verb == "运行命令" && complete && str("command", "cmd") != "":
			out := e.Result
			if out == "" {
				out = e.Output
			}
			terminal(c, pal, str("command", "cmd"), out)
		case verb == "修改文件" && complete:
			path := argPath(e.Args)
			key := "diff:" + e.Key
			// The head of a diff names the file, so the step's own line is
			// not said again beside it.
			switch edits, _ := args["edits"].([]any); {
			case str("old_string", "new_string") != "":
				s.diffOfText(c, pal, v, tk, dir, path, key, str("old_string"), str("new_string"))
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
						s.diffOfText(c, pal, v, tk, dir, p, fmt.Sprintf("%s:%d", key, i), old, new)
					})
				}
			case str("patch", "input", "diff") != "":
				s.diffOfPatch(c, pal, v, tk, dir, path, key, str("patch", "input", "diff"))
			default:
				s.pathLine(c, pal, v, dir, path)
				codeBox(c, pal, clip(prettyArgs(e.Args), 2000), true)
			}
			failure()
		case verb == "读取文件" && complete:
			s.pathLine(c, pal, v, dir, argPath(e.Args))
			if e.Result != "" {
				box := codeBox(c, pal, headLines(e.Result, 40), true)
				if e.IsError {
					box.TextColor(t.Danger)
				}
			}
		case verb == "写入文件" && complete:
			s.pathLine(c, pal, v, dir, argPath(e.Args))
			codeBox(c, pal, headLines(str("content"), 40), true)
			failure()
		default:
			// An argument alone is on the step's line already.
			if e.Args != "" && (!complete || len(args) > 1) {
				label("参数")
				if e.Streaming {
					liveCodeBox(c, pal, "…"+events.Tail(e.Args, 2000))
				} else {
					codeBox(c, pal, clip(prettyArgs(e.Args), 2000), true)
				}
			}
			if e.Result == "" && e.Output != "" {
				label("输出（运行中）")
				codeBox(c, pal, tailLines(e.Output, 40), true)
			}
			if e.Result != "" {
				label("输出")
				box := codeBox(c, pal, clip(e.Result, 4000), true)
				if e.IsError {
					box.TextColor(t.Danger)
				}
			}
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

// pathLine names the file a call touched, with a way to open it.
func (s *Shell) pathLine(c *ui.Context, pal *palette, v *wsView, dir, p string) {
	if p == "" {
		return
	}
	t := c.Theme()
	abs := absIn(dir, p)
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, icFile).Size(13, 13).TextColor(t.TextMuted)
		ui.Text(c, relTo(dir, p)).FontSize(12.5).Font(pal.mono).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).Selectable()
		if s.OpenPath != nil && smallButton(c, btnGhost, "打开").Clicked() {
			s.openPath(v.ws.ID, abs)
		}
	})
}

// codeBox is text in a quiet box, in the code font when mono; it returns
// the text, to color.
func codeBox(c *ui.Context, pal *palette, text string, mono bool) ui.Element {
	var txt ui.Element
	well(c, pal).Padding(10, 12).Children(func() {
		txt = ui.Text(c, text).FontSize(12).LineHeight(1.5).Selectable()
		if mono {
			txt.Font(pal.mono)
		}
	})
	return txt
}

// The room a tool call's arguments take while the model writes them: a
// window of argLines of them, in the code font.
const (
	argLines = 6
	argFont  = 12
	argLead  = 1.5
	argH     = argLines * argFont * argLead
)

// liveCodeBox is a box of a fixed height for what is still being written,
// in the code font: the newest at its bottom and what runs over the top
// cut, so that the box keeps its height as the text comes in.
func liveCodeBox(c *ui.Context, pal *palette, text string) {
	well(c, pal).Padding(10, 12).Children(func() {
		ui.Column(c).Height(argH).Clip().Reverse().Children(func() {
			ui.Text(c, text).FontSize(argFont).LineHeight(argLead).Font(pal.mono).Selectable()
		})
	})
}

// terminal shows a command and what it printed, as a terminal would, in
// one ink whether or not it failed.
func terminal(c *ui.Context, pal *palette, cmd, out string) {
	ui.Column(c).Padding(10, 14, 12).Gap(6).Radius(radL).Background(pal.term).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Start).Children(func() {
			ui.Text(c, "$").FontSize(12).Font(pal.mono).TextColor(pal.termText.Alpha(0.45))
			ui.Text(c, cmd).FontSize(12).Font(pal.mono).TextColor(pal.termText).Selectable().Grow(1).MinWidth(0)
		})
		if out = tailLines(out, 80); strings.TrimSpace(out) != "" {
			col := pal.termText.Alpha(0.72)
			ui.Text(c, out).FontSize(12).Font(pal.mono).LineHeight(1.45).TextColor(col).Selectable()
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
		lines = append(lines[:n], fmt.Sprintf("…（还有 %d 行）", more))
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

// reasoningStep is the model's reasoning: while it streams, its latest
// lines follow under a "思考中" line; once done, its first line is on its
// line, and the rest opens on a click.
func (s *Shell) reasoningStep(c *ui.Context, pal *palette, tk *taskView, e *events.Entry, first, last bool) {
	t := c.Theme()
	open := tk.open[e.Key]
	text := strings.TrimSpace(e.Text)
	head, rest, _ := strings.Cut(text, "\n")
	openable := !e.Streaming && (strings.TrimSpace(rest) != "" || len([]rune(head)) > 60)
	thought := func(text string) {
		ui.Text(c, text).FontSize(thinkFont).LineHeight(thinkLead).TextColor(t.TextMuted).Selectable()
	}
	var body func()
	switch {
	case open:
		body = func() { stepBody(c, func() { thought(text) }) }
	case text != "":
		body = func() { thoughtWindow(c, e) }
	}
	if step(c, pal, e.Key, "思考", first, last, open, openable, func() {
		if e.Streaming {
			node(c, pal, ui.Transparent, ui.Transparent, func() { ui.Spinner(c).Size(11, 11).TextColor(pal.subtle) })
			return
		}
		node(c, pal, ui.Transparent, ui.Transparent, func() { ui.Icon(c, icBulb).Size(12, 12).TextColor(pal.subtle) })
	}, func() {
		if e.Streaming {
			ui.Text(c, "思考中").FontSize(12.5).TextColor(t.TextMuted).Grow(1)
			return
		}
		ui.Text(c, "思考").FontSize(12).TextColor(pal.subtle).SingleLine().Width(52).Shrink(0)
		summary := oneLine(head)
		if open {
			summary = ""
		}
		ui.Text(c, summary).FontSize(12.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
	}, body) {
		tk.open[e.Key] = !open
	}
}

// thoughtWindow is the reasoning under its line while it is written: a
// window of a fixed height, the newest text at its bottom and what runs
// over the top cut, so that the page under it stays put as the text comes
// in. Once the reasoning is done the window closes to nothing, over a
// moment rather than in one frame, so that the page does not jump there
// either.
func thoughtWindow(c *ui.Context, e *events.Entry) {
	t := c.Theme()
	box := ui.Column(c).Key("think:" + e.Key).Clip().Label("思考的内容")
	to := float32(0)
	if e.Streaming {
		to = thinkH
	}
	h := box.AnimateTo(thinkGrow, to, ui.Smooth)
	box.Height(h)
	if h < 1 {
		return
	}
	box.Reverse().Children(func() {
		ui.Column(c).Padding(2, 0, thinkPadH-2, nodeD+8).Children(func() {
			ui.Text(c, events.Tail(e.Text, 8<<10)).FontSize(thinkFont).LineHeight(thinkLead).TextColor(t.TextMuted).Selectable()
		})
	})
}

// compactionStep is a compaction of the conversation's context, a step
// like a tool call's: the summary scrolls under it while it is written,
// and opens in full on a click.
func (s *Shell) compactionStep(c *ui.Context, pal *palette, tk *taskView, e *events.Entry, first, last bool) {
	t := c.Theme()
	open := tk.open[e.Key]
	var body func()
	switch {
	case open && (e.Text != "" || e.Result != ""):
		body = func() {
			stepBody(c, func() {
				ui.Column(c).Gap(6).Children(func() {
					if e.Text != "" {
						codeBox(c, pal, clip(e.Text, 8000), false)
					}
					if e.Result != "" {
						ui.Text(c, e.Result).FontSize(12).TextColor(t.Danger).Selectable()
					}
				})
			})
		}
	case e.Streaming && e.Text != "":
		body = func() { stepBody(c, func() { liveBox(c, pal, tailLines(e.Text, 6), false, false) }) }
	}
	verb := "已压缩上下文"
	switch {
	case e.Streaming:
		verb = "正在压缩上下文"
	case e.IsError:
		verb = "压缩上下文失败"
	}
	if step(c, pal, e.Key, "压缩上下文", first, last, open, true, func() {
		switch {
		case e.Streaming:
			node(c, pal, ui.Transparent, ui.Transparent, func() { ui.Spinner(c).Size(11, 11).TextColor(t.TextMuted) })
		default:
			node(c, pal, ui.Transparent, ui.Transparent, func() { ui.Icon(c, icFold).Size(12, 12).TextColor(pal.subtle) })
		}
	}, func() {
		ui.Text(c, verb).FontSize(12.5).TextColor(t.TextMuted).Shrink(0)
		// While it is written, the summary scrolls under the line instead.
		line := oneLine(e.Text)
		if e.Streaming && !open || open {
			line = ""
		}
		ui.Text(c, line).FontSize(12.5).TextColor(pal.subtle).SingleLine().Grow(1).MinWidth(0)
	}, body) {
		tk.open[e.Key] = !open
	}
}

// noticeStep is how a turn that did not complete ended, among its steps:
// what happened on its line, in the thread's one ink like every step, and
// why in full under it, to read and copy.
func noticeStep(c *ui.Context, pal *palette, e *events.Entry, first, last bool) {
	t := c.Theme()
	head, why := noticeParts(e.Text)
	var body func()
	if why != "" {
		body = func() {
			stepBody(c, func() {
				ui.Text(c, why).FontSize(12.5).LineHeight(1.5).TextColor(t.TextMuted).Selectable()
			})
		}
	}
	step(c, pal, e.Key, e.Text, first, last, false, false, func() {
		node(c, pal, ui.Transparent, ui.Transparent, func() { dot(c, pal.subtle) })
	}, func() {
		ui.Text(c, head).FontSize(13).FontWeight(500).TextColor(t.Text.Mix(t.TextMuted, 0.35)).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Tooltip(e.Text).Selectable()
	}, body)
}

// endedShort is the notice the task's latest turn ended with, when it
// ended other than completed (it failed, or was stopped), or nil.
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
		col = pal.termText.Alpha(0.75)
	} else {
		box.Background(pal.code).Border(1, pal.hairline)
	}
	box.Children(func() {
		txt := ui.Text(c, text).FontSize(12).LineHeight(1.45).TextColor(col)
		if mono || term {
			txt.Font(pal.mono)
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

// toolVerb names a tool call the way a person would.
func toolVerb(name string) string {
	switch strings.ToLower(name) {
	case "bash", "shell", "exec":
		return "运行命令"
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
	}
	return name
}

// agentProgress is what a subagent call's line says after its task: its
// steps so far and what it is doing, or how it ended.
func agentProgress(e events.Entry) string {
	return joinParts(agentStepWord(e), agentDoing(e))
}

// agentStepWord is how many steps a subagent has taken, "" before its first.
func agentStepWord(e events.Entry) string {
	if e.AgentSteps > 0 {
		return fmt.Sprintf("%d 步", e.AgentSteps)
	}
	return ""
}

// agentDoing is what a subagent is doing now, or how it ended, said after
// how many steps it has taken.
func agentDoing(e events.Entry) string {
	switch e.AgentStatus {
	case "running":
		if e.AgentTool != "" {
			return strings.TrimSpace("正在" + toolVerb(e.AgentTool) + " " + toolSummary(e.AgentArgs))
		}
		return "开始"
	case "ok":
		return "已完成"
	case "stopped":
		return "已停止"
	}
	return "出错"
}

// joinParts joins what a line says in parts with a middle dot, leaving out
// the parts that have nothing to say.
func joinParts(parts ...string) string {
	var out []string
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, " · ")
}

// entrySummary is what a tool entry's line shows after its verb. A click
// or an entry into a page names the element it reached, once the call is
// done and its result says so ({"result":{"clicked":"[e3] link \"关于\""}}).
func entrySummary(e events.Entry) string {
	switch strings.ToLower(e.ToolName) {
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
	// Arguments the model is still writing.
	if p := partialStrings(args); len(p) > 0 {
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
		text += fmt.Sprintf(" · 待上传 %d 条", pending)
	}
	ui.Text(c, text).FontSize(12).TextColor(c.Theme().TextMuted)
}

// conversationUI is the task conversation's state kept on Shell.
type conversationUI struct {
	filesMenu bool // the list of the files the shown task changed is open
}
