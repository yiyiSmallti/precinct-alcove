package shell

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// chatPrefs are how conversations look and their box behaves in this window:
// this device's choice, whichever device the window shows.
func (s *Shell) chatPrefs() app.ChatOptions { return s.deviceSettings().Chat }

// setChat changes this device's chat settings.
func (s *Shell) setChat(change func(*app.ChatOptions)) {
	s.updateDeviceSettings(func(st *app.Settings) { change(&st.Chat) })
}

// setChatHost changes those of the device shown, whose executors they run.
func (s *Shell) setChatHost(change func(*app.ChatOptions)) {
	if !s.isRemote() {
		s.setChat(change)
		return
	}
	st := s.settings
	change(&st.Chat)
	s.saveSettings(st)
}

// chatLook is what the conversation's parts read of chatPrefs off the palette.
type chatLook struct {
	width    float32
	code     float32
	modEnter bool
	markdown bool
}

// The conversation's other columns; the standard one is colW. chatFullW is
// wider than any window, whose own width then cuts it.
const (
	chatNarrowW float32 = 640
	chatWideW   float32 = 960
	chatFullW   float32 = 8000
	codeText    float32 = 12 // commands and tool output, unless the user set a size
)

func (pal *palette) chatW() float32 {
	if pal.chat.width == 0 {
		return colW
	}
	return pal.chat.width
}

func (pal *palette) codeSize() float32 {
	if pal.chat.code == 0 {
		return codeText
	}
	return pal.chat.code
}

func (s *Shell) chatTheme(pal *palette) {
	p := s.chatPrefs()
	pal.chat = chatLook{code: float32(p.CodeSize), modEnter: p.ModEnterSends, markdown: p.MarkdownInput,
		width: map[string]float32{app.ChatNarrow: chatNarrowW, app.ChatWide: chatWideW, app.ChatFull: chatFullW}[p.Width]}
	size := float32(p.CodeSize) / pal.chatSize
	if pal.md.Theme.CodeSize == size {
		return
	}
	// Made once: what is drawn from a theme is kept by it.
	if s.sizedMD == nil || s.sizedCode != size {
		s.sizedMD, s.sizedCode = map[*markdown.Options]*markdown.Options{}, size
	}
	md := s.sizedMD[pal.md]
	if md == nil {
		th := *pal.md.Theme
		th.CodeSize = size
		// Another theme, so that the replies drawn with the last one follow.
		md = &markdown.Options{Theme: &th, Extensions: pal.md.Extensions, OnLink: pal.md.OnLink}
		s.sizedMD[pal.md] = md
	}
	pal.md = md
}

// followUpSend sends what is typed while a turn runs, into it (steer) or after it.
func (s *Shell) followUpSend(v *wsView, t *taskView, text string, steer bool) {
	// Where every message steers, two in a row keep their order: the second
	// waits while the first has not gone in yet.
	waits := t.starting && !t.session.Running() || t.pendingImmediate != ""
	if !steer || waits && s.chatPrefs().SteerFollowUps {
		s.queueMessage(v, t, text)
		return
	}
	s.sendImmediately(v, t, text)
}

// chatSeen is how far the user has read a conversation in this run.
type chatSeen struct {
	entries int
	running bool // a turn was at work when last seen
	mark    int  // the first entry that came while away; 0 for none
	jump    int  // frames until the line is scrolled to
}

