package shell

import (
	"encoding/json"
	"fmt"
	"runtime"
	"strings"

	vterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/linediff"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// termStatus is a terminal session's state, the same in its title bar,
// the sidebar and the task panel (ADR 0014「状态」).
func (s *Shell) termStatus(v *wsView, tk *taskView) (mark, string) {
	ts := tk.term
	switch {
	case ts.rejoining:
		return markRun, tx("正在接回")
	case ts.launching:
		return markRun, tx("启动中")
	case !ts.alive() && !tk.meta.Placement.Hibernated.IsZero():
		return markRest, wordHibernated
	case !ts.alive() && tk.meta.Terminal.Exited:
		if tk.meta.Terminal.ExitCode > 0 {
			return markStop, fmt.Sprintf(tx("已退出（%d）"), tk.meta.Terminal.ExitCode)
		}
		return markStop, tx("已退出")
	case !ts.alive():
		return markRest, tx("未启动")
	case v.waiting(tk):
		return markWait, wordWaits
	case tk.session.Running():
		return markRun, wordTermRun
	}
	if m, word, ok := hookStatus(ts.status); ok {
		return m, word
	}
	return markDone, tx("空闲")
}

// terminalTaskView is a terminal session's page: its title bar with the
// view switch, and the conversation or the terminal under it, beside the
// side panel of files and changes.
func (s *Shell) terminalTaskView(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	ts := tk.term
	meta := tk.meta.Terminal
	view := termView(tk)
	separate := v.desk.terminalVisible(tk.meta.ID)
	if separate && ts.unreadable == "" {
		view = viewConversation
	}
	overview := view != viewTerminal && !ts.missing
	m, word := s.termStatus(v, tk)
	mark := func() { headIcon(c, icTerminal) }
	if meta.Program != termsess.Shell {
		mark = func() { s.agentFace(c, meta.Program, headFace) }
	}
	parts := []string{v.ws.Name, termsess.Title(meta.Program), tx("终端会话")}
	if tk.isACP() {
		parts[2] = tx("原生对话")
	}
	if !tk.meta.CreatedAt.IsZero() {
		parts = append(parts, fmt.Sprintf(tx("%s 开始"), when(tk.meta.CreatedAt)))
	}
	sw := s.sheetW(c)
	wideActions := sw >= 860
	narrowHeader := sw < 680
	pageHeader(c, pal, head{mark: mark, title: taskTitle(tk), tip: taskTitle(tk) + " · " + strings.Join(parts, " · "), status: func() {
		statusTag(c, pal, m, word)
		s.statusHookHint(c, pal, tk)
		if sw >= 1100 {
			headMeta(c, pal, strings.Join(parts, " · "))
		}
		if !overview && sw >= 1100 && tk.meta.Worktree != nil {
			tag(c, pal, tk.meta.Worktree.Branch)
		}
		if n := s.prLink(v, tk); !overview && n > 0 && s.sideRoom(c) {
			tag(c, pal, fmt.Sprintf(tx("分支 PR #%d"), n))
		}
	}, actions: func() {
		if overview && !narrowHeader {
			tk.chat.reader.buttons(c, pal)
		}
		if !tk.isACP() && termsess.Rich(meta.Program) && ts.unreadable == "" {
			termViewSwitch(c, pal, view == viewTerminal, narrowHeader, func(toTerminal bool) {
				if toTerminal && separate {
					v.desk.focusTerminal(tk.meta.ID)
				} else if toTerminal {
					s.setTermView(v, tk, viewTerminal)
				} else {
					s.setTermView(v, tk, viewConversation)
				}
			})
		}
		s.newAgentChatButton(c, v, tk)
		if wideActions {
			s.switchAgentButton(c, pal, v, tk)
			if why := s.convertBlocked(v, tk); !tk.isACP() && why != "-" {
				// 转成任务 (ADR 0014 决定 6): the same agent session goes on
				// as a task of the user's own executor.
				b := button(c, btnSecondary, tx("转成任务")).Key("hdr-convert").Tooltip(tx("挂断终端，由本机执行者接着这个会话做"))
				if why != "" {
					b.Tooltip(why)
				}
				if b.Clicked() {
					s.convertToTask(v, tk)
				}
			}
		}
		switch {
		case tk.isACP() && ts.alive():
			if button(c, btnSecondary, tx("结束连接")).Key("hdr-primary").Clicked() {
				s.hangUp(v, tk)
			}
		case ts.term != nil:
			if button(c, btnSecondary, tx("结束终端")).Key("hdr-primary").Label(tx("结束终端")).Tooltip(tx("结束整个终端会话")).Clicked() {
				if s.termPrefs().active.ConfirmClose && ts.alive() {
					ts.ending = true
				} else {
					s.hangUp(v, tk)
				}
			}
		case meta.Exited && !ts.launching && tk.meta.HandedTo != "":
			if to := tk.meta.HandedTo; to != "-" && button(c, btnPrimary, tx("去接手的会话")).Key("hdr-primary").Clicked() {
				s.openTask(v, to)
			}
		case meta.Exited && !ts.launching && s.linkedTask(v, tk) != nil:
			// The session went on as a task: it comes back to the
			// terminal from there, the hold moving with it.
			if button(c, btnPrimary, tx("在终端里打开")).Key("hdr-primary").Clicked() {
				s.openInTerminal(v, s.linkedTask(v, tk))
			}
		case meta.Exited && !ts.launching:
			if button(c, btnPrimary, tx("继续")).Key("hdr-primary").Clicked() {
				s.launchTerminal(v, tk, meta.Program != termsess.Shell && meta.AgentSession != "", false, "")
			}
		}
		if overview {
			s.overviewButton(c, pal, v, tk, changes{})
		}
		s.sideToggleButton(c, pal, v)
		more := iconButton(c, pal, icMore, tx("更多"), false).Key("hdr-more")
		if narrowHeader {
			tk.chat.reader.opener = more
		}
		more.PopoverMenuButton(func(mn *ui.Menu) {
			if narrowHeader && overview {
				tk.chat.reader.menuItems(mn)
				mn.Separator()
			}
			if !wideActions {
				if why := s.convertBlocked(v, tk); !tk.isACP() && why != "-" {
					if mn.Item(tx("转成任务")).Disabled(why != "").Chosen() {
						s.convertToTask(v, tk)
					}
				}
			}
			if tk.meta.Worktree != nil && mn.Item(tx("查看改动")).Chosen() {
				s.openTaskDiff(v.ws.ID, tk.meta.ID)
			}
			s.switchMenu(mn, v, tk)
			if mn.Item(tx("从列表移除")).Disabled(ts.alive() || ts.launching).Chosen() {
				s.askRemoveTask(v, tk)
			}
		})
	}})
	if ts.ending {
		s.endTerminalDialog(c, pal, v, tk)
	}
	s.sideColumn(c, pal, v, tk, func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
			switch {
			case ts.missing:
				s.installCard(c, pal, v, tk)
			case view == viewTerminal && separate:
				ui.Text(c, tx("终端正在独立标签中显示")).FontSize(13).TextColor(pal.subtle)
			case view == viewTerminal && s.terminalInSide(v, tk):
				s.terminalOverview(c, pal, v, tk)
			case view == viewTerminal:
				s.terminalPane(c, pal, v, tk)
			default:
				s.overviewLayout(c, pal, v, tk, changes{}, func() { s.termConversation(c, pal, v, tk) })
			}
		})
	})
}

