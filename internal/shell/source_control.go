package shell

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/gitops"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/linediff"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

const tabSource tabKind = "source-control"

// One panel per task or workspace home, with an independent draft for
// each open submodule. All state transitions, including replies, run under mu.
type sourcePanel struct {
	at                                               sourceLocation
	managed                                          map[string]bool
	shell                                            *Shell
	ws, dir                                          string
	parent                                           *sourcePanel
	repo                                             *gitops.Snapshot
	readOnly                                         bool
	busy, notice, failure                            string
	next                                             time.Time
	wake                                             *time.Timer
	page, message, branch, rename, filter, stashNote string
	pending                                          *gitops.Request
	prompt                                           string
	// later is the last click that came while the repository was being read,
	// run once on what the read finds.
	later           func()
	collapsed       map[string]bool
	more            map[string]int
	patchTitle, raw string
	patch           []linediff.Line
	expanded        map[string]bool
}

// newSource is the panel of a checkout of workspace ws's.
func newSource(s *Shell, ws, dir string) *sourcePanel {
	return &sourcePanel{shell: s, ws: ws, dir: dir, collapsed: map[string]bool{}, more: map[string]int{}}
}

func (s *Shell) sourceControl(c *ui.Context, pal *palette, v *wsView, tk *taskView, st *sideState) {
	if s.isRemote() {
		ui.Text(c, tx("请在仓库所在设备上操作"))
		return
	}
	dir, at := taskDir(v, tk), sourceAt(v, tk)
	p := st.source
	root := p
	for root != nil && root.parent != nil {
		root = root.parent
	}
	if root == nil || root.dir != dir || root.at != at {
		p = newSource(s, v.ws.ID, dir)
		p.at = at
		st.source = p
	}
	p.readOnly = v.ws.OwnerName() != workspace.Personal || tk != nil && s.readOnly(tk)
	if p.pending == nil && p.patchTitle == "" && p.busy == "" && time.Now().After(p.next) {
		p.refresh(nil)
	}
	key := p.page
	if p.pending != nil {
		key = "confirm"
	} else if p.patchTitle != "" {
		key = "patch"
	}
	paneBody(c, "source:"+p.dir+":"+key, 8, func() {
		if p.parent != nil && p.busy == "" && p.pending == nil {
			if smallButton(c, btnGhost, tx("返回上级仓库")).Clicked() {
				st.source = p.parent
				p.parent.next = time.Time{}
				return
			}
		}
		if p.pending != nil {
			ui.Text(c, p.prompt).FontSize(13)
			ui.Text(c, p.dir).FontSize(12).TextColor(pal.subtle)
			ui.Row(c).Gap(8).Wrap().Children(func() {
				if smallButton(c, btnSecondary, tx("取消")).Clicked() {
					p.pending = nil
					return
				}
				if smallUsableButton(c, btnDanger, fmt.Sprintf(tx("确认%s"), tx(sourceLabels[p.pending.Action])), !p.readOnly).Clicked() {
					q := *p.pending
					p.pending = nil
					q.Confirmed = true
					p.refresh(&q)
				}
			})
			return
		}
		if p.patchTitle != "" {
			if smallButton(c, btnSecondary, tx("返回列表")).Clicked() {
				p.patchTitle = ""
				p.raw = ""
				p.patch = nil
				return
			}
			ui.Text(c, p.patchTitle).FontSize(13).FontWeight(600)
			if p.raw != "" {
				ui.Text(c, p.raw).Font(pal.mono).FontSize(12)
			} else {
				s.drawDiff(c, pal, diffDraw{lines: p.patch, open: p.expanded, key: "source-patch", fold: 100})
			}
			return
		}
		if p.busy != "" {
			ui.Text(c, tx(p.busy)+"…").FontSize(12).TextColor(pal.subtle)
		}
		if p.failure != "" {
			ui.Text(c, p.failure).FontSize(12).TextColor(c.Theme().Danger)
		}
		if p.notice != "" {
			ui.Text(c, p.notice).FontSize(12).TextColor(c.Theme().Accent)
		}
		if p.repo == nil {
			if p.busy == "" && smallButton(c, btnSecondary, tx("重新读取仓库")).Clicked() {
				p.refresh(nil)
			}
			return
		}
		if p.busy != "" && p.busy != "读取仓库" {
			return
		}
		p.head(c, pal)
		if p.parent == nil && tk != nil && tk.meta.Worktree != nil && tk.meta.Worktree.Branch != p.repo.Branch {
			ui.Text(c, fmt.Sprintf(tx("合并到工作区前请切回任务分支 %s"), tk.meta.Worktree.Branch)).FontSize(12).TextColor(pal.waiting)
		}
		if p.readOnly {
			why := tx("此处只能查看仓库")
			if v.ws.OwnerName() != workspace.Personal {
				why = orgFilesManaged()
			}
			ui.Text(c, why).FontSize(12).TextColor(pal.subtle)
		}
		switch p.page {
		case "branches":
			p.branches(c, pal)
		case "stash":
			p.stashes(c, pal)
		default:
			p.changes(c, pal, st)
		}
	})
}

