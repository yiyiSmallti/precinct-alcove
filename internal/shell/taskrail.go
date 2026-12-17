package shell

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// A task's summaries, one sheet each: where the task runs, its pull
// request, the files it changed, and what it runs in the background. The
// right column shows them as panels (sidepanel.go); a section is a sheet of
// paper on the window's ground, and a band of that ground is what tells one
// from the next.

// railSection is one sheet of the rail: its content on paper, and a band of
// the window's ground under it, which is what tells one section from the
// next.
func railSection(c *ui.Context, pal *palette, body func()) {
	ui.Column(c).Background(pal.content).Padding(12, 16, 12).Children(body)
	ui.Box(c).Height(6).Background(pal.canvas).Shrink(0)
}

// railHead is a section's title, with what stands at its end.
func railHead(c *ui.Context, pal *palette, title string, end func()) {
	ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(0, 0, 8).Children(func() {
		ui.Text(c, title).FontSize(12.5).FontWeight(600).SingleLine().Shrink(0)
		ui.Spacer(c)
		if end != nil {
			end()
		}
	})
}

// railLine is one fact of a section: what it is, and its name in the faint
// ink after it.
func railLine(c *ui.Context, pal *palette, value, name string, mono bool) {
	if strings.TrimSpace(value) == "" {
		return
	}
	t := c.Theme()
	ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(2, 0).Children(func() {
		txt := ui.Text(c, value).FontSize(12.5).TextColor(t.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		if mono {
			txt.Font(pal.mono).FontSize(12)
		}
		ui.Text(c, name).FontSize(11.5).TextColor(pal.subtle).SingleLine().Shrink(0)
	})
}

// railLink is a section's way out, in the accent.
// railLink is a line of the rail that goes somewhere else; open marks it
// with the icon of a thing opened outside the window.
func railLink(c *ui.Context, pal *palette, label string, open bool, fn func()) {
	col := c.Theme().Accent
	r := ui.Row(c).Key("link:"+label).Height(24).Padding(0, 2, 0, 0).Gap(4).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().Label(label).Transition(fade)
	if r.Hovered() {
		col = c.Theme().AccentHover
	}
	r.Children(func() {
		ui.Text(c, label).FontSize(12).TextColor(col).SingleLine()
		if open {
			ui.Icon(c, icOpen).Size(11, 11).TextColor(col).Shrink(0)
		}
	})
	if r.Clicked() {
		fn()
	}
}

// railEnv is where the task runs: its workspace, the device, its branch and
// its executor.
func (s *Shell) railEnv(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	railHead(c, pal, tx("环境"), nil)
	railLine(c, pal, v.ws.Name, tx("工作区"), false)
	device := s.localDeviceName()
	if s.isRemote() {
		device = s.remote.activeName
	}
	railLine(c, pal, device, tx("设备"), false)
	if tk == nil {
		return
	}
	if tk.meta.Worktree != nil {
		railLine(c, pal, tk.meta.Worktree.Branch, tx("分支"), true)
	}
	railLine(c, pal, s.executorName(tk), tx("执行者"), false)
}

// railPR is the task's pull request in one line: what it is, and how it
// stands, with its checks under it once they are asked for, and a way to
// read it again.
func (s *Shell) railPR(c *ui.Context, pal *palette, tk *taskView) {
	railHead(c, pal, tx("拉取请求"), func() {
		if iconButton(c, pal, icReload, tx("刷新拉取请求"), false).Size(24, 24).Clicked() {
			tk.pr.at = time.Time{}
		}
	})
	s.prDetails(c, pal, tk)
}

// Both the overview and the Changes tab use the same checks and links.
func (s *Shell) prDetails(c *ui.Context, pal *palette, tk *taskView) {
	t := c.Theme()
	pr := tk.pr.pr
	if tk.pr.err != "" {
		ui.Text(c, tx("读取失败：")+tk.pr.err).FontSize(12).TextColor(t.Danger).LineHeight(1.45).Selectable()
	}
	if pr == nil {
		return
	}
	ui.Text(c, pr.Title).FontSize(13).FontWeight(600).LineHeight(1.4).MaxLines(2).Ellipsis("…").Selectable()
	ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(4, 0, 0).Children(func() {
		m, word := prPill(pr)
		pill := chipButton(c, pal, "pr-state", tx("拉取请求的检查"), tk.prOpen).Gap(4).Shrink(0)
		pill.Children(func() {
			stateMark(c, pal, m)
			ui.Text(c, word).FontSize(12).SingleLine()
		})
		if pill.Clicked() {
			tk.prOpen = !tk.prOpen
		}
		where := pr.Branch
		if pr.Base != "" {
			where += " → " + pr.Base
		}
		ui.Text(c, where).Tooltip(where).FontSize(11.5).Font(pal.mono).TextColor(pal.subtle).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
	})
	if tk.prOpen {
		ui.Column(c).Key("checks").Gap(2).Padding(4, 0, 0).Children(func() {
			for i, ck := range pr.Checks {
				r := ui.Row(c).Key(fmt.Sprintf("check:%d", i)).Height(22).Gap(8).AlignItems(ui.Center).Label(ck.Name)
				if ck.URL != "" {
					r.Cursor(ui.CursorPointer).Focusable().Tooltip(ck.URL)
					if r.Hovered() {
						r.Background(pal.hover)
					}
				}
				r.Children(func() {
					stateMark(c, pal, checkMark(ck.State))
					ui.Text(c, ck.Name).FontSize(12).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				})
				if ck.URL != "" && r.Clicked() {
					s.followLink(nil, ck.URL)
				}
			}
		})
	}
	if pr.URL != "" {
		// The forge is the user's business, not the window's: a link reads
		// the same whichever service holds the request.
		railLink(c, pal, tx("在浏览器里打开"), true, func() { s.followLink(nil, pr.URL) })
	}
	prComments(c, pal, pr)
}

// prPill is how a pull request stands in one word. What only a person can
// clear (a conflict, a review asking for changes) comes first; then how many
// checks failed or are still running; then how the request itself stands.
func prPill(pr *forge.PR) (mark, string) {
	switch {
	case pr.State == "merged" || pr.State == "closed":
		return prStateWord(pr)
	case pr.Mergeable == "conflicting":
		return markFail, tx("有冲突")
	case pr.Review == "changes_requested":
		return markWait, tx("要求修改")
	}
	failed, pending := 0, 0
	for _, ck := range pr.Checks {
		switch checkMark(ck.State) {
		case markFail:
			failed++
		case markRun:
			pending++
		}
	}
	switch {
	case failed > 0:
		return markFail, fmt.Sprintf(tx("%d 项失败"), failed)
	case pending > 0:
		return markRun, txn("%d 项检查中", pending)
	case len(pr.Checks) > 0 && !pr.Draft && pr.Review != "approved" && pr.Mergeable != "mergeable":
		return markDone, tx("检查通过")
	}
	return prStateWord(pr)
}

// railChanges is what the task changed: the files, and the lines each took,
// each opening its own diff, with the whole diff and the task's tree behind
// 「查看全部改动」 and 「浏览全部文件」. A task that changed nothing yet keeps
// the way into its tree.
func (s *Shell) railChanges(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	ch := tk.changes()
	dir := taskDir(v, tk)
	s.changeRows(c, pal, v, tk, ch)
	if len(ch.files) == 0 {
		ui.Text(c, tx("还没有改动")).FontSize(12).TextColor(pal.subtle).Padding(2, 0)
	}
	shown := ch.files
	if len(shown) > 6 {
		shown = shown[:6]
	}
	ui.Column(c).Gap(2).Children(func() {
		for _, f := range shown {
			abs := absIn(dir, f.path)
			r := ui.Row(c).Key("f:"+f.path).Height(24).Gap(8).AlignItems(ui.Center).Padding(2, 0).Radius(6).Cursor(ui.CursorPointer).Focusable().Label("rail:" + shortChangeName(ch.files, f.path, dir)).Tooltip(tx("打开 ") + abs).Transition(fade)
			if r.Hovered() {
				r.Background(pal.hover)
			}
			r.Children(func() {
				fileTypeIcon(c, pal, f.path, 12)
				fileName(c, pal, f, shortChangeName(ch.files, f.path, dir)).FontSize(12).Grow(1).Tooltip(relTo(dir, f.path))
				fileTypeTag(c, pal, f.path)
				changeStat(c, pal, pal.content, f.added, f.removed)
			})
			if r.Clicked() {
				s.openTaskChangesAt(v, tk, f.path)
			}
		}
		if more := len(ch.files) - len(shown); more > 0 {
			ui.Text(c, fmt.Sprintf(tx("…另 %d 个"), more)).FontSize(12).TextColor(pal.subtle).Padding(2, 0)
		}
	})
	// The way to the whole diff stands only where there is a diff to open: a
	// task with no worktree and no session layer has none.
	if s.canShowChanges(v, tk) {
		s.allChangesRow(c, pal, v, tk, ch)
	}
	railLink(c, pal, tx("浏览全部文件"), false, func() { s.sideAsk(v) })
}

// changeRows is the 改动 area's list of rows, as the desktop client's
// 更改 has it: the worktree, and the pull request when the task has one.
// Rows have no frame: a hover lights them, a click opens what they name.
func (s *Shell) changeRows(c *ui.Context, pal *palette, v *wsView, tk *taskView, ch changes) {
	t := c.Theme()
	// The worktree: what the changes are in, and how many lines.
	tree := ui.Row(c).Key("chg-tree").Height(32).Gap(8).Padding(0, 4).AlignItems(ui.Center).Radius(6).
		Cursor(ui.CursorPointer).Focusable().Label(tx("改动 ") + worktreeName(tk)).Transition(fade)
	if tree.Hovered() {
		tree.Background(pal.hover)
	}
	tree.Children(func() {
		ui.Icon(c, tabIcon(tabChanges)).Size(14, 14).TextColor(t.TextMuted).Shrink(0)
		// The title bar above already says how many files and lines: this row
		// names where the changes are, once.
		ui.Text(c, worktreeName(tk)).FontSize(12.5).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
	})
	if tree.Clicked() {
		s.openKind(v, tk, tabChanges)
	}

	pr := tk.pr.pr
	if pr == nil || tk.isTerminal() { // a terminal session's has a card of its own (sideChanges)
		return
	}
	m, word := prPill(pr)
	row := ui.Row(c).Key("chg-pr").Height(44).Gap(8).Padding(0, 4).AlignItems(ui.Center).Radius(6).
		Cursor(ui.CursorPointer).Focusable().Label(pr.Title).Transition(fade)
	if row.Hovered() {
		row.Background(pal.hover)
	}
	row.Children(func() {
		// The request's own color says how it stands.
		ui.Icon(c, icBranch).Size(15, 15).TextColor(markColor(c, pal, m)).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, pr.Title).FontSize(12.5).SingleLine().Ellipsis("…")
			ui.Text(c, prWhere(pr)).FontSize(11.5).TextColor(pal.subtle).SingleLine().Ellipsis("…")
		})
		// design-value: 圆点: 半径是边长的一半
		ui.Box(c).Size(6, 6).Radius(3).Background(markColor(c, pal, m)).Shrink(0).Tooltip(word)
		more := iconButton(c, pal, icMore, tx("拉取请求的更多操作"), false).Size(22, 22)
		more.PopoverMenuButton(func(mu *ui.Menu) {
			if mu.Item(tx("在浏览器打开")).Chosen() && pr.URL != "" {
				s.followLink(nil, pr.URL)
			}
			if mu.Item(tx("复制链接")).Chosen() && s.CopyText != nil && pr.URL != "" {
				s.CopyText(pr.URL)
			}
			if mu.Item(tx("刷新")).Chosen() {
				tk.pr.at = time.Time{}
			}
		})
	})
	if row.Clicked() {
		tk.prPanel = !tk.prPanel
	}
	if tk.prPanel {
		ui.Box(c).Height(1).Background(pal.hairline).Margin(4, 0)
		s.railPR(c, pal, tk)
	}
}