// endTerminalDialog asks before the program in tk is ended.
func (s *Shell) endTerminalDialog(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	ts := tk.term
	open := ts.alive()
	ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.28)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		panel.Key("terminal-end").Width(400).MaxWidthPercent(92).Radius(radL).Background(pal.content).Border(1, pal.hairline).Clip().Label(tx("结束这个终端？"))
		ui.Column(c).Padding(20).Gap(12).Children(func() {
			heading(c, tx("结束这个终端？"), headingCard)
			ui.Text(c, tx("里面的程序还在运行，结束后会停止。")).FontSize(13).TextColor(pal.subtle)
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if button(c, btnGhost, tx("取消")).Clicked() {
					open = false
				}
				if button(c, btnDanger, tx("确认结束")).Clicked() {
					open = false
					s.hangUp(v, tk)
				}
			})
		})
	})
	ts.ending = open
}

// termViewSwitch draws the segmented 「客户端 / 终端」 switch in a rich
// terminal session's title bar (both local and resident-host sessions).
// When compact is true (narrow header), it shows icons only with tooltips.
func termViewSwitch(c *ui.Context, pal *palette, inTerminal, compact bool, onSwitch func(toTerminal bool)) {
	segmentTrack(c, pal, "view-switch", func() {
		for _, opt := range []struct {
			term                  bool
			key, text, label, tip string
			ic                    *ui.SVG
		}{
			{false, viewConversation, tx("客户端"), tx("切到对话视图"), tx("切到客户端对话视图，程序不重开"), icChat},
			{true, viewTerminal, tx("终端"), tx("切到终端视图"), tx("切到终端视图，程序不重开"), icTerminal},
		} {
			active := inTerminal == opt.term
			seg := segmentCell(c, pal, "view:"+opt.key, opt.label, active).Tooltip(opt.tip)
			seg.Children(func() {
				segmentIcon(c, opt.ic, active)
				if !compact {
					segmentText(c, opt.text, active)
				}
			})
			if seg.Clicked() && !active && onSwitch != nil {
				onSwitch(opt.term)
			}
		}
	})
}

