package shell

import (
	"encoding/json"
	"fmt"
	"math"
	"runtime"

	vterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/linediff"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// termStatus is a terminal session's state, the same in its title bar,
// the sidebar and the task panel (ADR 0014「状态」).
func (s *Shell) termStatus(v *wsView, tk *taskView) (mark, string) {
	ts := tk.term
	switch {
	case ts.launching:
		return markRun, "启动中"
	case ts.term == nil && tk.meta.Terminal.Exited:
		if tk.meta.Terminal.ExitCode > 0 {
			return markRest, fmt.Sprintf("已退出（%d）", tk.meta.Terminal.ExitCode)
		}
		return markRest, "已退出"
	case ts.term == nil:
		return markRest, "未启动"
	case v.waiting(tk):
		st := v.waitingStatus(tk)
		return st.mark, st.word
	case tk.session.Running():
		return markRun, wordRunning
	}
	return markDone, "空闲"
}

// terminalTaskView is a terminal session's page: its title bar with the
// view switch, and the conversation or the terminal under it, beside the
// side panel of files and changes.
func (s *Shell) terminalTaskView(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	t := c.Theme()
	ts := tk.term
	meta := tk.meta.Terminal
	view := termView(tk)
	m, word := s.termStatus(v, tk)
	titleBar(c, pal, func() {
		if meta.Program != termsess.Shell {
			agentMark(c, meta.Program, 20)
		} else {
			ui.Icon(c, icTerminal).Size(16, 16).TextColor(t.TextMuted)
		}
		ui.Text(c, taskTitle(tk)).FontSize(17).Bold().Font(pal.display).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		statusTag(c, pal, m, word)
	}, func() {
		parts := []string{v.ws.Name, termsess.Title(meta.Program), "终端会话"}
		if !tk.meta.CreatedAt.IsZero() {
			parts = append(parts, when(tk.meta.CreatedAt)+" 开始")
		}
		dot := threadColor(c, pal)
		for i, p := range parts {
			if i > 0 {
				ui.Box(c).Size(3, 3).Radius(1.5).Background(dot).Shrink(0)
			}
			txt := ui.Text(c, p).FontSize(12).TextColor(pal.subtle).SingleLine()
			if i == 0 {
				txt.Ellipsis("…").Shrink(1).MinWidth(0)
			} else {
				txt.Shrink(0)
			}
		}
		if tk.meta.Worktree != nil {
			tag(c, pal, tk.meta.Worktree.Branch)
		}
		if n := s.prLink(v, tk); n > 0 {
			tag(c, pal, fmt.Sprintf("PR #%d", n))
		}
	}, func() {
		if termsess.Rich(meta.Program) && ts.unreadable == "" {
			// The button names the view it goes to.
			label, ic, to := "终端", icTerminal, viewTerminal
			if view == viewTerminal {
				label, ic, to = "对话", icChat, viewConversation
			}
			b := chipButton(c, pal, "view-switch", "切到"+label+"视图", false).Tooltip("切到" + label + "视图，程序不重开")
			b.Gap(6)
			b.Children(func() {
				ui.Icon(c, ic).Size(14, 14).TextColor(t.TextMuted)
				ui.Text(c, label).FontSize(12.5).FontWeight(550).SingleLine()
			})
			if b.Clicked() {
				s.setTermView(v, tk, to)
			}
		}
		if why := s.convertBlocked(v, tk); why != "-" {
			// 转成任务 (ADR 0014 决定 6): the same agent session goes on
			// as a task of the user's own executor.
			b := button(c, btnSecondary, "转成任务").Tooltip("挂断终端，由本机执行者接着这个会话做")
			if why != "" {
				b.Tooltip(why)
			}
			if b.Clicked() {
				s.convertToTask(v, tk)
			}
		}
		switch {
		case ts.term != nil:
			if button(c, btnSecondary, "结束").Clicked() {
				s.hangUp(v, tk)
			}
		case meta.Exited && !ts.launching && tk.meta.HandedTo != "":
			if to := tk.meta.HandedTo; to != "-" && button(c, btnPrimary, "去接手的会话").Clicked() {
				s.openTask(v, to)
			}
		case meta.Exited && !ts.launching && s.linkedTask(v, tk) != nil:
			// The session went on as a task: it comes back to the
			// terminal from there, the hold moving with it.
			if button(c, btnPrimary, "在终端里打开").Clicked() {
				s.openInTerminal(v, s.linkedTask(v, tk))
			}
		case meta.Exited && !ts.launching:
			if button(c, btnPrimary, "继续").Clicked() {
				s.launchTerminal(v, tk, meta.Program != termsess.Shell && meta.AgentSession != "", false, "")
			}
		}
		s.homePanelToggle(c, pal, v)
		more := iconButton(c, pal, icMore, "更多", false)
		more.PopoverMenuButton(func(mn *ui.Menu) {
			if tk.meta.Worktree != nil && mn.Item("查看改动").Chosen() {
				s.openTaskDiff(v.ws.ID, tk.meta.ID)
			}
			s.switchMenu(mn, v, tk)
			if mn.Item("从列表移除").Disabled(ts.term != nil).Chosen() {
				s.removeTask(v, tk)
			}
		})
	})
	ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
			switch {
			case ts.missing:
				s.installCard(c, pal, v, tk)
			case view == viewTerminal:
				s.terminalPane(c, pal, v, tk)
			default:
				s.termConversation(c, pal, v, tk)
			}
		})
		if s.homePanelShown(v) {
			s.terminalPanel(c, pal, v, tk)
		}
	})
}

