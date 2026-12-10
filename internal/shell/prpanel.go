package shell

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// How often the side panel reads the session's pull request again: soon
// while its checks run, seldom once it is merged or closed.
const (
	prEveryPending = 20 * time.Second
	prEveryOpen    = time.Minute
	prEveryNone    = time.Minute
	prEveryDone    = 10 * time.Minute
)

// prState is what the panel knows of a session's pull request: the one it
// is linked to (App.SessionPRLink, read once), and the latest read of it,
// every every; err is why that read failed. dir is the folder a command
// pushed from when that is not the task's own; scanned is how far the
// conversation was read for such a command, by entry key (entries move as
// a call's arguments stop streaming). wake redraws when the next read is
// due, so a session nobody touches still refreshes.
type prState struct {
	linkRead bool
	linkURL  string
	linkNum  int
	dir      string
	// pushed is set once a command of the session sent a branch: a task that
	// pushed is the one whose pull request the panel reads, not the
	// workspace's own branch.
	pushed  bool
	scanned int
	seen    string // the key of the entry scanned last
	pr      *forge.PR
	at      time.Time
	busy    bool
	err     string
	every   time.Duration
	wake    *time.Timer
}

// prLocal reports whether the session's pull request is this computer's to
// read: a task's here, a local terminal session's, or one the resident host
// on this computer runs. Another device's session is not.
func (s *Shell) prLocal(tk *taskView) bool {
	if tk.isTerminal() {
		return tk.term != nil || s.showsHost()
	}
	return !s.isRemote() || s.showsHost()
}

// prDir is the folder the session's pull request is looked up in: the one a
// command pushed from, else the task's own (its worktree, or the workspace
// folder), a local terminal session's, or one the resident host on this
// computer runs; "" for another device's session.
func (s *Shell) prDir(v *wsView, tk *taskView) string {
	if !s.prLocal(tk) {
		return ""
	}
	if tk.pr.dir != "" {
		return tk.pr.dir
	}
	if !tk.isTerminal() {
		// A workspace's branch is not the task's: only a task that sent a
		// branch or opened a pull request there, or one in a worktree of its
		// own, has a pull request to read rather than the workspace's.
		if tk.meta.Worktree == nil && !tk.pr.pushed && tk.pr.linkURL == "" {
			return ""
		}
		return taskDir(v, tk)
	}
	if tk.term != nil && tk.term.dir != "" {
		return tk.term.dir
	}
	return terminalDir(v, tk)
}

var (
	// prPush is a command that sends a branch, prCreate one that opens a
	// pull request with gh, and prURL the pull request link it prints. Only
	// git push and git -C <dir> push send a branch: git stash push does not,
	// nor does any other subcommand that happens to be called push.
	prPush   = regexp.MustCompile(`\bgit(?:\s+-C\s+(?:"[^"]*"|'[^']*'|\S+))?\s+push\b`)
	prCreate = regexp.MustCompile(`\bgh\b.*\bpr\s+create\b`)
	prURL    = regexp.MustCompile(`https?://\S+/(?:pulls?)/\d+`)
)

// prCommands reads the task's tool calls it has not read yet for the folder
// a push came from and for the pull request gh opened: a push has the panel
// read that folder's pull request again, and gh pr create links the task to
// the one it printed. A terminal session's commands are not read: its
// branch's pull request is looked up as it is.
func (s *Shell) prCommands(v *wsView, tk *taskView) {
	if tk.isTerminal() || !s.prLocal(tk) {
		return
	}
	p := &tk.pr
	es := tk.session.Entries
	if p.scanned > 0 && (p.scanned > len(es) || es[p.scanned-1].Key != p.seen) {
		p.scanned, p.seen = 0, "" // the entries before it moved: read them again
	}
	for ; p.scanned < len(es); p.scanned++ {
		e := es[p.scanned]
		p.seen = e.Key
		if e.Kind != events.Tool || !e.Done || e.IsError {
			continue
		}
		cmd := firstString(e.Args, "command", "cmd")
		if cmd == "" {
			continue
		}
		switch {
		case prCreate.MatchString(cmd):
			// The folder it ran in, and the link it printed.
			if url := prURL.FindString(e.Result); url != "" && forge.NumberOf(url) > 0 {
				s.linkPR(v, tk, prCommandDir(taskDir(v, tk), cmd), url, forge.NumberOf(url))
			}
		case prPush.MatchString(cmd):
			// The branch is the folder's own: the panel reads the pull
			// request of the folder the push ran in.
			p.pushed = true
			if dir := prCommandDir(taskDir(v, tk), cmd); dir != p.dir {
				p.dir, p.at = dir, time.Time{}
			}
		}
	}
}