// switchAgentButton is a direct 「切换 Agent」 popover button in a terminal
// session's title bar so the user can hand off to another agent in one click.
func (s *Shell) switchAgentButton(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	why := s.switchBlocked(tk)
	if why == "-" {
		return
	}
	b := button(c, btnSecondary, tx("切换 Agent")).Key("hdr-switch-agent").Tooltip(tx("带着当前对话和目录状态，切换到别的 Agent 继续"))
	if why != "" {
		b.Tooltip(why)
	}
	b.PopoverMenuButton(func(mn *ui.Menu) {
		if why != "" {
			mn.Item(why).Disabled(true)
			return
		}
		cur := taskAgent(tk)
		n := 0
		for _, d := range s.agentDestinations() {
			if d.kind == cur {
				continue
			}
			n++
			if mn.Item(d.label).Chosen() {
				s.switchAgent(v, tk, d.kind)
			}
		}
		if n == 0 {
			mn.Item(tx("没有别的可用 Agent")).Disabled(true)
		}
		mn.Separator()
		if mn.Item(tx("管理 Agent…")).Chosen() {
			s.page, s.prefs.tab = PageSettings, tabAgents
		}
	})
}

// terminalPane is the terminal view: the TUI filling the page, or after
// the program ended its scrollback, with a way to go on.
func (s *Shell) terminalPane(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	ts := tk.term
	if ts.unreadable != "" || ts.err != "" {
		ui.Column(c).Padding(8, 16, 0).Gap(4).Children(func() {
			if ts.unreadable != "" {
				noteBar(c, pal, icAlert, ts.unreadable, "", nil)
			}
			if ts.err != "" {
				errorNote(c, ts.err)
			}
		})
	}
	term := ts.term
	if term == nil {
		if ts.hist == nil {
			ts.hist = s.historyTerminal(v, tk, s.App.TerminalDir(tk.meta.ID), ts.exitHistory)
		}
		term = ts.hist
	}
	if term == nil {
		ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			msg := tx("终端已退出。点「继续」重新打开。")
			if ts.launching {
				msg = tx("正在打开终端…")
			}
			ui.Text(c, msg).TextColor(c.Theme().TextMuted)
		})
		return
	}
	ui.Column(c).Key("term:"+tk.meta.ID).Grow(1).MinHeight(0).Padding(4, 8).Children(func() {
		s.terminalGrid(c, pal, v, tk, term, ts.term != nil, ts.term != nil)
	})
	if ts.term == nil && !ts.launching {
		ui.Text(c, tx("程序已退出，上面是它最后的终端内容。")).FontSize(12).TextColor(pal.subtle).Padding(4, 16, 8)
	}
}

// noteBar is a one-line notice over the conversation, with a button.
func noteBar(c *ui.Context, pal *palette, ic *ui.SVG, text, action string, click func()) {
	t := c.Theme()
	ui.Row(c).Key("note:"+text).Padding(8, 12).Gap(8).AlignItems(ui.Center).Radius(radL).Background(pal.waitFill).Border(1, pal.waitEdge).Children(func() {
		ui.Icon(c, ic).Size(15, 15).TextColor(pal.waiting.Mix(t.Text, 0.25)).Shrink(0)
		ui.Text(c, text).FontSize(13).LineHeight(1.45).Grow(1).MinWidth(0)
		if action != "" && button(c, btnPrimary, action).Shrink(0).Clicked() && click != nil {
			click()
		}
	})
}

