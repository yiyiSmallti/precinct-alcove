package shell

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// The overview and the selected child belong to the task. The parent's
// scroll position, input and editor tabs stay intact during navigation.
// hidden is set once the person closed the overview where it shows by
// itself; asked once they opened it where it does not.
type taskOverview struct {
	hidden, asked, list, moreFiles, gitOpen bool
	child                                   string
	scroll                                  ui.ScrollState
	thread                                  threadList
	git                                     overviewGit
}

func (o *taskOverview) show(id string, list bool) {
	o.child, o.list = id, list
	o.scroll, o.thread = ui.ScrollState{}, threadList{}
}

// overviewShown reports whether the task's overview is in the page's pane:
// by itself where the sheet has room for it beside the full conversation,
// unless it was closed; elsewhere once asked for. The column (files,
// browser, changes) and the overview take turns in the one pane.
func (s *Shell) overviewShown(c *ui.Context, v *wsView, o *taskOverview) bool {
	switch {
	case s.sideShown(v):
		return false
	case s.paneWide(c):
		return !o.hidden
	}
	return o.asked
}

// overviewDocked reports whether the overview stands beside the
// conversation, docked; shown in a window too narrow for both, it hangs
// over the page under its switch.
func (s *Shell) overviewDocked(c *ui.Context, v *wsView, o *taskOverview) bool {
	return s.overviewShown(c, v, o) && s.sideRoom(c)
}

// overviewPicked closes the overview where it hangs over the page, once a
// row in it took the person somewhere.
func (s *Shell) overviewPicked(c *ui.Context, o *taskOverview) {
	if !s.sideRoom(c) {
		o.asked = false
	}
}

func (s *Shell) overviewButton(c *ui.Context, pal *palette, v *wsView, tk *taskView, ch changes) {
	o := &tk.overview
	shown := s.overviewShown(c, v, o)
	label := tx("显示任务概览")
	if shown {
		label = tx("收起任务概览")
	}
	b := iconButton(c, pal, icList, label, shown).Key("hdr-overview")
	if b.Clicked() {
		if shown {
			o.hidden, o.asked = true, false
		} else {
			// Switch surfaces without closing any file, terminal or browser tab.
			if s.sideShown(v) {
				was := s.browsing(v)
				s.sideOf(v).hide()
				s.sideChanged(v, was)
			}
			o.hidden, o.asked = false, true
		}
	}
	if s.overviewShown(c, v, o) && !s.sideRoom(c) {
		paneFloat(c, pal, "task-overview", b, &o.asked, paneOwn(tk.side.width), func() {
			s.overviewPane(c, pal, v, tk, ch)
		})
	}
}

func (s *Shell) overviewLayout(c *ui.Context, pal *palette, v *wsView, tk *taskView, ch changes, parent func()) {
	o := &tk.overview
	body := func() {
		if o.list || o.child != "" {
			s.agentPage(c, pal, v, tk)
		} else {
			parent()
		}
	}
	if !s.overviewDocked(c, v, o) {
		body()
		return
	}
	s.paneDock(c, pal, "task-overview", &tk.side.width, paneOwn(tk.side.width), body, func() {
		s.overviewPane(c, pal, v, tk, ch)
	})
}

func overviewHeading(c *ui.Context, pal *palette, name string, action func()) {
	ui.Row(c).AlignItems(ui.Center).Gap(8).Height(26).Children(func() {
		ui.Text(c, name).FontSize(12).TextColor(c.Theme().TextMuted).FontWeight(500).SingleLine().Shrink(0)
		ui.Spacer(c)
		if action != nil {
			action()
		}
	})
}

func overviewRow(c *ui.Context, pal *palette, key, label string, selected bool, body func()) bool {
	row := ui.Row(c).Key(key).Gap(8).AlignItems(ui.Center).Padding(8, 4).Radius(radM).Cursor(ui.CursorPointer).Focusable().Label(label).Transition(fade)
	if selected {
		row.Background(pal.selected)
	} else if row.Hovered() {
		row.Background(pal.hover)
	}
	row.Children(body)
	return row.Clicked()
}

func overviewLine(c *ui.Context, text string) ui.Element {
	return ui.Text(c, text).FontSize(13).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
}