// prCommandDir is the folder a command pushes or opens a pull request in,
// when it cd's into another checkout first (or names one with git -C): ""
// when it runs in the task's own folder.
func prCommandDir(base, cmd string) string {
	dir := base
	for _, seg := range strings.FieldsFunc(cmd, func(r rune) bool { return r == '&' || r == ';' || r == '|' || r == '\n' }) {
		fields := strings.Fields(seg)
		for i, f := range fields {
			switch {
			case f == "cd" && i+1 < len(fields):
				dir = absIn(dir, strings.Trim(fields[i+1], `"'`))
			case f == "-C" && i > 0 && fields[i-1] == "git" && i+1 < len(fields):
				dir = absIn(dir, strings.Trim(fields[i+1], `"'`))
			}
		}
		if prPush.MatchString(seg) || prCreate.MatchString(seg) {
			break
		}
	}
	if dir == "" || filepath.Clean(dir) == filepath.Clean(base) {
		return ""
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return ""
	}
	return dir
}

// linkPR links the task to the pull request a command opened, and has the
// panel read it at once.
func (s *Shell) linkPR(v *wsView, tk *taskView, dir, url string, num int) {
	p := &tk.pr
	if p.linkURL == url {
		if dir != "" {
			p.dir = dir
		}
		return
	}
	p.dir, p.linkRead, p.linkURL, p.linkNum = dir, true, url, num
	p.at = time.Time{}
	ws, id := v.ws.ID, tk.meta.ID
	go func() {
		if err := s.App.LinkSessionPR(ws, id, url, num); err != nil {
			s.post(func() { p.err = "无法保存任务和 PR 的关联：" + describe(err) })
		}
	}()
}

// prLink is the number of the pull request the session is linked to, 0
// when none is.
func (s *Shell) prLink(v *wsView, tk *taskView) int {
	p := &tk.pr
	if !p.linkRead {
		p.linkURL, p.linkNum = s.App.SessionPRLink(v.ws.ID, tk.meta.ID)
		p.linkRead = true
	}
	return p.linkNum
}

// refreshPR reads the pull request of the session's branch in the
// background, and links the session to it the first time it is found: the
// session then keeps it once the branch is merged and gone.
func (s *Shell) refreshPR(v *wsView, tk *taskView) {
	p := &tk.pr
	s.prLink(v, tk)
	s.prCommands(v, tk)
	dir := s.prDir(v, tk)
	if dir == "" {
		return
	}
	every := p.every
	if every == 0 {
		every = prEveryNone
	}
	if p.busy || (!p.at.IsZero() && time.Since(p.at) < every) {
		return
	}
	p.busy = true
	ws, id, known := v.ws.ID, tk.meta.ID, p.linkURL
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		pr, err := s.App.SessionPullRequest(ctx, ws, dir, known)
		cancel()
		var linkErr error
		linked := err == nil && pr != nil && pr.URL != "" && pr.URL != known
		if linked {
			linkErr = s.App.LinkSessionPR(ws, id, pr.URL, pr.Number)
		}
		s.post(func() {
			p.busy, p.at = false, time.Now()
			switch {
			case err != nil:
				p.err, p.every = describe(err), prEveryOpen
			case pr == nil:
				p.pr, p.err, p.every = nil, "", prEveryNone
			default:
				p.pr, p.err = pr, ""
				switch {
				case pr.State != "open":
					p.every = prEveryDone
				case pr.ChecksState() == "pending":
					p.every = prEveryPending
				default:
					p.every = prEveryOpen
				}
			}
			if linked {
				if linkErr != nil {
					p.err = "无法保存会话和 PR 的关联：" + describe(linkErr)
				} else {
					p.linkURL, p.linkNum = pr.URL, pr.Number
				}
			}
			if p.wake != nil {
				p.wake.Stop()
			}
			p.wake = time.AfterFunc(p.every+time.Second, func() { s.post(func() {}) })
		})
	}()
}

