package shell

import (
	"fmt"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// The keyboard: the window's shortcuts, the command palette (⌘K) that
// reaches every page, workspace and task by typing, ⌘↵ on the slip the
// page waits on, and the undo notice that stands in for asking first.

// keyHint is a shortcut as the platform writes it: ⌘N on the Mac,
// Ctrl+N elsewhere; shift adds ⇧ (Shift+).
func keyHint(key string, shift bool) string {
	if runtime.GOOS == "darwin" {
		if shift {
			return "⇧⌘" + key
		}
		return "⌘" + key
	}
	if shift {
		return "Ctrl+Shift+" + key
	}
	return "Ctrl+" + key
}

// withKey is a control's label with its shortcut, for its tooltip.
func withKey(label, key string) string {
	return fmt.Sprintf(tx("%s（%s）"), label, keyHint(key, false))
}

// newTaskHere opens the new-task page of the workspace new tasks go to,
// as the sidebar's 新任务 does.
func (s *Shell) newTaskHere() {
	if w := s.sidebarTarget(); w != nil {
		s.newTask(w.ID)
	}
}

// pageView is the workspace whose page shows, else the one new tasks go to.
func (s *Shell) pageView() *wsView {
	if id, ok := strings.CutPrefix(s.page, pageWS); ok {
		if v := s.view(id); v != nil {
			return v
		}
	}
	return s.view(s.curWS)
}

// stepTask follows the expanded 按状态 groups or the current project's time order.
func (s *Shell) stepTask(d int) {
	var list []sidebarSession
	if s.settings.SidebarGTD {
		for _, row := range s.statusSessions() {
			if !s.statusCollapsed(row.group()) {
				list = append(list, row)
			}
		}
	} else if w := s.sidebarTarget(); w != nil {
		v := s.view(w.ID)
		list = s.projectSessions(v)
	}
	i := -1
	for k, row := range list {
		if s.page == pageWS+row.v.ws.ID && row.current() {
			i = k
			break
		}
	}
	j := i + d
	switch {
	case i < 0 && d < 0:
		j = len(list) - 1
	case i < 0:
		j = 0
	}
	if j < 0 || j >= len(list) {
		return
	}
	s.openTask(list[j].v, list[j].tk.meta.ID)
}

// firstSlip is the slip ⌘↵ answers on the page shown: the first approval
// (else question) of the task or new-task page shown, or of 等你处理, in
// the order the page lists them. nil when there is none.
func (s *Shell) firstSlip() any {
	if s.diff != nil || s.gitReview != nil && !s.isRemote() || s.gitHistory != nil {
		return nil // the diff overlay, the conflict page or the git history covers the page and its slips
	}
	switch {
	case strings.HasPrefix(s.page, pageWS):
		v := s.view(strings.TrimPrefix(s.page, pageWS))
		if v == nil {
			return nil
		}
		tk := v.tasks[v.current]
		if !v.desk.taskVisible() {
			return nil
		}
		if tk.isTerminal() && (tk.term == nil || tk.term.missing || termView(tk) == viewTerminal && !v.desk.terminalVisible(tk.meta.ID)) {
			return nil // the terminal (or install card) shows, not its slips
		}
		as, qs := v.pending(tk)
		if len(as) > 0 {
			return as[0]
		}
		if len(qs) > 0 {
			return qs[0]
		}
		if tk != nil && s.planPending(v, tk) {
			return planSlip{v, tk}
		}
	case s.page == PageWaiting:
		// The slip of the entry the page shows, else the first it lists.
		return s.inboxSlip()
	case s.page == PageTasks:
		// The first card the preview shows for the chosen task: the same
		// card the task shows, answered by the same key.
		if r, ok := s.selectedTaskRow(s.filterTaskRows(s.boardRows())); ok && r.v != nil && r.tk != nil {
			as, qs := r.v.pending(r.tk)
			if len(as) > 0 {
				return as[0]
			}
			if len(qs) > 0 {
				return qs[0]
			}
		}
	}
	return nil
}

// answerTarget allows the slip ⌘↵ is on once, or submits its answers.
func (s *Shell) answerTarget() {
	switch x := s.slipTarget.(type) {
	case *approval:
		// The line the conversation keeps of the choice, as its buttons do.
		s.chooseApproval(x, "允许")
		answer(x, alrt.AllowedOnce)
	case *question:
		if !answersReady(x) {
			return
		}
		submitAnswers(x)
	case planSlip:
		s.confirmPlan(x.v, x.tk)
	}
	s.slipTarget = nil
}

// chooseApproval records the answer given on an approval away from its
// buttons (⌘↵, the terminal's card), found by its session.
func (s *Shell) chooseApproval(a *approval, choice string) {
	v, tk := s.taskForSession(a.req.SessionID)
	if tk == nil {
		return
	}
	var cmd, what string
	switch {
	case a.term != nil:
		// A terminal's request names no call of the session: what it runs is
		// in the hook that asked.
		args := string(a.term.input)
		if c := firstString(args, "command", "cmd"); c != "" {
			cmd = c
		} else {
			what = toolSummary(args)
		}
	default:
		// The call by the id the runtime gave it, never by an entry's key.
		if call := tk.session.Call(a.req.CallID); call != nil {
			if c := firstString(call.Args, "command", "cmd"); c != "" {
				cmd = c
			} else {
				what = toolSummary(call.Args)
			}
		}
	}
	s.decide(v, tk, a, choice, cmd, what)
}

// taskForSession finds the workspace's task for a session id: its own, or the
// task whose subagent it is, as a slip's buttons find it.
func (s *Shell) taskForSession(sid string) (*wsView, *taskView) {
	for _, v := range s.views {
		if tk, _, ok := v.owner(sid); ok {
			return v, tk
		}
	}
	return nil, nil
}

// keyTip is a slip button's tooltip: its label, with ⌘↵ on the slip the
// key answers.
func (s *Shell) keyTip(slip any, label string) string {
	if slip == s.slipTarget {
		return s.shortcutTip(label, "answer")
	}
	return label
}

// command is one line of the palette.
type command struct {
	source string
	key    string
	alias  string // searchable names or task ID not printed in the row
	icon   *ui.SVG
	title  string
	sub    string // where it is, or what it waits on
	hint   string // its shortcut
	mark   *mark  // a task's state, in place of the icon
	run    func()
}

// paletteState is the command palette's.
type paletteState struct {
	lookup *paletteLookup
	cache  *paletteCache
	open   bool
	query  string
	sel    int
	chosen string // preserve the keyboard selection as async results arrive
	// reveal asks the chosen line to scroll into view, in the frame the
	// arrows moved it and not after, so the wheel can still scroll away.
	reveal bool
}

func (s *Shell) openPalette() {
	s.palette.stopSearch()
	s.palette = paletteState{open: true, cache: newPaletteCache()}
}

// commands are what the palette offers: the pages and actions, then the
// workspaces, then the tasks, those waiting on the user first.
func (s *Shell) commands() []command {
	var out []command
	add := func(cmd command) {
		if d, ok := shortcutByID(cmd.key); ok {
			if cmd.title == "" {
				cmd.title = tx(d.title)
			}
			cmd.hint = s.shortcutHint(cmd.key)
			cmd.run = func() { d.run(s) }
		}
		out = append(out, cmd)
	}
	if w := s.sidebarTarget(); w != nil {
		name := s.wsName(*w)
		add(command{key: "new", icon: icCompose, title: tx("新任务"), sub: tx("在「") + name + tx("」里")})
	}
	if s.scratchID != "" && s.curWS != s.scratchID {
		id := s.scratchID
		add(command{key: "new-scratch", icon: icCompose, title: tx("新任务"), sub: tx("在默认文件夹里"), run: func() { s.newTask(id) }})
	}
	waiting := ""
	if n := s.waitingSummary("").n; n > 0 {
		waiting = txn("%d 件事", n)
	}
	add(command{key: "tasks", icon: icBoard, title: tx("看板 · 任务"), sub: tx("所有工作区的任务")})
	add(command{key: "waiting", icon: icInbox, title: tx("看板 · 待处理"), alias: tx("等你处理"), sub: waiting})
	add(command{key: "automations", icon: icClock, title: tx("自动化"), run: s.openAutomationsPage})
	add(command{key: "artifacts", icon: icArtifact, title: tx("成果"), sub: tx("查看 HTML、Markdown 和图表"), run: s.openArtifacts})
	add(command{key: "issues", icon: icIssue, title: "Issue", sub: tx("多平台 Issue 与 GitHub Projects 看板"), run: s.openIssuesPage})
	if v := s.historyHome(); v != nil {
		add(command{key: "history", icon: icHistory, title: tx("历史"), sub: tx("以前的会话记录"), alias: "history", run: func() { s.openHistory(v) }})
	}
	if s.cloisterMember.joined() {
		add(command{key: "cloister", icon: icOrgBoard, title: tx("连廊"), sub: tx("在 Alcove 内打开连廊项目看板"), run: s.openCloisterPage})
	}
	add(command{key: "settings", icon: icGear, title: tx("设置")})
	add(command{key: "settings-model", icon: icGear, title: tx("设置 › 模型服务"), sub: tx("模型凭据和默认模型"), run: func() { s.jumpSetting(tabModel, "", "") }})
	add(command{key: "settings-agents", icon: icGear, title: tx("设置 › 执行者"), sub: tx("检测、安装与卸载本机的执行者"), run: func() { s.jumpSetting(tabAgents, "", "") }})
	add(command{key: "settings-notifications", icon: icBell, title: tx("设置 › 通知"), sub: tx("系统通知、提示音与 Dock 角标"), run: func() { s.page, s.prefs.tab = PageSettings, tabNotifications }})
	add(command{key: "settings-plugins", icon: icPuzzle, title: tx("插件"), sub: tx("已安装插件、插件市场与本地安装"), run: s.openPlugins})
	s.voiceCommands(add)
	add(command{key: "skills", icon: icSparkle, title: tx("技能"), sub: tx("技能列表与文件"), run: s.openSkills})
	add(command{key: "mcp", icon: icPuzzle, title: tx("MCP"), sub: tx("插件声明的和自加的 MCP 服务"), run: s.openMCP})
	if s.App != nil && !s.isRemote() {
		add(command{key: "import-bot", icon: icPlus, title: tx("从外部 Agent 配置导入 bot…"), sub: tx("OpenClaw、Hermes、Claude Code、SOUL.md 等"), run: s.openBotImport})
	}
	add(command{key: "add-ws", icon: icFolder, title: tx("添加工作区…"), run: s.createWorkspace})
	s.appendGuidanceCommands(add)
	if v := s.pageView(); v != nil && s.page == pageWS+v.ws.ID {
		s.deskCommands(v, add)
		if !s.isRemote() {
			add(command{key: "source-control", icon: icBranch, title: tx("源代码管理"), alias: tx("Git 分支 提交 暂存"), run: func() { s.openKind(v, v.tasks[v.current], tabSource) }})
			if s.emulatorHere() {
				add(command{key: "emulator", icon: icDevice, title: tx("模拟器"), alias: "iOS Android emulator simulator", run: func() {
					s.sideOf(v).treeOn = false
					s.sideOpen(v, sideTab{kind: tabEmulator, id: string(tabEmulator)})
				}})
			}
		}
		add(command{key: "ports", icon: icPlug, title: tx("端口"), alias: "port ports 端口面板 监听端口", sub: tx("本机正在监听的端口与占用进程"), run: func() { s.openKind(v, v.tasks[v.current], tabPorts) }})
		if !s.isRemote() && taskDir(v, v.tasks[v.current]) != "" {
			add(command{key: "git-history", alias: tx("git history graph log 提交历史"), icon: icBranch, title: tx("Git 历史"), sub: tx("提交历史图、diff、检出与分支操作"), hint: keyHint("G", true), run: s.openGitHistoryForCurrent})
		}
		label := tx("收起右栏")
		if !s.sideShown(v) {
			label = tx("显示右栏")
		}
		add(command{key: "side", icon: icPanel, title: label, run: func() {
			if st := s.sideOf(v); st != nil {
				was := s.browsing(v)
				if s.sideShown(v) {
					st.hide()
				} else {
					s.sideAsk(v)
				}
				s.sideChanged(v, was)
			}
		}})
	}
	for _, cmd := range s.fileCommands() {
		add(cmd)
	}
	if v := s.updateReady(); v != "" {
		add(command{key: "relaunch-update", icon: icReload, title: tx("重启更新到 ") + v, sub: tx("新版本已下载好"), run: s.Updater.Relaunch})
	}
	if s.pendingUndo != nil {
		add(command{key: "undo", icon: icBack, title: tx("撤销：") + s.pendingUndo.text})
	}
	for _, w := range s.projects() {
		id := w.ID
		add(command{source: "workspace", key: "ws:" + id, icon: s.wsIcon(w), title: s.wsName(w), sub: s.wsNoun(w) + " · " + shortDir(w.Dir), run: func() { s.newTask(id) }})
	}
	var waitingTasks, rest []command
	for _, w := range s.workspaces {
		v := s.views[w.ID]
		if v == nil {
			continue
		}
		where := w.Name
		if w.ID == s.scratchID {
			where = tx(scratchName)
		}
		for _, tk := range ordered(v) {
			v, id := v, tk.meta.ID
			cmd := command{source: "task", key: "task:" + w.ID + id, title: taskTitle(tk), alias: id, run: func() { s.openTask(v, id) }}
			m, word := markRest, when(tk.meta.UpdatedAt)
			if st, ok := s.statusOf(v, tk); ok && (st.mark == markWait || st.mark == markRun || st.mark == markFail) {
				m, word = st.mark, tx(st.word)
			}
			cmd.mark, cmd.sub = &m, where+" · "+word
			if m == markWait {
				waitingTasks = append(waitingTasks, cmd)
			} else {
				rest = append(rest, cmd)
			}
		}
	}
	out = s.addExtensionCommands(out)
	out = append(waitingTasks, out...)
	out = append(out, rest...)
	for _, action := range s.paletteActions() {
		add(action)
	}
	return append(out, s.paletteDestinations()...)
}

// The board and the command palette both accept words in any order.
func matchesWords(words []string, text string) bool {
	text = strings.ToLower(text)
	for _, word := range words {
		if !strings.Contains(text, word) {
			return false
		}
	}
	return true
}

// paletteView is the command palette over the window: a line to type in
// and what matches it; ↑↓ choose, ↵ runs, Esc closes.
func (s *Shell) paletteView(c *ui.Context, pal *palette) {
	s.shortcutDialog(c, pal)
	if !s.palette.open {
		return
	}
	t := c.Theme()
	var list []command
	var run func()
	ui.DialogBase(c, &s.palette.open, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.18)).Justify(ui.Start).Padding(96, 0, 0)
		floatSurface(c, pal, panel.Width(600).MaxWidthPercent(90)).Clip().Label(tx("指令"))
		ui.Row(c).Height(52).Padding(0, 16).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			ui.Icon(c, icSearch).Size(16, 16).TextColor(t.TextMuted)
			// The dialog gives its first field the keyboard by itself. Taken
			// with AutoFocus, the field is what the dialog notes as having had
			// it before, and closing gives it back to nothing.
			in := bareField(c, &s.palette.query, 15).Placeholder(tx("搜索任务、对话正文、工作区或命令…")).Label(tx("搜索指令")).Grow(1)
			list = matchCommands(append(s.commands(), s.lookupPalette()...), s.palette.query)
			if scope, _ := paletteScope(s.palette.query); scope == "" {
				list = s.searchCommands(list, s.palette.query)
			}
			s.palette.chooseResult(in, list)
			if lookup := s.palette.lookup; lookup != nil && lookup.pending > 0 {
				ui.Spinner(c).Size(14, 14)
			}
			if in.Submitted() && len(list) > 0 {
				run = list[s.palette.sel].run
			}
		})
		ui.Column(c).MaxHeight(380).Children(func() {
			ui.Scroll(c).Children(func() {
				ui.Column(c).Padding(4).Gap(1).Children(func() {
					if len(list) == 0 {
						msg := tx("没有匹配结果")
						if lookup := s.palette.lookup; lookup != nil {
							if lookup.pending > 0 {
								msg = tx("正在搜索…")
							} else if lookup.notice != "" {
								msg = lookup.notice
							}
						}
						if len(s.palette.query) > 2048 {
							msg = tx("搜索内容过长，请缩短关键词")
						}
						ui.Text(c, msg).FontSize(13).TextColor(t.TextMuted).Padding(12, 8)
					}
					for i, cmd := range list {
						sel := i == s.palette.sel
						if paletteRow(c, pal, cmd, sel, sel && s.palette.reveal) {
							run = cmd.run
						}
					}
					if lookup := s.palette.lookup; lookup != nil && lookup.notice != "" && len(list) > 0 {
						ui.Text(c, lookup.notice).FontSize(11.5).TextColor(t.TextMuted).Padding(8, 12)
					}
					s.palette.reveal = false
				})
			})
		})
		ui.Row(c).Height(32).Padding(0, 12).Gap(12).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
			for _, h := range []string{tx("> 命令"), tx("@ Bot"), tx("↑↓ 选择"), tx("↵ 打开"), tx("Esc 关闭")} {
				ui.Text(c, h).FontSize(11).TextColor(pal.subtle)
			}
			ui.Spacer(c)
			if hint := s.shortcutHint("palette"); hint != "" {
				ui.Text(c, tx("随时按 ")+hint+tx(" 打开")).FontSize(11).TextColor(pal.subtle)
			}
		})
	})
	if run != nil || !s.palette.open {
		s.palette.stopSearch()
		s.palette = paletteState{}
		if run != nil {
			run()
		}
	}
}