// overviewPane is the task's overview in the page's pane: its head, then
// what the task did, where it runs and what it holds open.
func (s *Shell) overviewPane(c *ui.Context, pal *palette, v *wsView, tk *taskView, ch changes) {
	o := &tk.overview
	paneHead(c, pal, paneSpec{title: tx("任务概览"), icon: icList, closeLabel: tx("收起任务概览"), close: func() {
		o.hidden, o.asked = true, false
	}})
	s.overviewContent(c, pal, v, tk, ch)
}

func (s *Shell) overviewContent(c *ui.Context, pal *palette, v *wsView, tk *taskView, ch changes) {
	o := &tk.overview
	agents := subagents(tk)
	paneBody(c, "task-overview-body", 2, func() {
		dir := taskDir(v, tk)
		if tk.term != nil && tk.term.dir != "" {
			dir = tk.term.dir
		}
		rule := func() { ui.Box(c).Height(1).Background(pal.hairline).Margin(8, 0) }
		if s.drawTurnActivity(c, pal, v, tk) {
			rule()
		}
		// A task's files are the list its turns' 改动的文件 read
		// (filesChanged), those written outside the workspace among them;
		// a terminal session's are what its transcript wrote.
		files := taskOutputs(tk, dir)
		if tk.term == nil {
			ch = filesChanged(tk, tk.session.Entries, dir)
			files = ch.files
		}
		if len(files) > 0 || len(ch.files) > 0 || tk.term != nil {
			s.overviewOutputs(c, pal, v, tk, dir, files, ch)
			rule()
		}
		s.overviewGit(c, pal, tk, dir, rule)
		s.prWorkbenchLink(c, pal, v, tk)
		if prShown(tk) {
			title := tx("拉取请求")
			if pr := tk.pr.pr; pr != nil {
				title = fmt.Sprintf(tx("拉取请求 #%d"), pr.Number)
				if tk.isTerminal() {
					title = fmt.Sprintf(tx("分支 PR #%d"), pr.Number)
				}
			}
			overviewHeading(c, pal, title, func() {
				if smallIconButton(c, pal, icReload, tx("刷新拉取请求")).Clicked() {
					tk.pr.at = time.Time{}
				}
			})
			s.prDetails(c, pal, tk)
			rule()
		}
		s.prStack(c, pal, v, tk, rule)
		if len(agents) > 0 {
			overviewHeading(c, pal, tx("子代理"), func() {
				railLink(c, pal, fmt.Sprintf(tx("全部 · %d"), len(agents)), false, func() {
					o.show("", true)
					s.overviewPicked(c, o)
				})
			})
			for _, e := range agents {
				s.agentLink(c, pal, v, tk, e, false)
			}
			rule()
		}
		if n := s.railRunning(v, tk); n > 0 {
			if overviewRow(c, pal, "overview:bg", tx("查看后台任务"), false, func() {
				ui.Icon(c, icTerminal).Size(14, 14).TextColor(pal.subtle)
				overviewLine(c, tx("后台任务"))
				ui.Text(c, fmt.Sprintf(tx("%d 个运行中"), n)).FontSize(12).TextColor(c.Theme().TextMuted)
				ui.Icon(c, icForward).Size(12, 12).TextColor(pal.subtle)
			}) {
				s.overviewPicked(c, o)
				s.openKind(v, tk, tabBackground)
			}
			rule()
		}
		s.overviewEnvironment(c, pal, v, tk, dir)
	})
}