// markNewRows puts a line over the first row that holds something new since
// the conversation was last on screen, and goes there if the user was at its end.
func (s *Shell) markNewRows(c *ui.Context, pal *palette, tk *taskView, rows []threadRow) []threadRow {
	es, seen := displayEntries(tk), &tk.chat.seen
	on := s.chatPrefs().MarkNew
	// Kept by the page: made again each time the conversation comes back.
	ui.Local(ui.Box(c).Key("chat-visit:"+tk.meta.ID).Absolute().Size(1, 0), "visit", func() bool {
		switch done := seen.running && !tk.session.Running(); {
		case !on || seen.entries == 0:
			seen.mark = 0
		case len(es) > seen.entries:
			seen.mark = seen.entries
		case done && len(es) == seen.entries:
			seen.mark = len(es) - 1 // the reply it was writing
		default:
			seen.mark = 0
		}
		if seen.mark > 0 && !tk.thread.away(&tk.scroll) {
			seen.jump = 3
		}
		return true
	})
	seen.entries, seen.running = len(es), tk.session.Running()
	if !on || seen.mark <= 0 || seen.mark >= len(es) {
		return rows
	}
	for _, e := range es[seen.mark:] {
		i := slices.IndexFunc(rows, func(r threadRow) bool { return r.key == "user:"+e.Key || slices.Contains(r.run, e) })
		if i < 0 {
			continue
		}
		rows = slices.Insert(rows, i, threadRow{key: "new-messages", draw: func() {
			t := c.Theme()
			ui.Row(c).Key("new-messages").Gap(8).AlignItems(ui.Center).Label(tx("新消息")).Children(func() {
				ui.Box(c).Grow(1).Height(1).Background(t.Accent.Alpha(0.4))
				ui.Text(c, tx("新消息")).FontSize(12).FontWeight(600).TextColor(t.Accent).Shrink(0)
				ui.Box(c).Grow(1).Height(1).Background(t.Accent.Alpha(0.4))
			})
		}})
		// The list takes its end as it comes back, so the line is scrolled
		// to once that is laid out.
		if seen.jump > 0 {
			if seen.jump--; seen.jump == 0 {
				tk.thread.list.ScrollIntoView(i)
			}
			c.After(time.Millisecond)
		}
		break
	}
	return rows
}