// termConversation is the conversation view: the transcript's entries as
// a task's, what waits on the user, and the composer that types into the
// TUI.
func (s *Shell) termConversation(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	t := c.Theme()
	ts := tk.term
	meta := tk.meta.Terminal
	as, qs := v.pending(tk)
	tk.chat.reader.bar(c, pal, s.readerKeys(v, tk), func() []chatLine { return taskLines(tk) })
	var rows []threadRow
	add := func(key string, draw func()) { rows = append(rows, threadRow{key: key, draw: draw}) }
	if len(displayEntries(tk)) == 0 {
		add("hint", func() {
			msg := fmt.Sprintf(tx("这是你自己的 %s，在「%s」里运行。在下面输入，就像在终端里打字一样。"), termsess.Title(meta.Program), v.ws.Name)
			switch {
			case ts.launching:
				msg = fmt.Sprintf(tx("正在打开 %s…"), termsess.Title(meta.Program))
			case tk.isACP() && ts.alive():
				msg = fmt.Sprintf(tx("已连接 %s，可以开始对话。"), termsess.Title(meta.Program))
			case ts.term == nil && meta.Exited:
				msg = tx("这个会话没有可显示的对话记录。")
			}
			if ts.term != nil && !ts.launching {
				terminalFallback(c, pal, tk)
			} else {
				ui.Text(c, msg).TextColor(t.TextMuted).LineHeight(1.5)
			}
		})
	}
	rows = append(rows, s.entryRows(c, pal, v, tk, tk.changesOf(displayEntries(tk)))...)
	if tk.session.Running() && !s.termAsking(v, tk) {
		add("replying", func() {
			if tk.isACP() {
				status(c, pal, markRun, tx("正在回复…"))
			} else {
				s.replyingLine(c, pal, tk)
			}
		})
	}
	if ts.err != "" {
		add("err", func() { errorNote(c, ts.err) })
	}
	tk.thread.find(&tk.chat.reader, rows)
	s.thread(c, pal, &tk.thread, &tk.scroll, tk.meta.ID, 28, 36, foldsOpen(tk.open), rows)
	jumpToLatest(c, tk)
	ui.Column(c).Padding(0, s.chatGutter(c), 16).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Width(pal.chatW()).MaxWidthPercent(100).Gap(8).Children(func() {
			if ts.needsTerminal {
				why := tx("需要在终端里操作")
				if ts.why != "" {
					why += "：" + clip(terminalWhy(ts.why), 200)
				}
				noteBar(c, pal, icTerminal, why, tx("去终端"), func() {
					if v.desk.terminalVisible(tk.meta.ID) {
						v.desk.focusTerminal(tk.meta.ID)
						return
					}
					s.setTermView(v, tk, viewTerminal)
				})
			}
			for _, a := range as {
				s.approvalCard(c, pal, v, a, nil)
			}
			for _, q := range qs {
				s.questionCard(c, pal, v, q, nil)
			}
			s.handedNotes(c, pal, v, tk)
			if tk.isACP() {
				s.acpComposer(c, pal, v, tk)
				return
			}
			linked := s.linkedTask(v, tk)
			switch {
			case tk.meta.HandedTo != "":
			case ts.term == nil && meta.Exited && linked != nil:
				noteBar(c, pal, icAlert, fmt.Sprintf(tx("这个会话已转成任务「%s」，由本机执行者接着做。要回到终端，点「在终端里打开」。"), taskTitle(linked)), tx("打开任务"), func() {
					s.openTask(v, linked.meta.ID)
				})
			case ts.term == nil && meta.Exited:
				noteBar(c, pal, icAlert, tx("程序已退出。「继续」会用 resume 接着这个会话往下。"), tx("继续"), func() {
					s.launchTerminal(v, tk, meta.AgentSession != "", false, "")
				})
			case linked != nil && linked.meta.HeldBy == tk.meta.ID:
				noteBar(c, pal, icTerminal, fmt.Sprintf(tx("你在终端里接手了任务「%s」：期间它不接收别的输入。结束或「转成任务」后交还给它。"), taskTitle(linked)), "", nil)
			}
			tk.chat.reader.quoteBar(c, pal, &tk.input)
			s.slashMenu(c, pal, &tk.input, func() ([]termsess.Command, string) {
				if ts.cmdLoading {
					return s.termCommands(tk), tx("正在读取命令…")
				}
				return s.termCommands(tk), ""
			})
			s.attachments(c, pal, tk)
			var onStop func()
			if tk.session.Running() && ts.term != nil {
				onStop = func() { s.terminalStop(tk) }
			}
			// Until the program is ready a message could go to a login or
			// trust dialog, or nowhere.
			paused := ts.term == nil || ts.needsTerminal || !ts.sessionStarted
			placeholder := fmt.Sprintf(tx("输入到 %s 终端…"), termsess.Title(meta.Program))
			switch {
			case ts.needsTerminal:
				placeholder = tx("程序在终端里等你操作，处理完再发")
			case ts.term != nil && !ts.sessionStarted:
				placeholder = fmt.Sprintf(tx("%s 正在启动，准备好就能发"), termsess.Title(meta.Program))
			}
			files := s.imageFiles(func() int { return len(ts.attach) }, 0, func(path string, _ int64) { s.attachImage(tk, path) })
			messageBox(c, pal, &tk.input, "task:"+tk.meta.ID, placeholder, 1, false, func(text string) {
				s.terminalSend(v, tk, text)
			}, onStop, func(composerFit) {
				// A terminal session's own words: its ＋ adds a picture, and
				// the mark beside it says whose account it runs on.
				b := composerSquare(c, pal, icPlus, tx("加到这条消息"))
				b.PopoverMenuButton(func(mn *ui.Menu) {
					if mn.Item(tx("添加图片…")).Chosen() {
						s.pickImages(tk)
					}
				})
				ui.Row(c).Key("term-own").Gap(4).AlignItems(ui.Center).Shrink(1).MinWidth(0).
					Tooltip(fmt.Sprintf(tx("这是你自己的 %s，用你的账号和设置运行；模型流量不经 Alcove。输入 / 看命令。"), termsess.Title(meta.Program))).Children(func() {
					ui.Icon(c, icTerminal).Size(14, 14).TextColor(pal.subtle).Shrink(0)
					ui.Text(c, termsess.Title(meta.Program)).FontSize(11.5).TextColor(pal.subtle).SingleLine().Ellipsis("…").MinWidth(0)
				})
			}, nil, paused, files, s.taskEditor(v, tk), func() []string { return userWords(tk) })
		})
	})
}