func (p *sourcePanel) refresh(q *gitops.Request) {
	if p.busy != "" || q != nil && p.readOnly {
		return
	}
	at, owners := p.at, p.shell.sourceOwners()
	repo, dir, child := p.repo, p.dir, p.parent != nil
	p.busy = "读取仓库"
	if q != nil {
		p.busy = sourceLabels[q.Action]
		p.failure, p.notice = "", ""
		if repo != nil {
			repo.Config = p.shell.settings.Project(p.ws).GitConfig()
		}
	}
	go func() {
		var opErr error
		if q != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			opErr = owners.execute(ctx, repo, *q)
			cancel()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		next, err := at.load(ctx, dir)
		if err == nil && child && !workspace.SamePath(next.Root, dir) {
			next = nil
			err = errors.New("子模块已不可用")
		}
		managed := owners.protected(ctx, next, "")
		p.shell.post(func() {
			p.managed = managed
			p.repo, p.busy = next, ""
			later := p.later
			p.later = nil
			if q != nil {
				if opErr != nil {
					p.failure = describe(opErr)
				} else {
					p.notice = fmt.Sprintf(tx("%s完成"), tx(sourceLabels[q.Action]))
					switch q.Action {
					case gitops.Commit, gitops.Amend:
						p.message = ""
					case gitops.Rename, gitops.Switch, gitops.Track, gitops.Create:
						p.rename, p.branch, p.page, p.filter = "", "", "", ""
					case gitops.SaveStash:
						p.stashNote = ""
					}
				}
			} else if repo == nil {
				p.failure = ""
			}
			if err != nil {
				p.failure = strings.TrimSpace(p.failure + tx("\n无法读取仓库：") + describe(err))
			}
			p.next = time.Now().Add(10 * time.Second)
			if p.wake != nil {
				p.wake.Stop()
			}
			if p.shell.Post != nil && err == nil {
				p.wake = time.AfterFunc(11*time.Second, func() { p.shell.post(func() {}) })
			}
			if later != nil && err == nil {
				later()
			}
		})
	}()
}

var sourceLabels = map[gitops.Action]string{
	gitops.Stage: "暂存", gitops.Unstage: "取消暂存", gitops.Discard: "丢弃", gitops.DiscardStaged: "丢弃已暂存改动",
	gitops.Commit: "提交", gitops.Amend: "修订提交", gitops.Switch: "切换", gitops.Create: "新建分支", gitops.Track: "跟踪远程分支",
	gitops.Rename: "重命名", gitops.Delete: "删除分支", gitops.ForceDelete: "强制删除分支",
	gitops.Fetch: "抓取", gitops.Pull: "拉取", gitops.Push: "推送", gitops.Publish: "发布分支", gitops.Sync: "同步", gitops.ForcePush: "强推",
	gitops.Rebase: "变基", gitops.Continue: "继续", gitops.Abort: "中止", gitops.SaveStash: "储藏", gitops.ApplyStash: "应用", gitops.PopStash: "弹出", gitops.DropStash: "删除储藏",
}