// placeRow is the folder and the branch the task works in, under its box.
func (s *Shell) placeRow(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	dir := taskDir(v, tk)
	if !s.chatPrefs().ShowPlace || dir == "" {
		return
	}
	branch := ""
	if tk.meta.Worktree != nil {
		branch = tk.meta.Worktree.Branch
	}
	if s.prLocal(tk) {
		if g := s.refreshTaskGit(tk, dir); g.branch != "" {
			branch, _, _ = strings.Cut(g.branch, "...")
		}
	}
	ui.Row(c).Key("chat-place").Gap(4).Padding(0, 4).AlignItems(ui.Center).Children(func() {
		part := func(ic *ui.SVG, text, tip string) {
			ui.Icon(c, ic).Size(12, 12).TextColor(pal.subtle).Shrink(0)
			ui.Text(c, text).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…").MinWidth(0).Tooltip(tip)
		}
		part(icFolder, filepath.Base(strings.ReplaceAll(dir, `\`, "/")), dir)
		if branch != "" {
			ui.Box(c).Width(8).Height(1).Shrink(0)
			part(icBranch, branch, branch)
		}
	})
}

// openedPRs are the pull requests a turn's commands opened.
func (s *Shell) openedPRs(c *ui.Context, pal *palette, run []*events.Entry) {
	var urls []string
	for _, e := range run {
		if e.Kind != events.Tool || !e.Done || e.IsError || !prCreate.MatchString(firstString(e.Args, "command", "cmd")) {
			continue
		}
		if url := prURL.FindString(e.Result); url != "" && !slices.Contains(urls, url) {
			urls = append(urls, url)
		}
	}
	for _, url := range urls {
		ui.Row(c).Key("opened-pr:" + url).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icBranch).Size(14, 14).TextColor(pal.subtle).Shrink(0)
			ui.Text(c, fmt.Sprintf(tx("已打开 PR #%d"), forge.NumberOf(url))).FontSize(12.5).FontWeight(600).SingleLine().Shrink(0)
			ui.Text(c, url).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…").MinWidth(0).Grow(1)
			if smallButton(c, btnGhost, tx("打开")).Clicked() {
				go openURL(url)
			}
		})
	}
}

// markdownRanges styles the Markdown in what is typed: headings and strong
// text heavier, code and the marks of lists and quotes in a color. The text
// stays as typed; very long text is left plain.
func markdownRanges(pal *palette, accent ui.Color, text string) []ui.TextRange {
	rs := []rune(text)
	if len(rs) > 20000 {
		return nil
	}
	var out []ui.TextRange
	fenced := false
	for from := 0; from < len(rs); {
		to := from
		for to < len(rs) && rs[to] != '\n' {
			to++
		}
		at := from
		for at < to && (rs[at] == ' ' || rs[at] == '\t') {
			at++
		}
		line := rs[at:to]
		switch {
		case strings.HasPrefix(string(line), "```"):
			fenced = !fenced
			out = append(out, ui.TextRange{Start: from, End: to, Color: pal.subtle})
		case fenced:
			out = append(out, ui.TextRange{Start: from, End: to, Color: accent})
		default:
			marks := 0
			for marks < len(line) && line[marks] == '#' {
				marks++
			}
			if marks >= 1 && marks <= 6 && marks < len(line) && line[marks] == ' ' {
				out = append(out, ui.TextRange{Start: at, End: to, Weight: 700}, ui.TextRange{Start: at, End: at + marks, Color: pal.subtle})
			} else if n := listMark(line); n > 0 {
				out = append(out, ui.TextRange{Start: at, End: at + n, Color: accent, Weight: 600})
			}
			out = append(out, inlineRanges(pal, accent, rs, at, to)...)
		}
		from = to + 1
	}
	return out
}

// listMark is how long the mark of a list item or a quote that opens line is.
func listMark(line []rune) int {
	n := 0
	for n < len(line) && line[n] >= '0' && line[n] <= '9' {
		n++
	}
	switch {
	case n == 0 && len(line) > 0 && strings.ContainsRune("-*+>", line[0]):
		n = 1
	case n > 0 && n < len(line) && (line[n] == '.' || line[n] == ')'):
		n++
	default:
		return 0
	}
	if n < len(line) && line[n] == ' ' {
		return n
	}
	return 0
}

func inlineRanges(pal *palette, accent ui.Color, rs []rune, from, to int) []ui.TextRange {
	var out []ui.TextRange
	closing := func(i, n int) int {
		for j := i + n; j+n <= to; j++ {
			if slices.Equal(rs[j:j+n], rs[i:i+n]) {
				return j
			}
		}
		return -1
	}
	for i := from; i < to; i++ {
		switch {
		case rs[i] == '`':
			if end := closing(i, 1); end > i+1 {
				out = append(out, ui.TextRange{Start: i, End: end + 1, Color: accent})
				i = end
			}
		case i+1 < to && (rs[i] == '*' || rs[i] == '_') && rs[i+1] == rs[i]:
			if end := closing(i, 2); end > i+2 {
				out = append(out, ui.TextRange{Start: i, End: end + 2, Weight: 700},
					ui.TextRange{Start: i, End: i + 2, Color: pal.subtle}, ui.TextRange{Start: end, End: end + 2, Color: pal.subtle})
				i = end + 1
			}
		}
	}
	return out
}

// nextPrompt is what the user may say next, for the turn it was asked after.
type nextPrompt struct{ turn, text string }

func (s *Shell) suggestionFor(tk *taskView, compact bool) string {
	if tk == nil || compact || s.isRemote() || !s.chatPrefs().SuggestPrompts || tk.session.Running() || tk.starting ||
		tk.chat.next.text == "" || tk.chat.next.turn != lastTurnKey(tk.session.Entries) {
		return ""
	}
	return tk.chat.next.text
}

// askAfterTurn asks the model service for a conversation's title and for the
// next message, where the user turned those on. Only the user's own
// conversations: what an organization's or a bot's says goes nowhere else.
func (s *Shell) askAfterTurn(v *wsView, t *taskView) {
	p := s.chatPrefs()
	if !p.ModelTitles && !p.SuggestPrompts || s.App == nil || s.App.Creds == nil || v.ws.OwnerName() != workspace.Personal || t.isTerminal() || t.botTurn || t.meta.Source != "" ||
		s.hiddenWS[v.ws.ID] || endedShort(t.session) != nil {
		return
	}
	asked, answered := "", ""
	for _, e := range t.session.Entries {
		switch e.Kind {
		case events.User:
			asked, answered = promptText(e.Text), ""
		case events.Assistant:
			answered = e.Text
		}
	}
	if asked == "" || answered == "" {
		return
	}
	ask := func(call func(context.Context, string, string) (string, error), done func(string)) {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			text, err := call(ctx, asked, answered)
			s.post(func() {
				s.prefs.chatAskErr = ""
				if err != nil {
					s.prefs.chatAskErr = describe(err)
				} else if text != "" && v.tasks[t.meta.ID] == t {
					done(text)
				}
			})
		}()
	}
	// The title is asked once, and one the user gave stays.
	if own := titleFrom(asked); p.ModelTitles && userMessages(t.session.Entries) == 1 && t.meta.Title == own {
		ask(s.App.TitleFor, func(title string) {
			if t.meta.Title == own {
				s.renameTask(v, t, title)
			}
		})
	}
	if turn := lastTurnKey(t.session.Entries); p.SuggestPrompts {
		ask(s.App.NextPrompt, func(text string) { t.chat.next = nextPrompt{turn, text} })
	}
}

func modEnterName() string {
	if ui.Cmd == ui.Super {
		return "⌘ Enter"
	}
	return "Ctrl+Enter"
}

func modShiftEnterName() string {
	if ui.Cmd == ui.Super {
		return "⌘ ⇧ Enter"
	}
	return "Ctrl+Shift+Enter"
}

// chatRow is a prefRow whose hint goes under the control, where a sentence
// has room.
func chatRow(c *ui.Context, pal *palette, title, hint string, control func()) {
	prefRow(c, pal, title, "", func() {
		ui.Column(c).Gap(4).AlignItems(ui.Start).Grow(1).MinWidth(0).Children(func() {
			control()
			if hint != "" {
				ui.Text(c, hint).FontSize(12).TextColor(c.Theme().TextMuted)
			}
		})
	})
}

// chatSettings draws the 聊天 page.
func (s *Shell) chatSettings(c *ui.Context, pal *palette) {
	p := s.chatPrefs()
	flag := func(title, hint string, on bool, set func(*app.ChatOptions, bool)) {
		chatRow(c, pal, title, hint, func() {
			if toggle(c, &on).Label(title).Changed() {
				s.setChat(func(o *app.ChatOptions) { set(o, on) })
			}
		})
	}
	link := func(title, label string, tab int, fold, target string) {
		chatRow(c, pal, title, "", func() {
			if smallButton(c, btnSecondary, label).Label(title + " " + label).Clicked() {
				s.jumpSetting(tab, fold, target)
			}
		})
	}
	service := ""
	if !s.isRemote() {
		service = app.QuickService(s.settings, s.creds)
	}
	asks := func(title, hint string, on bool, set func(*app.ChatOptions, bool)) {
		if s.isRemote() {
			return
		}
		if service == "" {
			hint = tx("当前的模型服务不支持。请在「模型服务」里添加用 API 密钥连接的服务。")
		} else {
			hint = fmt.Sprintf(hint, service)
			if on && s.prefs.chatAskErr != "" {
				hint += " " + fmt.Sprintf(tx("上次没有成功：%s"), s.prefs.chatAskErr)
			}
		}
		chatRow(c, pal, title, hint, func() {
			if toggle(c, &on).Label(title).Disabled(service == "" && !on).Changed() {
				s.setChat(func(o *app.ChatOptions) { set(o, on) })
			}
		})
	}

	settingsGroup(c, pal, tx("输入与发送"), func() {
		chatRow(c, pal, tx("发送键"), tx("选组合键时，按 Enter 换行。"), func() {
			cur := 0
			if p.ModEnterSends {
				cur = 1
			}
			if segmentPick(c, pal, "chat-send", tx("发送键"), &cur, "Enter", modEnterName()) {
				on := cur == 1
				s.setChat(func(o *app.ChatOptions) { o.ModEnterSends = on })
			}
		})
		other := modEnterName()
		if p.ModEnterSends {
			other = modShiftEnterName()
		}
		chatRow(c, pal, tx("执行中发的消息"), fmt.Sprintf(tx("排队会等这一轮结束再发。插话会马上发出，Index 边做边看，其他执行者会先停下当前这一轮。按 %s 可临时换成另一种。"), other), func() {
			cur := 0
			if p.SteerFollowUps {
				cur = 1
			}
			if segmentPick(c, pal, "chat-follow", tx("执行中发的消息"), &cur, tx("排队"), tx("插话")) {
				on := cur == 1
				s.setChat(func(o *app.ChatOptions) { o.SteerFollowUps = on })
			}
		})
		flag(tx("发送后滚到最新"), tx("关闭后，翻看前面的内容时发消息会留在原处。"), !p.KeepPlaceOnSend, func(o *app.ChatOptions, on bool) { o.KeepPlaceOnSend = !on })
		flag(tx("输入时突出 Markdown"), tx("标题和粗体加粗，代码和列表符号换色。发出的文字不变。"), p.MarkdownInput, func(o *app.ChatOptions, on bool) { o.MarkdownInput = on })
		flag(tx("显示文件夹和分支"), tx("在任务的输入框下方显示。"), p.ShowPlace, func(o *app.ChatOptions, on bool) { o.ShowPlace = on })
		asks(tx("建议下一句"), tx("回复结束后猜你接下来要说什么，显示在空输入框里，按 Tab 填入。每轮会把这一轮的内容发给「%s」，消耗少量用量。"), p.SuggestPrompts, func(o *app.ChatOptions, on bool) { o.SuggestPrompts = on })
	})

	settingsGroup(c, pal, tx("显示"), func() {
		chatRow(c, pal, tx("聊天内容宽度"), tx("消息和输入框在宽窗口里最多占多宽。"), func() {
			ids := []string{app.ChatNarrow, "", app.ChatWide, app.ChatFull}
			cur := max(0, slices.Index(ids, p.Width))
			if segmentPick(c, pal, "chat-width", tx("聊天内容宽度"), &cur, tx("窄"), tx("标准"), tx("宽"), tx("铺满")) {
				w := ids[cur]
				s.setChat(func(o *app.ChatOptions) { o.Width = w })
			}
		})
		chatRow(c, pal, tx("聊天代码字号"), tx("回复里的代码、命令和它们的输出。"), func() {
			sizes := []int{0, 11, 12, 13, 14, 16, 18}
			labels := make([]string, len(sizes))
			pick := fmt.Sprintf("%d px", p.CodeSize)
			for i, n := range sizes {
				labels[i] = fmt.Sprintf("%d px", n)
			}
			labels[0] = tx("默认")
			if p.CodeSize == 0 {
				pick = labels[0]
			} else if !slices.Contains(labels, pick) {
				labels, sizes = append(labels, pick), append(sizes, p.CodeSize)
			}
			if ui.Select(c, &pick, labels).Label(tx("聊天代码字号")).Width(132).Changed() {
				if i := slices.Index(labels, pick); i >= 0 {
					s.setChat(func(o *app.ChatOptions) { o.CodeSize = sizes[i] })
				}
			}
		})
		link(tx("聊天字体、字号和行高"), tx("去「外观」设置"), tabLook, "look:more", tx("聊天字体"))
		flag(tx("标出新消息"), tx("回到一个会话时，在离开后新增的内容上方画一条线。"), p.MarkNew, func(o *app.ChatOptions, on bool) { o.MarkNew = on })
		flag(tx("在回复里显示图表"), tx("图表、流程图和交互界面直接画出来。关闭后显示源码。"), !p.PlainFigures, func(o *app.ChatOptions, on bool) { o.PlainFigures = !on })
	})

	settingsGroup(c, pal, tx("每轮结果"), func() {
		flag(tx("改动的文件"), tx("在回复下方列出这一轮改了哪些文件和行数。"), !p.HideTurnFiles, func(o *app.ChatOptions, on bool) { o.HideTurnFiles = !on })
		flag(tx("打开的 PR"), tx("在回复下方列出这一轮用命令打开的 PR。"), p.ShowOpenedPRs, func(o *app.ChatOptions, on bool) { o.ShowOpenedPRs = on })
		flag(tx("PR 和 CI 的变化"), tx("关注 PR 后，检查结果、评审和合并状态变化时在对话里加一行。"), !p.HidePRNotices, func(o *app.ChatOptions, on bool) { o.HidePRNotices = !on })
	})

	settingsGroup(c, pal, tx("会话与执行者"), func() {
		asks(tx("自动起名"), tx("第一轮结束后，把这一轮的内容发给「%s」起一个标题。关闭时用第一句话当标题。"), p.ModelTitles, func(o *app.ChatOptions, on bool) { o.ModelTitles = on })
		s.idleStopRow(c, pal)
		s.hibernateRow(c, pal)
		s.shellEnvRows(c, pal)
		if !s.isRemote() {
			link(tx("空闲时压缩会话"), tx("去「模型服务」设置"), tabModel, "model:advanced", tx("空闲时自动压缩"))
			if s.recovery.store != nil {
				link(tx("中断或用量重置后继续"), tx("去「执行者」设置"), tabAgents, "", tx("中断后自动继续"))
			}
		}
	})
}

func (s *Shell) idleStopRow(c *ui.Context, pal *palette) {
	title := tx("空闲后停止执行者")
	chatRow(c, pal, title, tx("会话空闲这么久后停掉它的执行者，释放内存。会话保留，再发消息会重新启动。终端会话不受影响。"), func() {
		minutes := []int{0, 30, 60, 240, app.IdleNever}
		labels := []string{tx("10 分钟"), tx("30 分钟"), tx("1 小时"), tx("4 小时"), tx("从不")}
		cur := s.settings.Chat.IdleStopMinutes
		i := slices.Index(minutes, cur)
		if i < 0 {
			i = len(minutes)
			minutes, labels = append(minutes, cur), append(labels, fmt.Sprintf(tx("%d 分钟"), cur))
		}
		pick := labels[i]
		if ui.Select(c, &pick, labels).Label(title).Width(132).Changed() {
			if i := slices.Index(labels, pick); i >= 0 {
				s.setChatHost(func(o *app.ChatOptions) { o.IdleStopMinutes = minutes[i] })
			}
		}
	})
}

// hasShellEnv reports whether this device's executors start without the
// user's shell variables: on Windows every program gets them.
func (s *Shell) hasShellEnv() bool { return !s.isRemote() && runtime.GOOS != "windows" }

func (s *Shell) shellEnvRows(c *ui.Context, pal *palette) {
	if !s.hasShellEnv() {
		return
	}
	p := s.settings.Chat
	chatRow(c, pal, tx("继承 Shell 环境变量"), tx("把登录 Shell 里的变量交给执行者，下次启动时生效。PATH 总会带上，代理按网络设置来。Index 不会收到模型服务的密钥和地址。"), func() {
		ids := []string{"", app.ShellEnvSome, app.ShellEnvAll}
		cur := max(0, slices.Index(ids, p.ShellEnv))
		if segmentPick(c, pal, "chat-shell-env", tx("继承 Shell 环境变量"), &cur, tx("不继承"), tx("指定变量"), tx("全部")) {
			v := ids[cur]
			s.setChat(func(o *app.ChatOptions) { o.ShellEnv = v })
		}
	})
	if p.ShellEnv != app.ShellEnvSome {
		return
	}
	saved := strings.Join(p.ShellEnvNames, " ")
	if f := &s.prefs; f.shellSaved != saved {
		f.shellNames, f.shellSaved = saved, saved
	}
	names, bad := app.EnvNames(s.prefs.shellNames)
	hint := tx("只写变量名，用空格隔开。")
	if len(bad) > 0 {
		hint = fmt.Sprintf(tx("这些不是变量名：%s"), strings.Join(bad, " "))
	}
	chatRow(c, pal, tx("要继承的变量"), hint, func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
			textField(c, pal, &s.prefs.shellNames, btnM, true).Placeholder("GITHUB_TOKEN SSH_AUTH_SOCK").Grow(1).MinWidth(0).Label(tx("要继承的变量"))
			usable := len(bad) == 0 && !slices.Equal(names, p.ShellEnvNames)
			if smallUsableButton(c, btnSecondary, tx("保存"), usable).Clicked() && usable {
				s.setChat(func(o *app.ChatOptions) { o.ShellEnvNames = names })
			}
		})
	})
}