func (s *Shell) overviewEnvironment(c *ui.Context, pal *palette, v *wsView, tk *taskView, dir string) {
	device, label := s.localDeviceName(), tx("本机")
	if s.isRemote() && !s.showsHost() {
		device, label = s.remote.activeName, tx("远程设备")
	}
	executor := s.taskWho(tk)
	overviewHeading(c, pal, tx("运行位置"), nil)
	fact := func(ic *ui.SVG, value, name, hint string) {
		if value == "" {
			return
		}
		ui.Row(c).Height(pal.rowSmallH).Padding(0, 4).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, ic).Size(14, 14).TextColor(pal.subtle).Shrink(0)
			overviewLine(c, value).Tooltip(hint)
			if name != value {
				ui.Text(c, name).FontSize(12).TextColor(pal.subtle).Shrink(0)
			}
		})
	}
	fact(icDevice, device, label, device)
	fact(icAgent, executor, tx("执行者"), executor)
	// The default can change mid-turn. Report the model of this process
	// only while it actually owns the running task.
	if tk.session.Running() && tk.runtimeID != "" && !s.isRemote() && s.App != nil && !tk.isTerminal() {
		if p := s.App.Runtimes.ByID(tk.runtimeID); p != nil && p.Spec.Kind == tk.meta.RuntimeKind() && p.Spec.Mode != "native" {
			fact(icModel, s.modelTitle(p.Spec.Model), tx("本轮请求模型"), p.Spec.Model)
		}
	}
	if dir != "" {
		// The folder goes by the workspace's name, as the sidebar says it;
		// its path is the tooltip.
		name, ic, noun := filepath.Base(dir), icFolder, tx("工作目录")
		if dir == v.ws.Dir {
			name, ic, noun = s.wsName(v.ws), s.wsIcon(v.ws), s.wsNoun(v.ws)
		}
		fact(ic, name, noun, dir)
	}
}

// Output files come from successful writes, including a child's, not from
// the whole repository's dirty paths. A later deletion removes an output.
func taskOutputs(tk *taskView, dir string) []fileChange {
	// Only collect names here. Recomputing line diffs for every child on
	// every frame would be costly for large files.
	var paths []string
	visible := map[string]bool{}
	set := func(path string, keep bool) {
		if path == "" || path == "/dev/null" {
			return
		}
		path = filepath.Clean(relTo(dir, path))
		if _, seen := visible[path]; !seen {
			paths = append(paths, path)
		}
		visible[path] = keep
	}
	add := func(e *events.Entry) {
		if e.Kind != events.Tool || !e.Done || e.IsError {
			return
		}
		verb := toolVerb(e.ToolName)
		switch verb {
		case "写入文件", "修改文件":
			if path := argPath(e.Args); path != "" {
				set(path, true)
			} else if verb == "修改文件" {
				var previous string
				for line := range strings.SplitSeq(firstString(e.Args, "patch", "input", "diff"), "\n") {
					switch {
					case strings.HasPrefix(line, "*** Delete File: "):
						set(strings.TrimPrefix(line, "*** Delete File: "), false)
					case strings.HasPrefix(line, "*** Move to: "):
						set(previous, false)
						set(strings.TrimPrefix(line, "*** Move to: "), true)
					case strings.HasPrefix(line, "*** "), strings.HasPrefix(line, "+++ "):
						previous = patchPath(line)
						set(previous, true)
					}
				}
			}
		case "运行命令":
			for _, path := range deletedBy(verb, e.Args) {
				set(path, false)
			}
		}
	}
	for _, e := range tk.session.Entries {
		add(e)
		for _, item := range e.AgentEntries {
			add(item)
		}
	}
	var files []fileChange
	for _, path := range paths {
		if visible[path] {
			files = append(files, fileChange{path: path})
		}
	}
	return files
}