// paletteRow is one command of the palette, scrolled into view when reveal;
// it reports a click.
func paletteRow(c *ui.Context, pal *palette, cmd command, sel, reveal bool) bool {
	t := c.Theme()
	r := ui.Row(c).Key(cmd.key).Height(38).Padding(0, 8).Gap(8).AlignItems(ui.Center).Radius(8).Cursor(ui.CursorPointer).Label(cmd.title).Transition(fade)
	if reveal {
		r.ScrollIntoView()
	}
	switch {
	case sel:
		r.Background(pal.selected)
	case r.Hovered():
		r.Background(pal.hover)
	}
	r.Children(func() {
		ui.Row(c).Width(16).Justify(ui.Center).Shrink(0).Children(func() {
			if cmd.mark != nil {
				stateMark(c, pal, *cmd.mark)
			} else {
				ui.Icon(c, cmd.icon).Size(15, 15).TextColor(t.TextMuted)
			}
		})
		ui.Text(c, cmd.title).FontSize(13.5).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		if cmd.sub != "" {
			ui.Text(c, cmd.sub).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…").Shrink(2).MinWidth(0)
		}
		ui.Spacer(c)
		if cmd.hint != "" {
			ui.Text(c, cmd.hint).FontSize(11).Font(pal.mono).TextColor(pal.subtle).Shrink(0)
		}
	})
	return r.Clicked()
}