// worktreeName is the task's worktree, or the workspace when it has none.
func worktreeName(tk *taskView) string {
	if tk != nil && tk.meta.Worktree != nil {
		if tk.meta.Worktree.Name != "" {
			return tk.meta.Worktree.Name
		}
		return tk.meta.Worktree.Branch
	}
	return tx("工作区")
}

// prWhere is a pull request's place, as its row's second line reads it:
// 仓库 #7.
func prWhere(pr *forge.PR) string {
	repo := ""
	u := strings.TrimPrefix(strings.TrimPrefix(pr.URL, "https://"), "http://")
	if i := strings.Index(u, "/"); i >= 0 {
		path := u[i+1:]
		for _, sep := range []string{"/pulls/", "/pull/", "/-/"} {
			if j := strings.Index(path, sep); j >= 0 {
				path = path[:j]
				break
			}
		}
		repo = path
	}
	if repo == "" {
		return fmt.Sprintf("#%d", pr.Number)
	}
	return fmt.Sprintf("%s #%d", repo, pr.Number)
}

// changeTitle is the 改动 list's title: the task's worktree when it has one,
// so a list of names still says where they are.
func changeTitle(tk *taskView) string {
	if tk != nil && tk.meta.Worktree != nil {
		name := tk.meta.Worktree.Name
		if name == "" {
			name = tk.meta.Worktree.Branch
		}
		if name != "" {
			return tx("改动 · ") + name
		}
	}
	return tx("改动")
}