// afterRead keeps a click that comes while the repository is being read, as
// it is every few seconds, until the read is done; do hears what the panel
// showed when it was clicked. A later click takes its place. It reports
// whether a read was on.
func (p *sourcePanel) afterRead(do func(was *gitops.Snapshot)) bool {
	if p.busy != "读取仓库" || p.repo == nil {
		return false
	}
	was := p.repo
	p.later = func() { do(was) }
	return true
}

// stillFits reports whether a request made on was means the same on now: the
// user chose what they saw, so what changed under the click is not acted on.
func stillFits(q gitops.Request, was, now *gitops.Snapshot) bool {
	if was == nil || now == nil || was.Root != now.Root || was.Head != now.Head || was.Branch != now.Branch || was.Operation != now.Operation {
		return false
	}
	same := func(a, b []string) bool {
		return slices.Contains(a, q.Name) == slices.Contains(b, q.Name)
	}
	switch q.Action {
	case gitops.Fetch:
		return true
	case gitops.Stage, gitops.Unstage, gitops.Discard, gitops.DiscardStaged:
		at := func(list []gitops.Change, path string) (gitops.Change, bool) {
			i := slices.IndexFunc(list, func(f gitops.Change) bool { return f.Path == path })
			if i < 0 {
				return gitops.Change{}, false
			}
			return list[i], true
		}
		for _, path := range q.Paths {
			a, _ := at(was.Changes, path)
			b, ok := at(now.Changes, path)
			if !ok || a != b {
				return false
			}
		}
		return true
	case gitops.Commit, gitops.Amend, gitops.Continue, gitops.Abort, gitops.SaveStash:
		return slices.Equal(was.Changes, now.Changes)
	case gitops.ApplyStash, gitops.PopStash, gitops.DropStash:
		// A stash's name is its place in the list, which moves.
		at := func(list []gitops.Stash) int {
			return slices.IndexFunc(list, func(e gitops.Stash) bool { return e.Ref == q.Name })
		}
		i, j := at(was.Stashes), at(now.Stashes)
		return i >= 0 && j >= 0 && was.Stashes[i] == now.Stashes[j]
	case gitops.Publish:
		return now.Upstream == was.Upstream && slices.Contains(now.Remotes, q.Name)
	case gitops.Pull, gitops.Push, gitops.Sync, gitops.ForcePush:
		return now.Upstream == was.Upstream && now.PushTarget() == was.PushTarget()
	}
	return same(was.Branches, now.Branches) && same(was.RemoteBranches, now.RemoteBranches)
}