// prPanel is the side panel of a task: its pull request (when there is one)
// over the files it works in, so a file can be previewed right beside the
// conversation. A page whose panel is folded, or that the file preview takes,
// keeps body across the window.
func (s *Shell) prPanel(c *ui.Context, pal *palette, v *wsView, tk *taskView, body func()) {
	s.refreshPR(v, tk)
	if !s.homePanelShown(v) {
		body()
		return
	}
	hasPR := tk.pr.pr != nil || tk.pr.err != ""
	ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(body)
		if !hasPR {
			s.filesPanel(c, pal, v, taskDir(v, tk), false)
			return
		}
		dir := taskDir(v, tk)
		if dir == "" {
			dir = v.ws.Dir
		}
		ui.Column(c).Key("pr-panel").Width(homePanelW).Shrink(0).BorderWidth(0, 0, 0, 1).BorderColor(pal.hairline).Children(func() {
			s.prCard(c, pal, v, tk)
			ui.Column(c).Grow(1).MinHeight(0).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
				cardHead(c, pal, icFolder, "文件", func() {
					if iconButton(c, pal, icReload, "刷新文件", false).Size(26, 26).Clicked() {
						s.panels.dirs = nil
					}
					if s.Reveal != nil && iconButton(c, pal, icOpen, "在文件夹中显示", false).Size(26, 26).Clicked() {
						go s.Reveal(dir)
					}
				})
				ui.Scroll(c).Grow(1).Children(func() {
					ui.Column(c).Padding(6).Children(func() { s.dirRows(c, pal, v.ws.ID, dir, 0) })
				})
			})
		})
	})
}

// prShown reports whether the panel has anything to say: the pull request,
// or for a terminal session why it could not be read. A task's page takes no
// room while there is neither.
func prShown(tk *taskView) bool {
	// A read that failed says so in the section, for any task: a task that
	// pushed and could not be read is not the same as one with no request.
	return tk.pr.pr != nil || tk.pr.err != ""
}

// prStateWord is a pull request's state as the panel words it, and its mark.
func prStateWord(pr *forge.PR) (mark, string) {
	switch {
	case pr.State == "merged":
		return markDone, "已合并"
	case pr.State == "closed":
		return markRest, "已关闭"
	case pr.Draft:
		return markRest, "草稿"
	case pr.Mergeable == "conflicting":
		return markFail, "有冲突"
	case pr.Review == "changes_requested":
		return markWait, "要求修改"
	case pr.ChecksState() == "failure":
		return markFail, "检查未通过"
	case pr.ChecksState() == "pending":
		return markRun, "检查中"
	case pr.Review == "approved":
		return markDone, "已批准，可合并"
	case pr.Mergeable == "mergeable":
		return markDone, "可以合并"
	}
	return markRun, "待评审"
}

func checkMark(state string) mark {
	switch state {
	case "success":
		return markDone
	case "failure":
		return markFail
	case "skipped":
		return markRest
	}
	return markRun
}