// shortChangeName is a changed file as the list names it: its file name, or
// with its folder when another changed file has the same name.
func shortChangeName(files []fileChange, path, dir string) string {
	rel := relTo(dir, path)
	name := filepath.Base(rel)
	same := 0
	for _, f := range files {
		if filepath.Base(relTo(dir, f.path)) == name {
			same++
		}
	}
	if same > 1 {
		return filepath.ToSlash(filepath.Join(filepath.Base(filepath.Dir(rel)), name))
	}
	return name
}

// waitingAnswer is the task's steps that wait on the user: a command it has
// not been allowed yet is not one running in the background.
func waitingAnswer(v *wsView, tk *taskView) map[*events.Entry]bool {
	if len(v.approvals) == 0 {
		return nil
	}
	out := map[*events.Entry]bool{}
	for _, a := range v.approvals {
		if a.answered {
			continue
		}
		if e := tk.session.Call(a.req.CallID); e != nil {
			out[e] = true
		}
	}
	return out
}

// railCommands reports whether the task has a command running now: the
// 后台 section is about commands, not about a read or an edit, and not one
// that waits on the user's answer.
func railCommands(v *wsView, tk *taskView) bool {
	waiting := waitingAnswer(v, tk)
	for _, e := range tk.session.Entries {
		if e.Busy() && commandTool(e.ToolName) && !waiting[e] {
			return true
		}
	}
	return false
}

// railBackground is what the task runs now: each command, and how long it
// has been at it.
func (s *Shell) railBackground(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	t := c.Theme()
	railHead(c, pal, tx("后台"), nil)
	waiting := waitingAnswer(v, tk)
	for _, e := range tk.session.Entries {
		if !e.Busy() || !commandTool(e.ToolName) || waiting[e] {
			continue
		}
		e := e
		ui.Row(c).Key("bg:"+e.Key).Gap(8).AlignItems(ui.Center).Padding(2, 0).Children(func() {
			ui.Spinner(c).Size(11, 11).TextColor(t.TextMuted)
			brief, _ := stepBrief(e)
			if brief == "" {
				brief = toolVerb(e.ToolName)
			}
			ui.Text(c, brief).FontSize(12).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			if at, ok := tk.stepAt[e.Key]; ok {
				ui.Text(c, clockWords(max(0, s.nowT().Sub(at)))).FontSize(11.5).FontFeatures("tnum").TextColor(pal.subtle).Shrink(0)
			}
		})
	}
}