// replyingLine says the agent is at work; opened, it shows the terminal's
// last lines as they are, unparsed (ADR 0014 决定 3).
func (s *Shell) replyingLine(c *ui.Context, pal *palette, tk *taskView) {
	t := c.Theme()
	key := "replying"
	open := tk.open[key]
	r := reach(ui.Row(c).Key(key), 18).Gap(8).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().Label(tx("正在回复"))
	r.Children(func() {
		ui.Spinner(c).Size(12, 12).TextColor(pal.running)
		ui.Text(c, tx("正在回复…")).FontSize(13).TextColor(t.TextMuted)
		ui.Text(c, map[bool]string{false: tx("看终端最后几行"), true: tx("收起")}[open]).FontSize(12).TextColor(pal.subtle)
	})
	if r.Clicked() {
		tk.open[key] = !open
	}
	if open && tk.term.term != nil {
		liveBox(c, pal, tailLines(tk.term.term.Text(), 12), true, true)
	}
}

// installCard is shown when the login shell does not find the program
// (ADR 0014 决定 5).
func (s *Shell) installCard(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	t := c.Theme()
	ts := tk.term
	program := tk.meta.Terminal.Program
	cmd := installCommand(program)
	ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Padding(32).Children(func() {
		cardBox(c, pal, cardPlain).Width(560).MaxWidthPercent(100).Children(func() {
			ui.Column(c).Padding(16, 20).Gap(12).Children(func() {
				heading(c, tx("没有找到 ")+termsess.Title(program), headingCard)
				ui.Text(c, fmt.Sprintf(tx("在你的登录 shell 的 PATH 里没有找到 `%s` 命令。装好以后，Alcove 用的就是你在系统终端里用的那一个。"), program)).FontSize(13).LineHeight(1.5).TextColor(t.TextMuted)
				if cmd != "" {
					ui.Text(c, tx("官方安装命令：")).FontSize(12).FontWeight(600).TextColor(pal.subtle)
					codeBox(c, pal, cmd, true)
				}
				if program == termsess.Codex {
					ui.Text(c, tx("也可以在「设置 › Agent」里装 Codex 运行时插件，它会下载 Codex。")).FontSize(12.5).TextColor(t.TextMuted)
				}
				ui.Row(c).Gap(8).Children(func() {
					if cmd != "" && button(c, btnSecondary, tx("在终端里运行安装命令")).Clicked() {
						s.runInstall(v, tk, cmd)
					}
					if program == termsess.Codex && button(c, btnSecondary, tx("打开 Agent 设置")).Clicked() {
						s.page, s.prefs.tab = PageSettings, tabAgents
					}
					if button(c, btnSecondary, tx("重新检测")).Clicked() && !ts.launching {
						s.launchTerminal(v, tk, false, false, "")
					}
				})
			})
		})
	})
}