// prCard is the side panel's 拉取请求: the session's pull request, whether
// it merges, its checks and its comments; nothing while the session's
// branch has none.
func (s *Shell) prCard(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	p := &tk.pr
	s.refreshPR(v, tk)
	pr := p.pr
	if pr == nil && p.err == "" {
		return
	}
	t := c.Theme()
	title := "拉取请求"
	if pr != nil && pr.Number > 0 {
		title = fmt.Sprintf("拉取请求 #%d", pr.Number)
	}
	cardHead(c, pal, icBranch, title, func() {
		if iconButton(c, pal, icReload, "刷新拉取请求", false).Size(26, 26).Clicked() && !p.busy {
			p.at = time.Time{}
		}
		if pr != nil && pr.URL != "" && iconButton(c, pal, icOpen, "在浏览器打开", false).Size(26, 26).Clicked() {
			go openURL(pr.URL)
		}
	})
	ui.Column(c).Key("pr-card").MaxHeight(320).Children(func() {
		ui.Scroll(c).Children(func() {
			ui.Column(c).Padding(10, 14, 12).Gap(10).Children(func() {
				if p.err != "" {
					ui.Text(c, "读取失败："+p.err).FontSize(12).TextColor(t.Danger).LineHeight(1.45).Selectable()
				}
				if pr == nil {
					return
				}
				ui.Text(c, pr.Title).FontSize(13).FontWeight(600).LineHeight(1.4).MaxLines(2).Ellipsis("…").Selectable()
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					m, word := prStateWord(pr)
					statusTag(c, pal, m, word)
					where := pr.Branch
					if pr.Base != "" {
						where += " → " + pr.Base
					}
					ui.Text(c, where).FontSize(11.5).Font(pal.mono).TextColor(pal.subtle).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				})
				switch {
				case pr.State == "merged" && !pr.MergedAt.IsZero():
					ui.Text(c, "合并于 "+when(pr.MergedAt)).FontSize(12).TextColor(t.TextMuted)
				case pr.State == "closed" && !pr.ClosedAt.IsZero():
					ui.Text(c, "关闭于 "+when(pr.ClosedAt)+"，没有合并").FontSize(12).TextColor(t.TextMuted)
				}
				if len(pr.Checks) > 0 {
					ui.Text(c, fmt.Sprintf("检查 %d/%d 通过", pr.Passed(), len(pr.Checks))).FontSize(11.5).FontWeight(600).TextColor(pal.subtle)
					ui.Column(c).Gap(2).Children(func() {
						for i, ck := range pr.Checks {
							r := ui.Row(c).Key(fmt.Sprintf("check:%d", i)).Height(24).Gap(8).Padding(0, 6).AlignItems(ui.Center).Radius(6).Label(ck.Name)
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
				ui.Text(c, fmt.Sprintf("评论（%d）", len(pr.Comments))).FontSize(11.5).FontWeight(600).TextColor(pal.subtle)
				if len(pr.Comments) == 0 {
					ui.Text(c, "还没有评论").FontSize(12).TextColor(pal.subtle)
				}
				for _, cm := range pr.Comments {
					ui.Column(c).Key("comment:"+cm.ID).Gap(3).Padding(7, 9).Radius(8).Background(pal.selected).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, cm.Author).FontSize(12).FontWeight(600).SingleLine().Shrink(0)
							switch cm.Review {
							case "approved":
								markTag(c, pal, pal.done, "批准")
							case "changes_requested":
								markTag(c, pal, pal.waiting, "要求修改")
							}
							if cm.Path != "" {
								ui.Text(c, cm.Path).FontSize(11).Font(pal.mono).TextColor(pal.subtle).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
							}
							ui.Spacer(c)
							if !cm.At.IsZero() {
								ui.Text(c, when(cm.At)).FontSize(11).TextColor(pal.subtle).Shrink(0)
							}
						})
						if cm.Body != "" {
							ui.Text(c, clip(cm.Body, 1200)).FontSize(12).LineHeight(1.45).MaxLines(6).Ellipsis("…").Selectable()
						}
					})
				}
			})
		})
	})
}