// terminalPane is the terminal view: the TUI filling the page, or after
// the program ended its scrollback, with a way to go on.
func (s *Shell) terminalPane(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	ts := tk.term
	if ts.unreadable != "" || ts.err != "" {
		ui.Column(c).Padding(10, 16, 0).Gap(6).Children(func() {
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
			ts.hist = historyTerminal(s.App.TerminalDir(tk.meta.ID), ts.exitHistory, vterm.Font{Family: s.settings.Appearance.CodeFont})
		}
		term = ts.hist
	}
	if term == nil {
		ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			msg := "终端已退出。点「继续」重新打开。"
			if ts.launching {
				msg = "正在打开终端…"
			}
			ui.Text(c, msg).TextColor(c.Theme().TextMuted)
		})
		return
	}
	ui.Column(c).Key("term:"+tk.meta.ID).Grow(1).MinHeight(0).Padding(6, 8).Children(func() {
		el := vterm.View(c, term).Fill()
		if ts.term != nil {
			el.AutoFocus()
		}
	})
	if ts.term == nil {
		ui.Text(c, "程序已退出，上面是它最后的终端内容。").FontSize(12).TextColor(pal.subtle).Padding(4, 16, 10)
	}
}

// noteBar is a one-line notice over the conversation, with a button.
func noteBar(c *ui.Context, pal *palette, ic *ui.SVG, text, action string, click func()) {
	t := c.Theme()
	ui.Row(c).Key("note:"+text).Padding(9, 12).Gap(10).AlignItems(ui.Center).Radius(radL).Background(pal.waiting.Alpha(0.1)).Border(1, pal.waiting.Alpha(0.35)).Children(func() {
		ui.Icon(c, ic).Size(15, 15).TextColor(pal.waiting.Mix(t.Text, 0.25)).Shrink(0)
		ui.Text(c, text).FontSize(13).LineHeight(1.45).Grow(1).MinWidth(0)
		if action != "" && button(c, btnPrimary, action).Clicked() && click != nil {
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
	if tk.scroll.Y >= tk.scroll.MaxY-1 {
		tk.scroll.Y = math.MaxFloat32
	}
	scrollFading(c, pal, &tk.scroll, func() {
		ui.Column(c).Padding(28, 32, 36).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Width(720).MaxWidthPercent(100).Gap(18).Children(func() {
				if len(tk.session.Entries) == 0 {
					msg := fmt.Sprintf("这是你自己的 %s，在「%s」里运行。在下面输入，就像在终端里打字一样。", termsess.Title(meta.Program), v.ws.Name)
					switch {
					case ts.launching:
						msg = "正在打开 " + termsess.Title(meta.Program) + "…"
					case ts.term == nil && meta.Exited:
						msg = "这个会话没有可显示的对话记录。"
					}
					ui.Text(c, msg).TextColor(t.TextMuted).LineHeight(1.5)
				}
				s.entries(c, pal, v, tk, as, changesIn(tk.session.Entries))
				if tk.session.Running() && !s.termAsking(v, tk) && ts.term != nil {
					s.replyingLine(c, pal, tk)
				}
				if ts.err != "" {
					errorNote(c, ts.err)
				}
			})
		})
	})
	ui.Column(c).Padding(0, 32, 18).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Width(720).MaxWidthPercent(100).Gap(10).Children(func() {
			if ts.needsTerminal {
				why := "需要在终端里操作"
				if ts.why != "" {
					why += "：" + clip(ts.why, 200)
				}
				noteBar(c, pal, icTerminal, why, "去终端", func() { s.setTermView(v, tk, viewTerminal) })
			}
			for _, a := range as {
				s.approvalCard(c, pal, v, a)
			}
			for _, q := range qs {
				s.questionCard(c, pal, v, q)
			}
			s.handedNotes(c, pal, v, tk)
			linked := s.linkedTask(v, tk)
			switch {
			case tk.meta.HandedTo != "":
			case ts.term == nil && meta.Exited && linked != nil:
				noteBar(c, pal, icAlert, fmt.Sprintf("这个会话已转成任务「%s」，由本机执行者接着做。要回到终端，点「在终端里打开」。", taskTitle(linked)), "打开任务", func() {
					s.openTask(v, linked.meta.ID)
				})
			case ts.term == nil && meta.Exited:
				noteBar(c, pal, icAlert, "程序已退出。「继续」会用 resume 接着这个会话往下。", "继续", func() {
					s.launchTerminal(v, tk, meta.AgentSession != "", false, "")
				})
			case linked != nil && linked.meta.HeldBy == tk.meta.ID:
				noteBar(c, pal, icTerminal, fmt.Sprintf("你在终端里接手了任务「%s」：期间它不接收别的输入。结束或「转成任务」后交还给它。", taskTitle(linked)), "", nil)
			}
			s.slashMenu(c, pal, &tk.input, func() ([]termsess.Command, string) {
				if ts.cmdLoading {
					return s.termCommands(tk), "正在读取命令…"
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
			placeholder := "发给 " + termsess.Title(meta.Program) + "…"
			switch {
			case ts.needsTerminal:
				placeholder = "程序在终端里等你操作，处理完再发"
			case ts.term != nil && !ts.sessionStarted:
				placeholder = termsess.Title(meta.Program) + " 正在启动，准备好就能发"
			}
			messageBoxState(c, pal, &tk.input, placeholder, 1, false, func(text string) {
				s.terminalSend(v, tk, text)
			}, onStop, func() {
				if iconButton(c, pal, icImage, "添加图片", false).Size(26, 26).Clicked() {
					s.pickImages(tk)
				}
				ui.Text(c, "这是你自己的 "+termsess.Title(meta.Program)+"，用你的账号和设置运行；模型流量不经 Alcove。输入 / 看命令。").FontSize(11).TextColor(pal.subtle).SingleLine().Shrink(1).MinWidth(0)
			}, paused)
		})
	})
}

// replyingLine says the agent is at work; opened, it shows the terminal's
// last lines as they are, unparsed (ADR 0014 决定 3).
func (s *Shell) replyingLine(c *ui.Context, pal *palette, tk *taskView) {
	t := c.Theme()
	key := "replying"
	open := tk.open[key]
	r := ui.Row(c).Key(key).Gap(8).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().Label("正在回复")
	r.Children(func() {
		ui.Spinner(c).Size(12, 12).TextColor(pal.running)
		ui.Text(c, "正在回复…").FontSize(13).TextColor(t.TextMuted)
		ui.Text(c, map[bool]string{false: "看终端最后几行", true: "收起"}[open]).FontSize(12).TextColor(pal.subtle)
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
			ui.Column(c).Padding(18, 20).Gap(12).Children(func() {
				ui.Text(c, "没有找到 "+termsess.Title(program)).FontSize(16).Bold()
				ui.Text(c, fmt.Sprintf("在你的登录 shell 的 PATH 里没有找到 `%s` 命令。装好以后，Alcove 用的就是你在系统终端里用的那一个。", program)).FontSize(13).LineHeight(1.5).TextColor(t.TextMuted)
				if cmd != "" {
					ui.Text(c, "官方安装命令：").FontSize(12).FontWeight(600).TextColor(pal.subtle)
					codeBox(c, pal, cmd, true)
				}
				if program == termsess.Codex {
					ui.Text(c, "也可以在「设置 › 运行时」里装 Codex 运行时插件，它会下载 Codex。").FontSize(12.5).TextColor(t.TextMuted)
				}
				ui.Row(c).Gap(8).Children(func() {
					if cmd != "" && button(c, btnSecondary, "在终端里运行安装命令").Clicked() {
						s.runInstall(v, tk, cmd)
					}
					if program == termsess.Codex && button(c, btnSecondary, "打开运行时设置").Clicked() {
						s.page, s.prefs.tab = PageSettings, tabRuntimes
					}
					if button(c, btnSecondary, "重新检测").Clicked() && !ts.launching {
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
	term, err := vterm.New(vterm.Options{Command: argv, Dir: v.ws.Dir,
		OnExit: func(code int) {
			s.post(func() {
				s.withLocalState(func() {
					ts.installing = false
					if code == 0 {
						ts.hist = nil
						s.launchTerminal(v, tk, false, false, "")
					} else {
						ts.err = fmt.Sprintf("安装命令没有成功（退出码 %d），可以在终端视图里看输出。", code)
					}
				})
			})
		}})
	if err != nil {
		ts.err = "无法打开终端：" + describe(err)
		return
	}
	ts.missing, ts.installing, ts.hist = false, true, term
	tk.meta.Terminal.View = viewTerminal
}

// terminalPanel is the side panel: the session folder's files, and what
// git says changed in it.
func (s *Shell) terminalPanel(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	t := c.Theme()
	ts := tk.term
	dir := ts.dir
	if dir == "" {
		dir = terminalDir(v, tk)
		ts.dir = dir
	}
	s.refreshChanges(tk)
	ui.Column(c).Key("term-panel").Width(homePanelW).Shrink(0).BorderWidth(0, 0, 0, 1).BorderColor(pal.hairline).Children(func() {
		s.prCard(c, pal, v, tk)
		cardHead(c, pal, icPencil, fmt.Sprintf("改动（%d）", len(ts.changes)), func() {
			// The whole diff, where lines take comments for the TUI (ADR 0018).
			if (tk.meta.Worktree != nil || len(ts.changes) > 0) && iconButton(c, pal, icOpen, "查看改动并评论", false).Size(26, 26).Clicked() {
				s.openTerminalDiff(v, tk)
			}
		})
		ui.Column(c).MaxHeight(260).Children(func() {
			ui.Scroll(c).Children(func() {
				ui.Column(c).Padding(6).Children(func() {
					if len(ts.changes) == 0 {
						ui.Text(c, "没有未提交的改动").FontSize(12).TextColor(pal.subtle).Padding(4, 8)
					}
					for _, ch := range ts.changes {
						r := ui.Row(c).Key("chg:"+ch.path).Height(28).Gap(8).Padding(0, 8).AlignItems(ui.Center).Radius(7).Cursor(ui.CursorPointer).Focusable().Label(ch.path).Transition(fade)
						if r.Hovered() {
							r.Background(pal.hover)
						}
						r.Children(func() {
							mark, color := "改", t.Accent
							if ch.code == "??" || ch.code == "A" {
								mark, color = "新", pal.done
							} else if ch.code == "D" {
								mark, color = "删", t.Danger
							}
							markTag(c, pal, color, mark)
							ui.Text(c, ch.path).FontSize(12).Font(pal.mono).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						})
						if r.Clicked() {
							if _, ok := ts.patches[ch.path]; ok {
								delete(ts.patches, ch.path)
							} else {
								s.loadPatch(tk, ch.path)
							}
						}
						if p, ok := ts.patches[ch.path]; ok && p != "…" {
							ui.Column(c).Key("patch:"+ch.path).Padding(2, 4, 6).Children(func() {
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
		cardHead(c, pal, icFolder, "文件", func() {
			if iconButton(c, pal, icReload, "刷新文件", false).Size(26, 26).Clicked() {
				s.panels.dirs = nil
				ts.changesAt = ts.changesAt.Add(-1e10)
			}
		})
		ui.Scroll(c).Grow(1).Children(func() {
			ui.Column(c).Padding(6).Children(func() { s.dirRows(c, pal, v.ws.ID, dir, 0) })
		})
	})
}

// terminalApprovalCard is a terminal session's permission request: what
// the tool wants, allow or deny, or answer in the terminal.
func (s *Shell) terminalApprovalCard(c *ui.Context, pal *palette, v *wsView, a *approval) {
	t := c.Theme()
	ta := a.term
	ink := pal.waiting
	args := string(ta.input)
	var m map[string]any
	json.Unmarshal(ta.input, &m)
	str := func(k string) string { x, _ := m[k].(string); return x }
	cmd, oldStr, newStr, content, plan := str("command"), str("old_string"), str("new_string"), str("content"), str("plan")
	rawArgs := ""
	if cmd == "" && oldStr == "" && newStr == "" && content == "" && plan == "" && args != "" && args != "null" && args != "{}" {
		rawArgs = prettyArgs(args)
	}
	collapsible := approvalCollapsible(a.req.Reason, cmd, oldStr, newStr, content, plan, rawArgs)
	compact := collapsible && !a.expanded
	slip(c, pal, "ask:"+a.req.RequestID).Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			slipMark(c, ink.Alpha(0.16), func() { ui.Icon(c, stepIcon(ta.tool)).Size(13, 13).TextColor(ink.Mix(t.Text, 0.25)) })
			ui.Text(c, "需要你确认").FontSize(13.5).Bold().Shrink(0)
			ui.Text(c, toolVerb(ta.tool)).FontSize(13).TextColor(t.TextMuted).SingleLine().Shrink(1).MinWidth(0)
			ui.Spacer(c)
			ui.Text(c, termsess.Title(ta.tk.meta.Terminal.Program)+" 在终端里请求").FontSize(12).TextColor(pal.subtle).SingleLine().Shrink(0)
			if collapsible {
				label := "展开详情"
				if a.expanded {
					label = "收起"
				}
				if smallButton(c, btnGhost, label).Key("toggle").Shrink(0).Clicked() {
					a.expanded = !a.expanded
				}
			}
		})
		body := func() {
			if a.req.Reason != "" {
				txt := ui.Text(c, a.req.Reason).FontSize(13.5).LineHeight(1.5).Selectable()
				if compact {
					txt.MaxLines(2).Ellipsis("…")
				}
			}
			switch {
			case cmd != "" && compact:
				terminalPreview(c, pal, clip(cmd, 2000))
			case cmd != "":
				terminal(c, pal, clip(cmd, 2000), "")
			case oldStr != "" || newStr != "":
				s.pathLine(c, pal, v, ta.tk.term.dir, str("file_path"))
				// A compact slip shows the start of the change; 展开详情
				// shows it whole.
				fold := 3
				if !compact {
					fold = diffFold
				}
				s.drawDiff(c, pal, diffDraw{
					lines: linediff.Lines(oldStr, newStr), key: "ask:" + a.req.RequestID,
					open: ta.tk.open, context: diffCtx, fold: fold,
				})
			case content != "":
				s.pathLine(c, pal, v, ta.tk.term.dir, str("file_path"))
				if compact {
					codeBoxPreview(c, pal, headLines(content, 30), true)
				} else {
					codeBox(c, pal, headLines(content, 30), true)
				}
			case plan != "" && compact:
				codeBoxPreview(c, pal, clip(plan, 4000), false)
			case plan != "":
				codeBox(c, pal, clip(plan, 4000), false)
			case rawArgs != "" && compact:
				codeBoxPreview(c, pal, clip(rawArgs, 2000), true)
			case rawArgs != "":
				codeBox(c, pal, clip(rawArgs, 2000), true)
			}
		}
		if collapsible && a.expanded {
			approvalScrollBody(c, body)
		} else {
			body()
		}
		ui.Row(c).Gap(8).Padding(2, 0, 0).AlignItems(ui.Center).Children(func() {
			if button(c, btnPrimary, "允许").Tooltip(s.keyTip(a, "允许")).Clicked() {
				answer(a, alrt.AllowedOnce)
			}
			if button(c, btnSecondary, "拒绝").Clicked() {
				answer(a, alrt.Rejected)
			}
			ui.Spacer(c)
			s.slipKeyHint(c, pal, a, "允许")
			if button(c, btnSecondary, "在终端里回答").Clicked() {
				answer(a, answerInTerminal)
			}
		})
	})
}

// newSessionMenu is the 「新会话 ▸」 submenu of a workspace (ADR 0014
// 「入口」): Claude Code, Codex or a terminal, in a new worktree if ticked.
func (s *Shell) newSessionMenu(m *ui.Menu, v *wsView) {
	m.Submenu("新会话", func(sm *ui.Menu) {
		programs := []string{}
		for _, a := range s.sessionAgents() {
			programs = append(programs, a.ID)
		}
		for _, p := range append(programs, termsess.Shell) {
			if sm.Item(termsess.Title(p)).Chosen() {
				s.newTerminal(v, p, v.draftWorktree && v.wtReason == "", "")
				v.draftWorktree = false
			}
		}
		if v.ws.OwnerName() == workspace.Personal {
			sm.Separator()
			if !v.wtChecked {
				v.wtChecked = true
				if _, err := s.App.WorktreeAvailable(v.ws.ID); err != nil {
					v.wtReason = err.Error()
				}
			}
			if sm.Item("新建独立副本").Checked(v.draftWorktree && v.wtReason == "").Disabled(v.wtReason != "").Chosen() {
				v.draftWorktree = !v.draftWorktree
			}
		}
	})
}

// workspacePlus is the 「+」 on a workspace's row in the sidebar.
func (s *Shell) workspacePlus(c *ui.Context, pal *palette, v *wsView) {
	b := smallIconButton(c, pal, icPlus, "新建")
	b.PopoverMenuButton(func(m *ui.Menu) {
		if m.Item("新任务").Chosen() {
			s.newTask(v.ws.ID)
		}
		// Terminal sessions start on this device, or on this computer's
		// resident host the window shows; another device's workspace gets
		// none from here.
		if !s.isRemote() || s.showsHost() {
			s.newSessionMenu(m, v)
		}
	})
}