// undoWindow is how long an undoable removal waits before it is done.
const undoWindow = 6 * time.Second

// undoState is a removal done on screen and not yet for good: undo puts
// it back, commit carries it out.
type undoState struct {
	text         string
	undo, commit func()
}

// offerUndo shows text with 撤销 for undoWindow, then commits; an earlier
// removal still waiting is committed first.
func (s *Shell) offerUndo(text string, undo, commit func()) {
	if u := s.pendingUndo; u != nil {
		s.pendingUndo = nil
		u.commit()
	}
	u := &undoState{text: text, undo: undo, commit: commit}
	s.pendingUndo = u
	time.AfterFunc(undoWindow, func() {
		s.post(func() {
			if s.pendingUndo == u {
				s.pendingUndo = nil
				u.commit()
			}
		})
	})
}

// undoNow takes back the removal waiting.
func (s *Shell) undoNow() {
	if u := s.pendingUndo; u != nil {
		s.pendingUndo = nil
		u.undo()
	}
}

// commitUndo carries out the removal waiting at once (the notice closed).
func (s *Shell) commitUndo() {
	if u := s.pendingUndo; u != nil {
		s.pendingUndo = nil
		u.commit()
	}
}

// undoToast is the notice of a removal that can still be undone, with the
// design system's look of a notice: what was done, 撤销 in the accent, and
// a close that does it for good now. It sits at the top right, under the
// title bar: the bottom right is the composer's send button.
func (s *Shell) undoToast(c *ui.Context, pal *palette) {
	u := s.pendingUndo
	if u == nil {
		return
	}
	t := c.Theme()
	floatSurface(c, pal, ui.Row(c).Key("undo").Absolute().Right(gutter+16).Top(gutter+72).Width(360).Gap(8).Padding(8, 8, 8, 12).AlignItems(ui.Center)).
		Transition(ui.ElementTransition{Enter: &ui.Motion{Opacity: 0, Y: 14}}).Children(func() {
		ui.Icon(c, icCheck).Size(15, 15).TextColor(pal.done).Shrink(0)
		ui.Text(c, u.text).FontSize(13).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		b := ui.Row(c).Height(28).Padding(0, 8).Radius(7).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().Label(tx("撤销")).Tooltip(s.shortcutTip(tx("撤销"), "undo")).Transition(fade)
		if b.Hovered() {
			b.Background(t.Accent.Alpha(0.1))
		}
		b.Children(func() { ui.Text(c, tx("撤销")).FontSize(12.5).FontWeight(600).TextColor(pal.link) })
		if b.Clicked() {
			s.undoNow()
		}
		if smallIconButton(c, pal, icClose, tx("关闭")).Clicked() {
			s.commitUndo()
		}
	})
}

// clipRunes cuts s to n characters, with … when it is cut.
func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// commandsUI is the command palette's, slips' and undo's state kept on Shell.
type commandsUI struct {
	PaletteSources PaletteSources
	keys           shortcutState
	taps           shortcutTaps
	watchTaps      func(func(tapEvent)) (stop func()) // nil without a system keyboard (UseSystemKeyboard)
	takenKeys      func([]chord) []chord
	finder         settingsFinder
	ask            *askBox // the question before something is removed or closed
	iconPreviews   map[string]*ui.Bitmap
	palette        paletteState    // the command palette (⌘K)
	slipTarget     any             // the slip ⌘↵ answers on the page shown: *approval or *question
	pendingUndo    *undoState      // a removal that can still be undone
	hiddenWS       map[string]bool // workspaces removed on screen, waiting on their undo
	hiddenTasks    map[string]bool // tasks so removed, by workspace id + "\x00" + task id
}