func installCommand(program string) string {
	switch program {
	case termsess.Claude:
		if runtime.GOOS == "windows" {
			return "irm https://claude.ai/install.ps1 | iex"
		}
		return "curl -fsSL https://claude.ai/install.sh | bash"
	}
	if a, ok := agents.Get(program); ok && a.Supported() {
		return a.InstallCommand()
	}
	return ""
}

// runInstall runs the install command in a login shell in the session's
// terminal view, after the user's click; once it ends, the session checks
// again and starts.
func (s *Shell) runInstall(v *wsView, tk *taskView, cmd string) {
	ts := tk.term
	sh := termsess.LoginShell()
	argv := []string{sh, "-l", "-c", cmd}
	if runtime.GOOS == "windows" {
		argv = []string{sh, "-NoLogo", "-Command", cmd}
	}
	opts := vterm.Options{Command: argv, Dir: v.ws.Dir,
		OnExit: func(code int) {
			s.post(func() {
				s.withLocalState(func() {
					ts.installing = false
					if code == 0 {
						ts.closeHistory()
						s.launchTerminal(v, tk, false, false, "")
					} else {
						ts.err = fmt.Sprintf(tx("安装命令没有成功（代码 %d），可以在终端视图里看输出。"), code)
					}
				})
			})
		}}
	started := s.configureTerminal(&opts)
	term, err := vterm.New(opts)
	if err != nil {
		ts.err = tx("无法打开终端：") + describe(err)
		return
	}
	started(term)
	ts.closeHistory()
	ts.missing, ts.installing, ts.hist = false, true, term
	tk.meta.Terminal.View = viewTerminal
}

// terminalPanel is the side panel: the session folder's files, and what
// git says changed in it.
// terminalChanges is a terminal session's uncommitted changes, as the
// right column's 改动 panel shows them.
func (s *Shell) terminalChanges(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	t := c.Theme()
	ts := tk.term
	dir := ts.dir
	if dir == "" {
		dir = terminalDir(v, tk)
		ts.dir = dir
	}
	s.refreshChanges(tk)
	ui.Column(c).Key("term-changes").Children(func() {
		cardHead(c, pal, icPencil, fmt.Sprintf(tx("改动（%d）"), len(ts.changes)), func() {
			// The whole diff, where lines take comments for the TUI (ADR 0018).
			if (tk.meta.Worktree != nil || len(ts.changes) > 0) && iconButton(c, pal, icOpen, tx("查看改动并评论"), false).Size(26, 26).Clicked() {
				s.openTerminalDiff(v, tk)
			}
		})
		ui.Column(c).MaxHeight(260).Children(func() {
			ui.Scroll(c).Children(func() {
				ui.Column(c).Padding(4).Children(func() {
					if len(ts.changes) == 0 {
						ui.Text(c, tx("没有未提交的改动")).FontSize(12).TextColor(pal.subtle).Padding(4, 8)
					}
					for _, ch := range ts.changes {
						r := ui.Row(c).Key("chg:"+ch.path).Height(28).Gap(8).Padding(0, 8).AlignItems(ui.Center).Radius(7).Cursor(ui.CursorPointer).Focusable().Label(ch.path).Transition(fade)
						if r.Hovered() {
							r.Background(pal.hover)
						}
						r.Children(func() {
							mark, color := tx("改"), t.Accent
							if ch.code == "??" || ch.code == "A" {
								mark, color = tx("新"), pal.done
							} else if ch.code == "D" {
								mark, color = tx("删"), t.Danger
							}
							markTag(c, pal, color, mark)
							ui.Text(c, ch.path).FontSize(12).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						})
						if r.Clicked() {
							if _, ok := ts.patches[ch.path]; ok {
								delete(ts.patches, ch.path)
							} else {
								s.loadPatch(tk, ch.path)
							}
						}
						if p, ok := ts.patches[ch.path]; ok && p != "…" {
							ui.Column(c).Key("patch:"+ch.path).Padding(2, 4, 4).Children(func() {
								s.drawDiff(c, pal, diffDraw{
									lines: linediff.Patch(clip(p, 6000)), key: "patch:" + ch.path,
									path: ch.path, dir: dir, ws: v.ws.ID, open: tk.open, fold: diffFold,
								})
							})
						}
					}
				})
			})
		})
	})
}