// chatSettingRows indexes what chatSettings draws.
func (s *Shell) chatSettingRows(add settingIndex) {
	row := func(title, keywords string) { add("", title, title, keywords) }
	row(tx("发送键"), "聊天 发送 换行 回车 Enter Cmd Ctrl send key")
	row(tx("执行中发的消息"), "聊天 追问 排队 插话 queue steer follow up")
	row(tx("发送后滚到最新"), "聊天 滚动 位置 scroll latest send")
	row(tx("输入时突出 Markdown"), "聊天 输入框 格式 渲染 markdown composer format")
	row(tx("显示文件夹和分支"), "聊天 输入框 目录 分支 folder branch")
	row(tx("聊天内容宽度"), "聊天 宽度 窄 宽 铺满 width")
	row(tx("聊天代码字号"), "聊天 代码 字号 code font size")
	row(tx("聊天字体、字号和行高"), "聊天 字体 字号 行高 外观 font")
	row(tx("标出新消息"), "聊天 未读 新消息 unread new mark")
	row(tx("在回复里显示图表"), "聊天 可视化 图表 流程图 visual chart diagram")
	row(tx("改动的文件"), "聊天 每轮 差异 diff changed files turn")
	row(tx("打开的 PR"), "聊天 PR 拉取请求 pull request opened")
	row(tx("PR 和 CI 的变化"), "聊天 PR CI 检查 结果 checks")
	row(tx("空闲后停止执行者"), "聊天 空闲 停止 内存 idle stop timeout")
	if !s.isRemote() {
		row(tx("闲置任务自动休眠"), "休眠 闲置 空闲 恢复 内存 终端 hibernate sleep idle resume")
	}
	if s.hasShellEnv() {
		row(tx("继承 Shell 环境变量"), "聊天 环境变量 Shell PATH environment variables")
	}
	if s.isRemote() {
		return
	}
	row(tx("建议下一句"), "聊天 建议 提示 suggested prompt next")
	row(tx("自动起名"), "聊天 标题 命名 title name")
	row(tx("空闲时压缩会话"), "聊天 压缩 空闲 compact idle")
	if s.recovery.store != nil {
		row(tx("中断或用量重置后继续"), "聊天 恢复 续跑 resume usage limit")
	}
}