// overviewOutputs is what the task wrote under one heading: the task's
// total, which opens its changes, then each file with the lines it gained
// and lost, so the numbers on one screen add up.
func (s *Shell) overviewOutputs(c *ui.Context, pal *palette, v *wsView, tk *taskView, dir string, files []fileChange, ch changes) {
	o := &tk.overview
	counts := map[string]fileChange{}
	for _, f := range ch.files {
		if !f.outside {
			counts[filepath.Clean(relTo(dir, f.path))] = f
		}
	}
	title := tx("本任务改动")
	if tk.isTerminal() {
		title = tx("终端目录改动")
	}
	overviewHeading(c, pal, title, func() {
		// The total uses exactly the counts in the Changes tab, even
		// outside a repository.
		r := ui.Row(c).Key("overview:changes").Height(hitMin).Gap(4).AlignItems(ui.Center).Padding(0, 4).Radius(radM).
			Cursor(ui.CursorPointer).Focusable().Label(tx("查看任务改动")).Tooltip(tx("查看文件差异")).Transition(fade)
		if r.Hovered() {
			r.Background(pal.hover)
		}
		r.Children(func() {
			if len(ch.files) > 0 {
				changeSummary(c, pal, pal.content, len(ch.files), ch.added, ch.removed)
			} else {
				ui.Text(c, tx("查看文件差异")).FontSize(12).TextColor(c.Theme().Accent).SingleLine()
			}
			ui.Icon(c, icForward).Size(12, 12).TextColor(pal.subtle).Shrink(0)
		})
		if r.Clicked() {
			s.overviewPicked(c, o)
			s.openKind(v, tk, tabChanges)
		}
	})
	for i, f := range files {
		if i >= 3 && !o.moreFiles {
			break
		}
		if overviewRow(c, pal, "output:"+f.path, tx("查看输出 ")+f.path, false, func() {
			fileTypeIcon(c, pal, f.path, 14)
			if f.outside {
				// Where it went is what the user allowed, said as a place as
				// the turn's card says it; a command wrote it, so no lines
				// are counted.
				name, where := placeOf(f.path, dir)
				overviewLine(c, name).Tooltip(f.path)
				ui.Text(c, where).FontSize(12).TextColor(pal.subtle).SingleLine().Shrink(0)
			} else {
				overviewLine(c, shortChangeName(files, f.path, dir)).Tooltip(relTo(dir, f.path))
			}
			if n, ok := counts[filepath.Clean(relTo(dir, f.path))]; ok {
				changeStat(c, pal, pal.content, n.added, n.removed)
			}
			ui.Icon(c, icForward).Size(12, 12).TextColor(pal.subtle).Shrink(0)
		}) {
			s.overviewPicked(c, o)
			if f.outside {
				s.openPath(v.ws.ID, f.path)
			} else if s.prLocal(tk) {
				s.openPath(v.ws.ID, absIn(dir, f.path))
			} else {
				s.openKind(v, tk, tabChanges)
			}
		}
	}
	if len(files) > 3 {
		label := fmt.Sprintf(tx("显示全部 %d 个"), len(files))
		if o.moreFiles {
			label = tx("收起")
		}
		ui.Row(c).Padding(2, 4).Children(func() {
			railLink(c, pal, label, false, func() { o.moreFiles = !o.moreFiles })
		})
	}
}

const noGitRepo = "当前目录没有 Git 仓库"

type overviewGit struct {
	dir, branch, note string
	files             []termChange
	at                time.Time
	busy              bool
	finished          int
}

// Porcelain -z preserves non-ASCII names, spaces and renames. Limit status
// to the task's directory, including when it is below a repository root.
func readTaskGit(dir string) overviewGit {
	g := overviewGit{dir: dir}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "--no-optional-locks", "-C", dir, "status", "--porcelain=v1", "--branch", "-z", "--untracked-files=all", "--", ".")
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		g.note = tx("无法读取 Git 状态")
		if exit, ok := err.(*exec.ExitError); ok && strings.Contains(string(exit.Stderr), "not a git repository") {
			g.note = noGitRepo
		}
		return g
	}
	head, body, _ := strings.Cut(string(out), "\x00")
	g.branch = strings.TrimPrefix(strings.TrimPrefix(head, "## "), "No commits yet on ")
	if strings.HasPrefix(g.branch, "HEAD (") {
		g.branch = tx("HEAD（分离）")
	}
	g.files = parseStatusZ(body)
	// Porcelain reports repo-relative paths. Both the overview and
	// terminal diffs resolve names relative to the session directory.
	if len(g.files) > 0 {
		pre, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--show-prefix").Output()
		if err != nil {
			return overviewGit{dir: dir, note: tx("无法读取 Git 状态")}
		}
		prefix := strings.TrimSuffix(string(pre), "\n")
		for i := range g.files {
			g.files[i].path = strings.TrimPrefix(g.files[i].path, prefix)
		}
	}
	return g
}

