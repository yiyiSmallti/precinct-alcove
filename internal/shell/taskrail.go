package shell

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// The right rail of a task's page is one column of summaries, each fact
// said once: where the task runs, its pull request, the files it changed,
// and what it runs in the background. A section is a sheet of paper on the
// window's ground, and a band of that ground is what tells one from the
// next.

// taskRail lays a task's page with its conversation and, beside it, that
// column; folded away, the conversation keeps the page.
func (s *Shell) taskRail(c *ui.Context, pal *palette, v *wsView, tk *taskView, body func()) {
	s.refreshPR(v, tk)
	if !s.homePanelShown(v) {
		body()
		return
	}
	ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(body)
		ui.Column(c).Key("task-rail").Width(homePanelW).Shrink(0).MinHeight(0).Background(pal.canvas).
			BorderWidth(0, 0, 0, 1).BorderColor(pal.hairline).Children(func() {
			if tk.railFiles {
				s.railFiles(c, pal, v, tk)
				return
			}
			ui.Scroll(c).Grow(1).Children(func() {
				ui.Column(c).Children(func() {
					railSection(c, pal, func() { s.railEnv(c, pal, v, tk) })
					if prShown(tk) {
						railSection(c, pal, func() { s.railPR(c, pal, tk) })
					}
					// The files section stays for a task that changed nothing
					// yet: it is the way to its tree.
					railSection(c, pal, func() { s.railChanges(c, pal, v, tk) })
					if railCommands(v, tk) {
						railSection(c, pal, func() { s.railBackground(c, pal, v, tk) })
					}
					ui.Box(c).Height(6).Background(pal.canvas)
				})
			})
		})
	})
}

// railSection is one sheet of the rail: its content on paper, and a band of
// the window's ground under it, which is what tells one section from the
// next.
func railSection(c *ui.Context, pal *palette, body func()) {
	ui.Column(c).Background(pal.content).Padding(14, 16, 14).Children(body)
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
func railLink(c *ui.Context, pal *palette, label string, fn func()) {
	col := c.Theme().Accent
	r := ui.Row(c).Key("link:"+label).Height(24).Padding(0, 2, 0, 0).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().Label(label).Transition(fade)
	if r.Hovered() {
		col = c.Theme().AccentHover
	}
	r.Children(func() { ui.Text(c, label).FontSize(12).TextColor(col).SingleLine() })
	if r.Clicked() {
		fn()
	}
}

// railEnv is where the task runs: its workspace, the device, its branch and
// its executor.
func (s *Shell) railEnv(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	railHead(c, pal, "环境", nil)
	railLine(c, pal, v.ws.Name, "工作区", false)
	device := s.localDeviceName()
	if s.isRemote() {
		device = s.remote.activeName
	}
	railLine(c, pal, device, "设备", false)
	if tk.meta.Worktree != nil {
		railLine(c, pal, tk.meta.Worktree.Branch, "分支", true)
	}
	railLine(c, pal, s.executorName(tk), "执行者", false)
}

// railPR is the task's pull request in one line: what it is, and how it
// stands, with its checks under it once they are asked for, and a way to
// read it again.
func (s *Shell) railPR(c *ui.Context, pal *palette, tk *taskView) {
	t := c.Theme()
	railHead(c, pal, "拉取请求", func() {
		if iconButton(c, pal, icReload, "刷新拉取请求", false).Size(24, 24).Clicked() {
			tk.pr.at = time.Time{}
		}
	})
	pr := tk.pr.pr
	if tk.pr.err != "" {
		ui.Text(c, "读取失败："+tk.pr.err).FontSize(12).TextColor(t.Danger).LineHeight(1.45).Selectable()
	}
	if pr == nil {
		return
	}
	ui.Text(c, pr.Title).FontSize(13).FontWeight(600).LineHeight(1.4).MaxLines(2).Ellipsis("…").Selectable()
	ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(6, 0, 0).Children(func() {
		m, word := prPill(pr)
		pill := chipButton(c, pal, "pr-state", "拉取请求的检查", tk.prOpen).Gap(6)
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
		ui.Text(c, where).FontSize(11.5).Font(pal.mono).TextColor(pal.subtle).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
	})
	if tk.prOpen {
		ui.Column(c).Key("checks").Gap(2).Padding(6, 0, 0).Children(func() {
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
					go openURL(ck.URL)
				}
			}
		})
	}
	if pr.URL != "" {
		name := "GitHub"
		if strings.EqualFold(pr.Forge, "gitea") {
			name = "Gitea"
		}
		railLink(c, pal, "在 "+name+" 打开 ↗", func() { go openURL(pr.URL) })
	}
}

