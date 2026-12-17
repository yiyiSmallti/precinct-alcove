package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

type SpaceRow struct {
	Ref            tasks.Ref
	Project, Title string
	Info           worktree.Info
	Git            worktree.Space
	Active         time.Time
	Block, Problem string
	Linked         bool
	// Archive is set when removal first asks about a project script.
	Archive bool
	// Keep is set when the project is left out of automatic cleaning.
	Keep     bool
	parent   tasks.Ref
	children []tasks.Ref
}

func (row SpaceRow) Automatic(r SpaceRules, now time.Time) bool {
	age := now.Sub(row.Active)
	if row.Keep || row.Block != "" || row.Problem != "" || row.Linked || row.Archive || row.Active.IsZero() || age < time.Hour || row.Git.Head == "" || row.Git.Dirty || row.Git.Ignored || row.Git.Unpushed != 0 {
		return false
	}
	elapsed := func(n int) bool { return n >= 1 && n <= 3650 && age >= time.Duration(n)*24*time.Hour }
	return r.Merged && row.Git.Merged && !row.Git.Unchanged || row.Git.Unchanged && elapsed(r.UnchangedDays) || elapsed(r.InactiveDays)
}

type spaceInventory struct {
	projects []workspace.Workspace
	lists    map[string][]tasks.Task
	refs     map[string]int
	children map[tasks.Ref][]tasks.Ref
	options  Settings
}

func (a *App) spaceInventory() (spaceInventory, error) {
	ws, err := a.Workspaces.All()
	inv := spaceInventory{projects: ws, refs: map[string]int{}, children: map[tasks.Ref][]tasks.Ref{}}
	if err != nil {
		return inv, err
	}
	if inv.options, err = a.Settings(); err != nil {
		return inv, err
	}
	inv.lists, err = a.Tasks.SpaceIndex()
	if err != nil {
		return inv, err
	}
	for ws, list := range inv.lists {
		for _, t := range list {
			if t.Worktree != nil {
				inv.refs[t.Worktree.Path]++
			}
			if p := t.Placement.Parent; p.ID != "" {
				inv.children[p] = append(inv.children[p], tasks.Ref{Workspace: ws, ID: t.ID})
			}
		}
	}
	return inv, nil
}

func (a *App) spaceRow(inv spaceInventory, w workspace.Workspace, t tasks.Task) SpaceRow {
	wt := t.Worktree
	ref := tasks.Ref{Workspace: w.ID, ID: t.ID}
	row := SpaceRow{Ref: ref, Project: w.Name, Title: t.Title, Info: *wt, Active: t.UpdatedAt, parent: t.Placement.Parent, children: inv.children[ref]}
	row.Keep = inv.options.Project(w.ID).KeepCopies
	row.Linked = len(row.children) != 0 || row.parent.ID != ""
	switch {
	case w.OwnerName() != workspace.Personal || t.Source != "":
		row.Block = "由组织或插件管理"
	case inv.refs[wt.Path] != 1 || t.HandedTo != "" || t.HeldBy != "" || t.HandedFrom != "":
		row.Block = "共享或交接中的副本"
	case t.Terminal != nil && !t.Terminal.Exited:
		row.Block = "终端未退出"
	case t.Pinned:
		row.Block = "已置顶"
	case a.TaskQueued(w.ID, t.ID):
		row.Block = "正在排队"
	case !filepath.IsLocal(t.ID) || filepath.Base(t.ID) != t.ID || !ownCheckoutName(wt.Name, cmp.Or(t.Checkout, t.ID)) || wt.Branch == "" || !workspace.SamePath(wt.Path, filepath.Join(a.Layout.Worktrees(), wt.Name)):
		row.Block = "非独立任务副本"
	}
	if last, err := a.Tasks.TranscriptTime(w.ID, t.ID); err == nil && last.After(row.Active) {
		row.Active = last
	} else if err != nil && !os.IsNotExist(err) {
		row.Block = "无法核实会话活动时间"
	}
	for _, k := range a.Runtimes.Keys() {
		if k.Cwd == w.Dir && k.Worktree == wt.Name {
			row.Block = "运行时仍在使用，请先休眠"
		}
	}
	return row
}

// ownCheckoutName accepts the numbered folder a task gets when a crash left
// its first one behind. The branch is the user's to name.
func ownCheckoutName(name, id string) bool {
	if name == id {
		return true
	}
	suffix, ok := strings.CutPrefix(name, id+"-")
	n, err := strconv.Atoi(suffix)
	return ok && err == nil && n >= 2 && strconv.Itoa(n) == suffix
}