// terminalApprovalCard is a terminal session's permission request, in the
// shape every approval has: what it is about in one sentence, why, the
// command or the change itself, and 允许 or 拒绝.
func (s *Shell) terminalApprovalCard(c *ui.Context, pal *palette, v *wsView, a *approval, foot func(*ui.Context, *palette)) {
	t := c.Theme()
	ta := a.term
	args := string(ta.input)
	var m map[string]any
	json.Unmarshal(ta.input, &m)
	str := func(k string) string { x, _ := m[k].(string); return x }
	cmd, oldStr, newStr, content, plan := str("command"), str("old_string"), str("new_string"), str("content"), str("plan")
	rawArgs := ""
	if cmd == "" && oldStr == "" && newStr == "" && content == "" && plan == "" && args != "" && args != "null" && args != "{}" {
		rawArgs = prettyArgs(args)
	}
	long := oldStr != "" || newStr != "" || content != "" || plan != "" || rawArgs != ""
	waitCard(c, pal, "ask:"+a.req.RequestID).Children(func() {
		details := func() {
			approvalHead(c, approvalTitle(ta.tool, a.req.Reason), func() {
				ui.Text(c, fmt.Sprintf(tx("%s 在终端里请求"), termsess.Title(ta.tk.meta.Terminal.Program))).FontSize(12).TextColor(pal.subtle).SingleLine().Shrink(0)
			})
			if a.req.Reason != "" {
				ui.Text(c, a.req.Reason).FontSize(13).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Tooltip(a.req.Reason)
			}
			switch {
			case cmd != "":
				shown := clip(cmd, 2000)
				long = long || approvalLong(c, pal, shown, approvalCommand(c, pal, shown, a.expanded))
			case oldStr != "" || newStr != "":
				s.pathLine(c, pal, v, ta.tk.term.dir, str("file_path"))
				if a.expanded {
					s.drawDiff(c, pal, diffDraw{lines: linediff.Lines(oldStr, newStr), key: "ask:" + a.req.RequestID, open: ta.tk.open, context: diffCtx, fold: diffFold})
				}
			case content != "":
				s.pathLine(c, pal, v, ta.tk.term.dir, str("file_path"))
				if a.expanded {
					codeBox(c, pal, headLines(content, 30), true)
				}
			case plan != "":
				if a.expanded {
					codeBox(c, pal, clip(plan, 4000), false)
				}
			case rawArgs != "":
				if a.expanded {
					codeBox(c, pal, clip(rawArgs, 2000), true)
				}
			}
			if long {
				label := tx("完整命令")
				if cmd == "" {
					label = tx("展开详情")
				}
				if a.expanded {
					label = tx("收起")
				}
				if smallButton(c, btnGhost, label).Key("toggle").Clicked() {
					a.expanded = !a.expanded
				}
			}
		}
		if a.expanded {
			approvalScrollBody(c, details)
		} else {
			details()
		}
		if foot != nil {
			foot(c, pal)
		}
		s.approvalButtons(c, pal, a, func(choice string) { s.chooseApproval(a, choice) }, func() {
			if button(c, btnSecondary, tx("在终端里回答")).Clicked() {
				answer(a, answerInTerminal)
			}
		})
	})
}

// The 新建 chevron's popover lists the terminal tasks itself (看板's
// newEntryButton): Claude Code, Codex or a terminal, each in its own worktree
// where the workspace can grow one, under 新终端任务 — apart from 交给 above
// it, whose rows are who takes the task. A row there says what it is
// (终端 · Claude Code) and, on a line under it, how it differs from handing
// the task over (在终端里自己操作), beside the program's one face.
//
// sessionItem is a program's row in 新终端任务 as it is labeled for
// assistive tech and tests: "新终端任务 · Claude Code".
func sessionItem(program string) string {
	return tx("新终端任务 · ") + termsess.Title(program)
}