func (p *sourcePanel) request(q gitops.Request) {
	if p.readOnly || p.pending != nil {
		return
	}
	if p.afterRead(func(was *gitops.Snapshot) {
		if stillFits(q, was, p.repo) {
			p.request(q)
		} else {
			p.failure = tx("仓库刚有变化，刚才的操作没有执行，请重新选择。")
		}
	}) || p.busy != "" {
		return
	}
	if !q.Action.NeedsConfirmation() {
		p.refresh(&q)
		return
	}
	p.pending = &q
	switch q.Action {
	case gitops.Discard, gitops.DiscardStaged:
		files := strings.Join(q.Paths[:min(6, len(q.Paths))], "\n")
		if len(q.Paths) > 6 {
			files += "\n…"
		}
		p.prompt = fmt.Sprintf(tx("确定%s吗？涉及 %d 个文件，新增文件可能被永久删除。\n%s"), tx(sourceLabels[q.Action]), len(q.Paths), files)
		if q.Action == gitops.DiscardStaged {
			p.prompt += tx("\n有后续编辑的文件只取消暂存，保留工作副本。")
		}
	case gitops.Amend:
		p.prompt = fmt.Sprintf(tx("将改写最近一次提交 %s，包含全部暂存内容。留空时沿用原说明。"), p.repo.Head[:min(10, len(p.repo.Head))])
	case gitops.Rename:
		p.prompt = fmt.Sprintf(tx("将本地分支 %s 重命名为 %s，同时更新本仓库的分支配置。"), q.Name, q.NewName)
	case gitops.Track:
		p.prompt = fmt.Sprintf(tx("创建并切换到跟踪 %s 的本地分支，同时保存上游配置。"), q.Name)
	case gitops.Publish:
		p.prompt = fmt.Sprintf(tx("发布到 %s，并设置为这个分支的上游。"), q.Name+"/"+p.repo.Branch)
	case gitops.ForcePush:
		p.prompt = fmt.Sprintf(tx("将用 --force-with-lease 改写 %s 的历史。远程独有的提交可能丢失。"), p.repo.PushTarget())
	case gitops.Rebase:
		p.prompt = fmt.Sprintf(tx("将 %s 变基到 %s，重写本地提交。Git 会自动储藏并恢复已跟踪的改动。"), p.repo.Branch, q.Name)
	case gitops.Abort:
		// What comes back and what does not: the commits made before it began
		// are safe, the work done since is not.
		if p.repo.Operation == "rebase" {
			p.prompt = tx("中止变基会回到开始之前。已解决的冲突、变基期间的修改和新提交都会丢失，原来的提交还在。这一步不能撤销。")
		} else {
			p.prompt = tx("中止合并会回到合并之前。已解决的冲突和合并期间的修改都会丢失，原来的提交还在。这一步不能撤销。")
		}
	case gitops.ForceDelete:
		p.prompt = fmt.Sprintf(tx("强制删除本地分支 %s？尚未合并的提交可能丢失。"), q.Name)
	case gitops.DropStash:
		p.prompt = fmt.Sprintf(tx("删除储藏 %s？里面的改动会一起丢失。这一步不能撤销。"), q.Name)
	default:
		p.prompt = fmt.Sprintf(tx("确定%s「%s」吗？"), tx(sourceLabels[q.Action]), q.Name)
	}
}

func (p *sourcePanel) head(c *ui.Context, pal *palette) {
	r := p.repo
	name := r.Branch
	if name == "" {
		name = fmt.Sprintf(tx("分离头指针 %s"), r.Head[:min(8, len(r.Head))])
	}
	ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, icBranch).Size(14, 14).TextColor(pal.subtle)
		sourceText(c, name)
		if smallIconButton(c, pal, icReload, tx("刷新仓库")).Clicked() {
			p.failure, p.notice = "", ""
			p.refresh(nil)
		}
	})
	ui.Text(c, filepath.Base(p.dir)+" · "+p.dir).FontSize(12).SingleLine().Ellipsis("…").Tooltip(p.dir)
	if r.Scope != "." {
		ui.Text(c, tx("仅列出当前目录的改动，分支和储藏列表属于整个仓库。")).FontSize(12).TextColor(pal.subtle)
	}
	if r.Upstream != "" {
		ui.Text(c, fmt.Sprintf("%s  ↑%d  ↓%d", r.Upstream, r.Ahead, r.Behind)).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…").Tooltip(r.Upstream)
	}
	ui.Row(c).Gap(4).Children(func() {
		for _, item := range []struct{ key, label string }{{"", tx("改动")}, {"branches", tx("分支")}, {"stash", fmt.Sprintf(tx("储藏 %d"), len(r.Stashes))}} {
			level := btnGhost
			if p.page == item.key {
				level = btnSecondary
			}
			if smallButton(c, level, item.label).Clicked() {
				p.page = item.key
			}
		}
	})
}

func sourceText(c *ui.Context, label string) ui.Element {
	return ui.Text(c, label).FontSize(12).SingleLine().Ellipsis("…").MinWidth(0).Grow(1).Tooltip(label)
}