func (a *App) WorkspaceSpace(ctx context.Context) ([]SpaceRow, error) {
	return a.WorkspaceSpaceFor(ctx, "")
}

func (a *App) WorkspaceSpaceFor(ctx context.Context, wsID string) ([]SpaceRow, error) {
	inv, err := a.spaceInventory()
	if err != nil {
		return nil, err
	}
	var rows []SpaceRow
	seen := map[string]bool{}
	for _, w := range inv.projects {
		if wsID != "" && w.ID != wsID {
			continue
		}
		for _, t := range inv.lists[w.ID] {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if t.Worktree == nil || seen[t.Worktree.Path] {
				continue
			}
			seen[t.Worktree.Path] = true
			row := a.spaceRow(inv, w, t)
			root, e := worktree.Available(w.Dir)
			if e == nil {
				row.Git, e = worktree.InspectSpace(t.Worktree, root)
				row.Archive = a.hasArchive(root, t.Worktree)
			}
			if e != nil {
				row.Problem = e.Error()
			}
			for _, at := range []time.Time{t.CreatedAt, t.Placement.Visited, row.Git.Modified} {
				if at.After(row.Active) {
					row.Active = at
				}
			}
			rows = append(rows, row)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Git.Bytes > rows[j].Git.Bytes })
	return rows, nil
}

// CleanSpace takes a reviewed snapshot. Each removal independently checks
// registration, ownership, liveness, activity and the exact Git evidence.
func (a *App) CleanSpace(row SpaceRow, automatic bool) (string, error) {
	return a.CleanSpaceWithSave(row, automatic, func(del func() error) error { return del() })
}

// CleanSpaceWithSave runs the network check outside both wtMu and the
// window's transcript save lock. Serialize only the local removal.
func (a *App) CleanSpaceWithSave(row SpaceRow, automatic bool, save func(func() error) error) (string, error) {
	if automatic {
		if err := a.checkSpacePR(row); err != nil {
			return "", err
		}
	}
	var warning string
	err := save(func() error {
		var err error
		warning, err = a.cleanSpace(row, automatic)
		return err
	})
	return warning, err
}

func (a *App) cleanSpace(row SpaceRow, automatic bool) (string, error) {
	a.wtMu.Lock()
	defer a.wtMu.Unlock()
	release, err := a.spaceUse.acquire(row.Info.Path, true)
	if err != nil {
		return "", err
	}
	defer release()
	w, err := a.Workspaces.Find(row.Ref.Workspace)
	if err != nil {
		return "", err
	}
	t, err := a.checkSpaceRow(w, row)
	if err != nil {
		return "", err
	}
	if automatic {
		o, e := a.SpaceOptions()
		if e != nil {
			return "", e
		}
		if a.projectOptions(w.ID).KeepCopies || !row.Automatic(o.SpaceRules, time.Now()) {
			return "", errors.New("已不符合自动清理条件")
		}
	}
	root, err := worktree.Available(w.Dir)
	if err != nil {
		return "", err
	}
	git := row.Git
	if a.hasArchive(root, t.Worktree) {
		if automatic {
			return "", errors.New("项目有归档脚本，请手动清理并确认脚本")
		}
		if _, err := a.reviewArchive(root, t.Worktree); err != nil {
			return "", err
		}
		// Other repositories must not wait for the script. The checkout
		// stays held, its task is looked at again afterwards.
		a.wtMu.Unlock()
		git, err = a.archiveReviewed(root, row)
		a.wtMu.Lock()
		if err != nil {
			return "", err
		}
		if t, err = a.checkSpaceRow(w, row); err != nil {
			return "", err
		}
	}
	warning, err := worktree.Reclaim(t.Worktree, root, git)
	if err != nil {
		return "", err
	}
	a.clearChatFiles(t.Worktree.Dir(), w.Dir)
	if err = a.Tasks.Remove(w.ID, t.ID); err != nil {
		return warning, fmt.Errorf("副本已清理，移除任务记录失败：%w", err)
	}
	a.TasksChanged("task.removed")
	return warning, nil
}

// checkSpaceRow is the row's task, when it may still be cleaned as reviewed.
// The caller holds wtMu.
func (a *App) checkSpaceRow(w *workspace.Workspace, row SpaceRow) (tasks.Task, error) {
	inv, err := a.spaceInventory()
	if err != nil {
		return tasks.Task{}, err
	}
	t, ok := a.Tasks.Get(w.ID, row.Ref.ID)
	if !ok || t.Worktree == nil {
		return t, errors.New("副本已不存在")
	}
	fresh := a.spaceRow(inv, *w, t)
	if fresh.Block != "" {
		return t, errors.New(fresh.Block)
	}
	if !row.matches(fresh, t) {
		return t, errors.New("任务信息已变化，请刷新后再清理")
	}
	return t, nil
}