// prPill is how a pull request stands in one word: how many of its checks
// failed, or are still running, else how the request itself stands.
func prPill(pr *forge.PR) (mark, string) {
	switch pr.State {
	case "merged":
		return markDone, "已合并"
	case "closed":
		return markRest, "已关闭"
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
		return markFail, fmt.Sprintf("%d 项失败", failed)
	case pending > 0:
		return markRun, fmt.Sprintf("%d 项检查中", pending)
	case len(pr.Checks) > 0:
		return markDone, "检查通过"
	}
	return prStateWord(pr)
}

// railChanges is what the task changed: the files, and the lines each took,
// each opening its own diff, with the whole diff and the task's tree behind
// 「查看全部改动」 and 「浏览全部文件」. A task that changed nothing yet keeps
// the way into its tree.
func (s *Shell) railChanges(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	t := c.Theme()
	ch := changesIn(tk.session.Entries)
	dir := taskDir(v, tk)
	railHead(c, pal, "改动", func() {
		if len(ch.files) > 0 {
			changeSummary(c, pal, pal.content, len(ch.files), ch.added, ch.removed)
		}
	})
	if len(ch.files) == 0 {
		ui.Text(c, "还没有改动").FontSize(12).TextColor(pal.subtle).Padding(2, 0)
	}
	shown := ch.files
	if len(shown) > 6 {
		shown = shown[:6]
	}
	ui.Column(c).Gap(2).Children(func() {
		for _, f := range shown {
			abs := absIn(dir, f.path)
			r := ui.Row(c).Key("f:"+f.path).Height(24).Gap(8).AlignItems(ui.Center).Padding(2, 0).Radius(6).Cursor(ui.CursorPointer).Focusable().Label("rail:" + f.path).Tooltip("打开 " + abs).Transition(fade)
			if r.Hovered() {
				r.Background(pal.hover)
			}
			r.Children(func() {
				ui.Text(c, f.path).FontSize(12).Font(pal.mono).TextColor(t.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				changeStat(c, pal, pal.content, f.added, f.removed)
			})
			if r.Clicked() {
				s.openTaskChangesAt(v, tk, f.path)
			}
		}
		if more := len(ch.files) - len(shown); more > 0 {
			ui.Text(c, fmt.Sprintf("…另 %d 个", more)).FontSize(12).TextColor(pal.subtle).Padding(2, 0)
		}
	})
	// The way to the whole diff stands only where there is a diff to open: a
	// task with no worktree and no session layer has none.
	if s.canShowChanges(v, tk) {
		s.allChangesRow(c, pal, v, tk, ch)
	}
	railLink(c, pal, "浏览全部文件", func() { tk.railFiles = true })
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
	railHead(c, pal, "后台", nil)
	waiting := waitingAnswer(v, tk)
	for _, e := range tk.session.Entries {
		if !e.Busy() || !commandTool(e.ToolName) || waiting[e] {
			continue
		}
		e := e
		ui.Row(c).Key("bg:"+e.Key).Gap(8).AlignItems(ui.Center).Padding(2, 0).Children(func() {
			ui.Spinner(c).Size(11, 11).TextColor(t.TextMuted)
			brief, mono := stepBrief(e)
			if brief == "" {
				brief = toolVerb(e.ToolName)
			}
			txt := ui.Text(c, brief).FontSize(12).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			if mono {
				txt.Font(pal.mono)
			}
			if at, ok := tk.stepAt[e.Key]; ok {
				ui.Text(c, tookWords(time.Since(at))).FontSize(11.5).FontFeatures("tnum").TextColor(pal.subtle).Shrink(0)
			}
		})
	}
}

// railFiles is the task's whole file tree, in the rail the summary gave up
// for it; 「任务摘要」 takes it back.
func (s *Shell) railFiles(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	dir := taskDir(v, tk)
	cardHead(c, pal, icFolder, "文件", func() {
		if iconButton(c, pal, icReload, "刷新文件", false).Size(26, 26).Clicked() {
			s.panels.dirs = nil
		}
		if s.Reveal != nil && iconButton(c, pal, icOpen, "在文件夹中显示", false).Size(26, 26).Clicked() {
			go s.Reveal(dir)
		}
	})
	ui.Row(c).Key("back").Padding(2, 10).Children(func() {
		railLink(c, pal, "← 任务摘要", func() { tk.railFiles = false })
	})
	ui.Scroll(c).Grow(1).Children(func() {
		ui.Column(c).Padding(6).Children(func() { s.dirRows(c, pal, v.ws.ID, dir, 0) })
	})
}