// overviewGit is the workspace's Git status, which includes changes made
// before the task; the task's own lines are counted under 本任务改动. A
// folder that is no repository, and a remote task with no branch, show no
// section at all: rule draws the line under one that is shown.
func (s *Shell) overviewGit(c *ui.Context, pal *palette, tk *taskView, dir string, rule func()) {
	o := &tk.overview
	local := s.prLocal(tk) && dir != ""
	switch {
	case local:
		g := s.refreshTaskGit(tk, dir)
		if g.branch == "" && (g.note == "" || g.note == noGitRepo) {
			return
		}
	case tk.meta.Worktree == nil:
		return
	}
	defer rule()
	overviewHeading(c, pal, tx("工作区 Git 状态"), func() {
		if local && smallIconButton(c, pal, icReload, tx("刷新 Git 状态")).Clicked() {
			o.git.at = time.Time{}
		}
	})
	if local {
		s.overviewGitStatus(c, pal, tk)
	} else {
		railLine(c, pal, tk.meta.Worktree.Branch, tx("分支"), true)
	}
}

// refreshTaskGit reads the folder's status again every ten seconds and
// after each turn, off the frame.
func (s *Shell) refreshTaskGit(tk *taskView, dir string) *overviewGit {
	g := &tk.overview.git
	if g.dir != dir {
		*g = overviewGit{dir: dir}
	}
	if !g.busy && (time.Since(g.at) > 10*time.Second || (g.finished != tk.session.Finished && time.Since(g.at) > time.Second)) {
		g.busy = true
		finished := tk.session.Finished
		go func() {
			status := readTaskGit(dir)
			s.post(func() {
				if g.dir == dir {
					*g = status
					g.finished = finished
					g.at = time.Now()
				}
			})
		}()
	}
	return g
}

func (s *Shell) overviewGitStatus(c *ui.Context, pal *palette, tk *taskView) {
	o := &tk.overview
	g := &o.git
	if g.branch == "" {
		ui.Text(c, tx(g.note)).FontSize(12.5).TextColor(pal.subtle).Padding(4, 4)
		return
	}
	branch := func() {
		ui.Icon(c, icBranch).Size(14, 14).TextColor(pal.subtle).Shrink(0)
		name, _, _ := strings.Cut(g.branch, "...")
		overviewLine(c, name).Tooltip(g.branch)
	}
	if len(g.files) == 0 {
		ui.Row(c).Padding(8, 4).Gap(8).AlignItems(ui.Center).Children(func() {
			branch()
			ui.Text(c, tx("工作区干净")).FontSize(12).TextColor(pal.done).Shrink(0)
		})
		return
	}
	if overviewRow(c, pal, "overview:git", tx("查看 Git 状态"), false, func() {
		branch()
		ui.Text(c, txn("%d 个文件未提交", len(g.files))).FontSize(12).TextColor(c.Theme().TextMuted).Shrink(0)
		agentArrow(c, pal, o.gitOpen)
	}) {
		o.gitOpen = !o.gitOpen
	}
	if o.gitOpen {
		// A large checkout should not push the session list out of reach.
		ui.Column(c).MaxHeight(180).Children(func() {
			ui.Scroll(c).Children(func() {
				for _, f := range g.files {
					railLine(c, pal, f.path, f.code, false)
				}
			})
		})
	}
}

func (s *Shell) agentLink(c *ui.Context, pal *palette, v *wsView, tk *taskView, e *events.Entry, full bool) {
	o := &tk.overview
	m, word := v.subagentState(e)
	title := agentTitle(*e)
	if overviewRow(c, pal, "session:"+e.Key, tx("打开子代理 ")+title, o.child == e.Agent, func() {
		stateMark(c, pal, m)
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
			ui.Text(c, title).FontSize(13).SingleLine().Ellipsis("…").Tooltip(title)
			if full {
				if detail := agentActivity(e, taskStatus{m, word}); detail != "" {
					ui.Text(c, detail).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…")
				}
			}
		})
		ui.Text(c, tx(word)).FontSize(11.5).TextColor(c.Theme().TextMuted).Shrink(0)
		ui.Icon(c, icForward).Size(12, 12).TextColor(pal.subtle).Shrink(0)
	}) {
		o.show(e.Agent, false)
		s.overviewPicked(c, o)
	}
}

// shownAgent is the subagent the task's page shows, nil on the list of
// them, with all of them.
func shownAgent(tk *taskView) (*events.Entry, []*events.Entry) {
	agents := subagents(tk)
	for _, a := range agents {
		if a.Agent == tk.overview.child {
			return a, agents
		}
	}
	return nil, agents
}