// AttachRepository uses a real child session so its executor, permissions,
// merges and diff continue to be scoped to the correct repository.
func (a *App) AttachRepository(parent tasks.Ref, wsID string) (tasks.Task, error) {
	a.wtMu.Lock()
	defer a.wtMu.Unlock()
	var child tasks.Task
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		return child, err
	}
	owner, err := a.Workspaces.Find(parent.Workspace)
	if err != nil {
		return child, err
	}
	t, ok := a.Tasks.Get(owner.ID, parent.ID)
	if !ok || owner.OwnerName() != workspace.Personal || w.OwnerName() != workspace.Personal || owner.ID == wsID || t.Source != "" || t.IsTerminal() {
		return child, errors.New("请选择另一个个人仓库")
	}
	list, err := a.Tasks.List(wsID)
	if err != nil {
		return child, err
	}
	for _, m := range list {
		if m.Placement.Parent == parent && m.Worktree != nil {
			return child, errors.New("已经挂载了这个仓库")
		}
	}
	st, err := a.Settings()
	if err != nil {
		return child, err
	}
	tier := permission.Min(st.ProjectPermission(w.ID), permission.Norm(t.Permission))
	id := "chat-" + shortRandHex(8)
	wt, err := a.PrepareWorktree(w, id)
	if err != nil {
		return child, err
	}
	now := time.Now().UTC()
	child = tasks.Task{ID: id, Title: t.Title + " · " + w.Name, Worktree: wt, Runtime: t.Runtime, Permission: tier, Placement: tasks.Placement{Parent: parent}, CreatedAt: now, UpdatedAt: now}
	if err = a.Tasks.Put(wsID, child); err != nil {
		return child, fmt.Errorf("记录失败，已保留副本 %s：%w", wt.Path, err)
	}
	a.TasksChanged("task.created")
	return child, nil
}

// Do not stop shared runtimes. Even an idle shared process may serve
// unrelated tabs. Stop only the private checkout after the turn has ended.
func (a *App) SleepTask(ref tasks.Ref) error {
	a.wtMu.Lock()
	defer a.wtMu.Unlock()
	w, err := a.Workspaces.Find(ref.Workspace)
	if err != nil {
		return err
	}
	t, ok := a.Tasks.Get(w.ID, ref.ID)
	if !ok || t.Source != "" || t.HeldBy != "" || a.TaskQueued(w.ID, t.ID) {
		return errors.New("任务暂时不能休眠")
	}
	name, key := layerPrefix+t.ID, layerUseKey(w.ID, t.ID)
	if t.Worktree != nil {
		name, key = t.Worktree.Name, t.Worktree.Path
	}
	release, err := a.spaceUse.acquire(key, true)
	if err != nil {
		return err
	}
	defer release()
	list, err := a.Tasks.List(w.ID)
	if err != nil {
		return err
	}
	for _, m := range list {
		if t.Worktree != nil && m.ID != t.ID && m.Worktree != nil && m.Worktree.Path == t.Worktree.Path {
			return nil
		}
	}
	for _, k := range a.Runtimes.Keys() {
		if k.Cwd != w.Dir || k.Worktree != name {
			continue
		}
		p := a.Runtimes.Get(k)
		if p == nil || p.Busy() || p.Pinned() {
			return errors.New("运行时仍在启动、忙碌或已固定")
		}
	}
	return a.stopWorktreeRuntimes(w, name)
}

func layerUseKey(ws, id string) string {
	return "layer\x00" + ws + "\x00" + id
}

// Hold a checkout from runtime lookup until the process is registered.
// Cleanup and sleep need exclusive use, including during remote launches.
type checkoutUse struct {
	mu    sync.Mutex
	users map[string]int // -1 for exclusive use
}

func (g *checkoutUse) acquire(path string, exclusive bool) (func(), error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.users[path] < 0 || exclusive && g.users[path] > 0 {
		return nil, errors.New("副本正在使用或清理，请稍后重试")
	}
	if g.users == nil {
		g.users = map[string]int{}
	}
	if exclusive {
		g.users[path] = -1
	} else {
		g.users[path]++
	}
	return func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.users[path] <= 1 {
			delete(g.users, path)
		} else {
			g.users[path]--
		}
	}, nil
}

// WorkspaceDiff anchors all four Git reads in the host's workspace record.
func (a *App) WorkspaceDiff(wsID string, wt *worktree.Info) (*worktree.Diff, error) {
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		return nil, err
	}
	return worktree.DiffLinked(wt, w.Dir)
}