// agentHead is the task's header while it shows its subagents: the one
// path, in the header's crumb — the folder, the main task, 子代理 — each
// parent the way back to it, then the child's name and its own state, not
// the main task's. The page under it has no second path.
func (s *Shell) agentHead(c *ui.Context, pal *palette, v *wsView, tk *taskView, h *head) {
	o := &tk.overview
	if !o.list && o.child == "" {
		return
	}
	selected, agents := shownAgent(tk)
	sep := func() { ui.Text(c, "›").FontSize(13).TextColor(pal.subtle).Shrink(0) }
	h.mark = func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			s.taskCrumb(c, pal, v)
			crumbLink(c, pal, taskTitle(tk), tx("返回主任务"), func() { o.show("", false) })
			sep()
			if selected != nil {
				crumbLink(c, pal, tx("子代理"), tx("全部子代理"), func() { o.show("", true) })
				sep()
			}
		})
	}
	if selected == nil {
		h.title, h.tip, h.status = fmt.Sprintf(tx("子代理 · %d"), len(agents)), "", nil
		return
	}
	h.title = agentTitle(*selected)
	h.tip = h.title
	h.status = func() {
		m, word := v.subagentState(selected)
		statusTag(c, pal, m, word)
	}
}

func (s *Shell) agentPage(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	o := &tk.overview
	selected, agents := shownAgent(tk)
	if selected == nil {
		scrollFading(c, pal, &o.scroll, func() {
			ui.Column(c).Padding(20, 32, 40).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Width(colW).MaxWidthPercent(100).Gap(12).Children(func() {
					for _, a := range agents {
						s.agentLink(c, pal, v, tk, a, true)
						ui.Box(c).Height(1).Background(pal.hairline)
					}
				})
			})
		})
	} else {
		s.thread(c, pal, &o.thread, &o.scroll, "agent:"+selected.Key, 20, 40, foldsOpen(tk.open), []threadRow{{key: selected.Key, draw: func() {
			ui.Column(c).Gap(12).Children(func() { s.agentTranscript(c, pal, v, tk, selected) })
		}}})
	}
	if selected != nil {
		as, qs := v.pending(tk)
		for _, a := range as {
			if a.req.SessionID == selected.Agent {
				s.approvalCard(c, pal, v, a, nil)
			}
		}
		for _, q := range qs {
			if q.req.SessionID == selected.Agent {
				s.questionCard(c, pal, v, q, nil)
			}
		}
	}
	// A child takes its orders from the main task, so its page has no box:
	// it says so where the box would be, with the way back to the one that
	// does.
	ui.Row(c).Key("agent:readonly").Shrink(0).Padding(12, 32, 16).Justify(ui.Center).Children(func() {
		ui.Row(c).Width(pal.chatW()).MaxWidthPercent(100).Gap(12).AlignItems(ui.Center).Padding(8, 16).Radius(radL).Background(pal.code).Children(func() {
			ui.Icon(c, icAgent).Size(14, 14).TextColor(pal.subtle).Shrink(0)
			ui.Text(c, tx("子代理只听主任务的安排，不能直接对话。要补充要求，回到主任务说。")).FontSize(12.5).TextColor(c.Theme().TextMuted).Grow(1).MinWidth(0)
			if smallButton(c, btnSecondary, tx("回到主任务")).Label(tx("返回主任务")).Clicked() {
				o.show("", false)
			}
		})
	})
}

// The child has no composer. Render only that session's public messages
// and calls. The launch prompt and finish notification fill missing ends.
func (s *Shell) agentTranscript(c *ui.Context, pal *palette, v *wsView, tk *taskView, a *events.Entry) {
	md := s.replyMarkdown(pal, v, tk)
	es := a.AgentEntries
	notes := commandNotes(es)
	user := func(text string) {
		ui.Row(c).Children(func() {
			ui.Spacer(c)
			chatText(c, pal, text, true).Padding(8, 16).Radius(radXL).Background(pal.userMsg).MaxWidthPercent(90)
		})
	}
	if p := strings.TrimSpace(agentPrompt(a)); p != "" && (len(es) == 0 || es[0].Kind != events.User) {
		user(p)
	}
	last := ""
	for i := 0; i < len(es); i++ {
		e := es[i]
		switch e.Kind {
		case events.User:
			user(e.Text)
		case events.Assistant:
			last = strings.TrimSpace(e.Text)
			if e.Streaming {
				markdown.Stream(c, e.Text, md)
			} else {
				markdown.View(c, e.Text, md)
			}
		case events.Notice:
			ui.Text(c, e.Text).FontSize(13).TextColor(c.Theme().TextMuted).Selectable()
		case events.Tool:
			// A run of calls stands together, as a stretch of the main
			// task's steps does.
			j := i
			for j+1 < len(es) && es[j+1].Kind == events.Tool {
				j++
			}
			run := es[i : j+1]
			ui.Column(c).Key("child-steps:" + e.Key).Gap(2).Children(func() {
				for _, e := range run {
					agentToolRow(c, pal, tk, a, e, notes[e])
				}
			})
			i = j
		}
	}
	if result := strings.TrimSpace(a.AgentResult); result != "" && result != last {
		markdown.View(c, result, md)
	}
	if len(es) == 0 {
		note := tx("这个任务没有记录中间消息。")
		if a.AgentStatus == "running" {
			note = tx("正在等待子代理返回消息…")
		}
		ui.Text(c, note).FontSize(12).TextColor(pal.subtle)
	}
}

// agentToolRow is a child's call as the main task's stepRow draws one: the
// chevron, the state in the gutter before the words, the words in the
// muted ink (the one at work in the text's), 失败 once, and a click opens
// what it was given and printed.
func agentToolRow(c *ui.Context, pal *palette, tk *taskView, a, e *events.Entry, note string) {
	t := c.Theme()
	key := "child-tool:" + a.Key + ":" + e.Key
	brief, _ := stepBrief(e)
	if brief == "" {
		brief = tx(toolVerb(e.ToolName))
	}
	open, seen := tk.open[key]
	failed := e.IsError && note == ""
	if !seen {
		open = failed
	}
	if open {
		brief = shownOutcome(e, brief)
	}
	busy := !e.Done && !e.IsError && a.AgentStatus == "running"
	row := fadeBlock(timelineRow(c).Key(key).Label(brief).Cursor(ui.CursorPointer).Focusable().Transition(fade))
	if row.Hovered() {
		row.Background(pal.hover)
	}
	row.Children(func() {
		switch {
		case failed:
			stepGutter(c, pal, gutterFail)
		case busy:
			thinkingOrb(c, pal, toolOrb(e.ToolName))
		case e.Done:
			stepGutter(c, pal, gutterDone)
		default:
			stepGutter(c, pal, gutterNone)
		}
		txt := ui.Text(c, brief).FontSize(12.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).Tooltip(brief)
		if busy {
			txt.TextColor(t.Text).FontWeight(500)
		}
		switch {
		case note != "":
			markTag(c, pal, pal.subtle, note)
		case failed && !(open && failedCommand(e)):
			markTag(c, pal, t.Danger, tx("失败"))
		}
		stepChevron(c, pal, open)
		ui.Spacer(c)
	})
	if row.Clicked() {
		tk.open[key] = !open
	}
	if !open {
		return
	}
	stepBody(c, func() {
		ui.Column(c).Gap(8).Children(func() {
			if e.Args != "" && e.Args != "{}" && toolVerb(e.ToolName) != "读取文件" {
				codeBox(c, pal, e.Args, true)
			}
			out := e.Result
			if out == "" {
				out = e.Output
			}
			if out != "" {
				codeBox(c, pal, out, true)
			} else if !e.Done {
				ui.Text(c, tx("暂无工具结果")).FontSize(12).TextColor(pal.subtle)
			}
		})
	})
}

// crumbLink is a parent on a path that goes back to it: small, in the faint
// ink of crumbs, the text's own ink under the pointer.
func crumbLink(c *ui.Context, pal *palette, text, label string, fn func()) {
	t := c.Theme()
	r := ui.Row(c).Key("crumb:" + label).Height(hitMin).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().Label(label).Tooltip(text).Shrink(1).MinWidth(0).MaxWidth(240).Transition(fade)
	ink := t.TextMuted
	if r.Hovered() {
		ink = t.Text
	}
	r.Children(func() {
		ui.Text(c, text).FontSize(13).TextColor(ink).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
	})
	if r.Clicked() {
		fn()
	}
}
