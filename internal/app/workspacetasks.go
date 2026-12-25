package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/sandbox"
)

// Workspace tasks (task.start, workspace_task capability): a plugin asks to
// run a task in one of the user's own workspaces, e.g. the daily assistant
// handing off work that needs files or commands. Alcove asks the user, who
// picks an existing workspace or declines. Eligible personal bots can
// instead receive a new empty folder chosen by the host. An agreed task
// runs as the plugin's session task-<id> there, on the workspace's own
// model and rules, and from then on the plugin may prompt and cancel that
// one session (a grant), as it may in workspaces it owns. The session id
// carries the plugin (TaskSessionID), so two plugins' tasks of the same id
// never share a conversation.

// maxTaskGrants bounds the grants kept; the oldest go first.
const maxTaskGrants = 200

// TaskGrant is one task the user let a plugin run in a workspace of theirs.
type TaskGrant struct {
	Bot        string    `json:"bot,omitempty"`
	ReviewCard string    `json:"reviewCard,omitempty"`
	Plugin     string    `json:"plugin"`
	Workspace  string    `json:"workspace"`
	Session    string    `json:"session"`
	Runtime    string    `json:"runtime,omitempty"`
	At         time.Time `json:"at"`
	// Unstarted is set until the task's first prompt was taken: a start
	// that failed is tried again when the plugin asks again, without
	// asking the user again.
	Unstarted bool `json:"unstarted,omitempty"`
	// Dedicated is inherited only when a subtask reuses a host-created folder.
	Dedicated bool `json:"dedicated,omitempty"`
	Isolated  bool `json:"isolated,omitempty"`
	// Worktree is the worktree name the task asked for; "" none. Its
	// identity is (plugin, workspace, name): a later task.start naming it
	// again reuses WorktreeInfo.
	Worktree     string         `json:"worktree,omitempty"`
	WorktreeInfo *worktree.Info `json:"worktreeInfo,omitempty"`
	// Permission is the task's tier (ADR 0018); "" is the default.
	Permission string `json:"permission,omitempty"`
}

// TaskSessionID is the session a plugin's task id runs as: task-<plugin
// tag>-<id>, the tag a short hash of the plugin's name.
func TaskSessionID(plugin, id string) string {
	sum := sha256.Sum256([]byte(plugin))
	return "task-" + hex.EncodeToString(sum[:4]) + "-" + id
}

// taskOf reports whether session is one of plugin's tasks, by its id.
func taskOf(plugin, session string) bool {
	return strings.HasPrefix(session, TaskSessionID(plugin, ""))
}

func (a *App) loadGrants() {
	a.grantsMu.Lock()
	defer a.grantsMu.Unlock()
	if a.grants != nil {
		return
	}
	a.grants = []TaskGrant{}
	b, err := os.ReadFile(a.Layout.TaskGrants())
	if err != nil {
		return
	}
	if err := json.Unmarshal(b, &a.grants); err != nil {
		a.pluginLog("host", "warn", "reading the workspace task grants: "+err.Error())
		a.grants = []TaskGrant{}
	}
}

// grantFor returns plugin's grant for session, if any.
func (a *App) grantFor(plugin, session string) (TaskGrant, bool) {
	a.loadGrants()
	a.grantsMu.Lock()
	defer a.grantsMu.Unlock()
	for _, g := range a.grants {
		if g.Plugin == plugin && g.Session == session {
			return g, true
		}
	}
	return TaskGrant{}, false
}

// addGrant records g, replacing an earlier grant of the same session.
func (a *App) addGrant(g TaskGrant) error {
	a.loadGrants()
	a.grantsMu.Lock()
	defer a.grantsMu.Unlock()
	kept := a.grants[:0]
	for _, o := range a.grants {
		if o.Plugin != g.Plugin || o.Session != g.Session {
			kept = append(kept, o)
		}
	}
	a.grants = append(kept, g)
	limit := a.cfg.TaskGrants
	if limit <= 0 {
		limit = maxTaskGrants
	}
	if n := len(a.grants) - limit; n > 0 {
		a.grants = a.grants[n:]
	}
	return a.saveGrantsLocked()
}

func (a *App) saveGrantsLocked() error {
	b, err := json.MarshalIndent(a.grants, "", " ")
	if err != nil {
		return err
	}
	return fsutil.WriteFile(a.Layout.TaskGrants(), b, 0o600)
}

// SessionSource is the plugin that started a session of a workspace: the
// workspace's owner for its task- sessions, or the plugin the user let run
// that task there; "" for the user's own.
func (a *App) SessionSource(wsID, ownerName, session string) string {
	if !pluginSessionID.MatchString(session) {
		return ""
	}
	if ownerName != workspace.Personal {
		return ownerName
	}
	a.loadGrants()
	a.grantsMu.Lock()
	defer a.grantsMu.Unlock()
	for _, g := range a.grants {
		if g.Workspace == wsID && g.Session == session {
			return g.Plugin
		}
	}
	return ""
}

// worktreeName is what a task.start worktree name must look like.
var worktreeName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// issueBranch is the branch shape of a code Issue.
var issueBranch = regexp.MustCompile(`^issue-[A-Za-z0-9._-]{1,64}$`)

// pluginSlug makes a plugin name one safe path element.
func pluginSlug(plugin string) string {
	r := strings.NewReplacer("@", "", "/", "-", "\\", "-", ":", "-")
	return r.Replace(plugin)
}

// checkTaskShape checks a task.start's worktree, branch and base, here and
// on a device a task is handed to.
func checkTaskShape(req sidecar.TaskRequest) error {
	if req.Worktree != "" && !worktreeName.MatchString(req.Worktree) {
		return invalidParams("分支名由小写字母、数字和连字符组成，不超过 64 字")
	}
	if req.Branch != "" && !issueBranch.MatchString(req.Branch) {
		return invalidParams("branch 必须是 issue- 开头的分支名")
	}
	switch req.Base {
	case "", baseHead:
	case baseRemoteDefault:
		if req.Worktree == "" {
			return invalidParams("base remote-default 要和分支一起用")
		}
	default:
		return invalidParams("base 只能是 head 或 remote-default")
	}
	return nil
}

// Only a locally authored bot may start unbound personal work in a
// fresh folder. This never grants a plugin access to an existing project.
// Explicit workspace choices, card routing and task-tree reuse take priority.
func (a *App) freshBotProject(plugin string, r sidecar.TaskRequest, runtime string) bool {
	if plugin != dailyBrain || r.Origin != "daily" || r.Bot == "" || r.Bot == bots.IndexID || isOrgBot(r.Bot) ||
		r.WorkspaceID != "" || (r.Device != "" && r.Device != a.Identity.ID) || r.ReviewCard != "" || r.CardID != "" ||
		r.ReuseOf != "" || r.LayerFrom != "" || r.Base == baseRemoteDefault || r.Branch != "" ||
		strings.HasPrefix(r.ID, "from.") || a.Bots == nil || !filepath.IsAbs(a.ScratchDir()) {
		return false
	}
	b, ok := a.localBot(r.Bot)
	return ok && b.Home == a.Identity.ID && b.Source == bots.SourceSelf && b.Hands.Workspaces == "bound" &&
		slices.Contains(b.Hands.Executors, runtime)
}

// botProjectBaseName is the cleaned folder name of a bot project.
func botProjectBaseName(title string) string {
	name := strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`/\:*?"<>|`, r) {
			return '-'
		}
		return r
	}, title))
	if name == "" || name == "." || name == ".." || name == Scratch {
		name = "新任务"
	}
	if chars := []rune(name); len(chars) > 40 {
		name = string(chars[:40])
	}
	return name
}

// botProjectCandidate is base, or base N for the Nth (N > 1) duplicate.
func botProjectCandidate(base string, n int) string {
	if n <= 1 {
		return base
	}
	return fmt.Sprintf("%s %d", base, n)
}

// dropBotProject removes a folder made for a project whose workspace record
// could not be written: nothing is left behind. A folder that already was a
// workspace (ErrTaken) is never passed here.
func (a *App) dropBotProject(dir string) {
	_ = os.Remove(dir) // only while still empty: never a file someone put there
}

func (a *App) createBotProject(ctx context.Context, title string, isolation *workspace.Isolation) (*workspace.Workspace, error) {
	parent := a.ScratchDir()
	if !filepath.IsAbs(parent) {
		return nil, errors.New("未配置可用的工作区根目录")
	}
	base := botProjectBaseName(title)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return nil, err
	}
	// Mkdir is the occupancy check: an existing folder, file or symlink is
	// never opened or followed, just skipped for the next numbered name.
	for n := 1; ; n++ {
		name := botProjectCandidate(base, n)
		dir := filepath.Join(parent, name)
		if err := os.Mkdir(dir, 0o700); err != nil {
			if errors.Is(err, os.ErrExist) {
				continue
			}
			return nil, err
		}
		w, err := a.createWorkspace(ctx, name, dir, isolation)
		if err != nil {
			if !errors.Is(err, workspace.ErrTaken) {
				a.dropBotProject(dir)
			}
			return nil, err
		}
		return w, nil
	}
}

// startTask is the sidecars' task.start.
func (a *App) startTask(ctx context.Context, plugin string, req sidecar.TaskRequest) (sidecar.TaskStart, error) {
	sid := TaskSessionID(plugin, req.ID)
	if !pluginSessionID.MatchString(sid) {
		return sidecar.TaskStart{}, fmt.Errorf("%w: a task id may hold letters, digits and . _ : - only", sidecar.ErrNotPermitted)
	}
	// Decide before dispatch, card routing or a reusable grant can select a
	// shared directory. Only the same task id may resume an isolated project.
	var isolation *workspace.Isolation
	if plugin == dailyBrain && req.Bot != "" && req.Bot != bots.IndexID && !isOrgBot(req.Bot) && a.Bots != nil {
		b, err := a.Bots.Get(req.Bot)
		if err != nil {
			return sidecar.TaskStart{}, err
		}
		if b.Hands.Workspaces == bots.WorkspaceIsolated {
			if b.Source != bots.SourceSelf || b.Home != a.Identity.ID || a.ownBotsOff(b) || req.Origin != "daily" ||
				(req.Device != "" && req.Device != a.Identity.ID) || req.CardID != "" || req.WorkspaceID != "" || strings.HasPrefix(req.ID, "from.") ||
				req.Branch != "" || req.Base == baseRemoteDefault {
				return sidecar.TaskStart{Reason: "隔离任务只能在本机新建独立工作区"}, nil
			}
			if !slices.Contains(b.Hands.Executors, alrt.KindIndex) || (req.Executor != "" && req.Executor != alrt.KindIndex) {
				return sidecar.TaskStart{Reason: "隔离任务需要内置执行者"}, nil
			}
			if err := sandbox.CheckTaskSandbox(); err != nil {
				return sidecar.TaskStart{}, err
			}
			isolation = &workspace.Isolation{Bot: b.ID, Session: sid}
			req.Executor, req.ReuseOf, req.LayerFrom, req.Worktree = alrt.KindIndex, "", "", ""
		}
	}
	// Another device of the user's runs it (ADR 0019 决定 3); the executor
	// and the tier are that device's to check.
	if req.Device != "" && req.Device != a.Identity.ID {
		if err := checkTaskShape(req); err != nil {
			return sidecar.TaskStart{}, err
		}
		return a.dispatchStart(ctx, plugin, req, sid)
	}
	if req.CardID != "" {
		if req.Worktree != "" && !worktreeName.MatchString(req.Worktree) {
			return sidecar.TaskStart{}, invalidParams("分支名由小写字母、数字和连字符组成，不超过 64 字")
		}
		return a.cardTaskStart(ctx, plugin, req) // on the device of the card's workspace (codecards.go)
	}
	// The executor must exist before anything is asked: never downgrade.
	rtKind := a.DefaultRuntimeFor(req.Origin)
	if req.Executor != "" {
		kind := alrt.NormalizeKind(req.Executor)
		if kind != alrt.KindIndex {
			if _, ok := a.Runtimes.Provider(kind); !ok {
				return sidecar.TaskStart{Reason: fmt.Sprintf("执行者 %s 未登记", req.Executor)}, nil
			}
		}
		rtKind = kind
	}
	if err := checkTaskShape(req); err != nil {
		return sidecar.TaskStart{}, err
	}
	// The tier only narrows (ADR 0018 决定 3): a plugin's task runs at most at
	// the user's default for new tasks, the tier its requester works at.
	tier, why := a.taskPermission(req.Permission)
	if why != "" {
		return sidecar.TaskStart{Reason: why}, nil
	}
	fresh := isolation != nil || a.freshBotProject(plugin, req, rtKind)
	if fresh {
		// Concurrent retries of a single ticket must see its first grant.
		done := make(chan struct{})
		if pending, loaded := a.botStarts.LoadOrStore(sid, done); loaded {
			select {
			case <-ctx.Done():
				return sidecar.TaskStart{}, ctx.Err()
			case <-pending.(chan struct{}):
				if g, ok := a.grantFor(plugin, sid); ok && !g.Unstarted && g.Bot == req.Bot && g.Isolated == (isolation != nil) {
					return grantStart(g, sid), nil
				}
				return sidecar.TaskStart{}, errors.New("同一任务尚未启动成功，请重试")
			}
		}
		defer func() { a.botStarts.Delete(sid); close(done) }()
	}
	// Asked again after the plugin restarted: the answer stands, and a
	// start that failed is tried again.
	if g, ok := a.grantFor(plugin, sid); ok {
		if isolation != nil || g.Isolated {
			w, err := a.Workspaces.Find(g.Workspace)
			if err != nil || !g.Isolated || g.Bot != req.Bot || w.Isolation == nil || w.Isolation.Bot != req.Bot || w.Isolation.Session != sid {
				return sidecar.TaskStart{}, errors.New("任务与隔离工作区不匹配，已停止")
			}
		}
		if g.Unstarted {
			a.wtMu.Lock()
			err := a.recordGrantedTask(g, req.Title)
			a.wtMu.Unlock()
			if err != nil {
				return sidecar.TaskStart{}, err
			}
			return a.firstPrompt(ctx, g, req.Prompt)
		}
		return grantStart(g, sid), nil
	}
	// The owner runs tasks in its own attached workspace without a
	// confirmation (ADR 0008 决定 8), under the org rules evaluated now.
	ws := ""
	mode := taskPersonal
	if req.WorkspaceID != "" {
		if ow, err := a.Workspaces.Find(req.WorkspaceID); err == nil && ow.OwnerName() == plugin {
			if reason := a.orgStartCheck(ctx, ow, rtKind); reason != "" {
				return sidecar.TaskStart{Reason: reason}, nil
			}
			ws, mode = req.WorkspaceID, taskOrgOwner
		} else {
			return sidecar.TaskStart{Reason: "workspaceId 不是这个插件的组织工作区"}, nil
		}
	}
	// reuseOf: a task of this plugin's the user let run, its workspace
	// still there, lends its workspace without asking again (sub-Tickets
	// reuse the first confirmation). One whose executor never started
	// lends it too: the user agreed to the workspace, not to the executor.
	if ws == "" && req.ReuseOf != "" {
		if g2, ok := a.grantFor(plugin, TaskSessionID(plugin, req.ReuseOf)); ok {
			if g2.Isolated {
				return sidecar.TaskStart{Reason: "不能复用其他任务的隔离工作区"}, nil
			}
			if w, err := a.Workspaces.Find(g2.Workspace); err == nil && !w.Missing() {
				ws = g2.Workspace
				if g2.Dedicated {
					if req.Base == baseRemoteDefault || req.Branch != "" {
						return sidecar.TaskStart{Reason: "独立文件夹不能用作代码仓库的分支"}, nil
					}
					mode = taskDedicated
					tier = permission.Min(tier, permission.Norm(g2.Permission))
				}
			}
		}
	}
	if ws == "" && fresh {
		w, err := a.createBotProject(ctx, req.Title, isolation)
		if err != nil {
			return sidecar.TaskStart{}, fmt.Errorf("新建 Bot 工作区：%w", err)
		}
		ws, mode = w.ID, taskDedicated
	}
	if ws == "" {
		if made := a.cardMadeProject(ctx, plugin, req, rtKind); made != "" {
			ws, mode = made, taskDedicated
		}
	}
	if ws == "" {
		if a.cfg.ConfirmTask == nil {
			return sidecar.TaskStart{Reason: "this Alcove cannot ask the user"}, nil
		}
		var ok bool
		ws, ok = a.confirmDispatch(ctx, plugin, req, rtKind, tier)
		if !ok {
			reason := "the user declined"
			if ctx.Err() != nil {
				reason = "the request was withdrawn"
			}
			return sidecar.TaskStart{Reason: reason}, nil
		}
	}
	return a.startIn(ctx, plugin, req, sid, rtKind, tier, ws, mode)
}

type taskWorkspaceMode int

const (
	taskPersonal  taskWorkspaceMode = iota // an existing, user-approved project
	taskOrgOwner                           // the plugin owns the attached project
	taskDedicated                          // an independent folder created by Alcove
)

func (a *App) startIn(ctx context.Context, plugin string, req sidecar.TaskRequest, sid, rtKind, tier, ws string, mode taskWorkspaceMode) (sidecar.TaskStart, error) {
	w, err := a.Workspaces.Find(ws)
	if err != nil {
		return sidecar.TaskStart{}, err
	}
	if mode != taskOrgOwner && w.OwnerName() != workspace.Personal {
		return sidecar.TaskStart{}, errors.New("tasks run only in the user's own workspaces")
	}
	if iso := w.Isolation; iso != nil && (mode != taskDedicated || iso.Session != sid || iso.Bot != req.Bot || plugin != dailyBrain || rtKind != alrt.KindIndex) {
		return sidecar.TaskStart{}, errors.New("不能使用其他任务的隔离工作区")
	}
	if mode == taskDedicated {
		// Never check out a repository containing the default projects folder.
		req.Worktree = ""
		tier = permission.Min(tier, permission.Workspace)
	}
	tier = a.projectTier(ws, tier)
	now := time.Now().UTC()
	g := TaskGrant{Plugin: plugin, Workspace: ws, Session: sid, Runtime: rtKind, At: now, Unstarted: true, Dedicated: mode == taskDedicated, Isolated: w.Isolation != nil, Worktree: req.Worktree, Permission: tier}
	if mode != taskOrgOwner && plugin == dailyBrain && req.Origin == "daily" && !strings.HasPrefix(req.ID, "from.") {
		g.Bot, g.ReviewCard = req.Bot, req.ReviewCard
	}
	// wtMu covers lookup, creation and recording together: two concurrent
	// task.starts of one (plugin, workspace, name) must not both miss in
	// the grants and race for one branch.
	a.wtMu.Lock()
	if req.Worktree != "" {
		wtInfo, werr := a.taskWorktreeFor(ctx, w, plugin, req.Worktree, req.Branch, req.Base)
		if werr != nil {
			a.wtMu.Unlock()
			return sidecar.TaskStart{Reason: werr.Error()}, nil
		}
		g.WorktreeInfo = wtInfo
	}
	if err := a.addGrant(g); err != nil {
		a.wtMu.Unlock()
		return sidecar.TaskStart{}, fmt.Errorf("recording the task: %w", err)
	}
	err = a.recordGrantedTask(g, req.Title)
	a.wtMu.Unlock()
	if err != nil {
		return sidecar.TaskStart{}, err
	}
	if g.Bot != "" {
		a.TasksChanged("task.created")
	}
	if req.LayerFrom != "" && req.Worktree == "" {
		// Only a task of this plugin's in the same workspace.
		from := TaskSessionID(plugin, req.LayerFrom)
		if g2, ok := a.grantFor(plugin, from); ok && g2.Workspace == ws {
			a.Layers.Carry(ws, sid, from)
		}
	}
	return a.firstPrompt(ctx, g, req.Prompt)
}

// A failed disk write can leave an unstarted grant without its task. Save
// the worktree reference before the first prompt, including on a retry.
func (a *App) recordGrantedTask(g TaskGrant, title string) error {
	if t, ok := a.Tasks.Get(g.Workspace, g.Session); ok {
		// Listed already (the shell adds an agreed task right away), maybe
		// without its worktree: fill it in, or the first prompt refuses
		// the task as deleted.
		if t.Worktree != nil || g.WorktreeInfo == nil {
			return nil
		}
		t.Worktree = g.WorktreeInfo
		if err := a.Tasks.Put(g.Workspace, t); err != nil {
			return fmt.Errorf("recording the task: %w", err)
		}
		return nil
	}
	t := tasks.Task{ID: g.Session, Title: title, Source: g.Plugin, Runtime: alrt.NormalizeKind(g.Runtime), Worktree: g.WorktreeInfo, Permission: g.Permission, CreatedAt: g.At, UpdatedAt: g.At}
	if err := a.Tasks.Put(g.Workspace, t); err != nil {
		return fmt.Errorf("recording the task: %w", err)
	}
	return nil
}

// grantStart is task.start's answer for an accepted grant.
func grantStart(g TaskGrant, sid string) sidecar.TaskStart {
	out := sidecar.TaskStart{Accepted: true, WorkspaceID: g.Workspace, SessionID: sid}
	if g.WorktreeInfo != nil {
		out.WorktreePath = g.WorktreeInfo.Path
		out.Branch = g.WorktreeInfo.Branch
		out.BaseSHA = g.WorktreeInfo.Base
	}
	return out
}

// The bases of a task.start worktree.
const (
	baseHead          = "head"
	baseRemoteDefault = "remote-default"
)

// taskWorktreeFor creates or reuses the worktree (plugin, workspace, name)
// of a task.start, under a.wtMu. Reuse is by the grants file: a later task
// of the same worktree continues the earlier one's work — unless the
// worktree is gone from disk (deleted or discarded), then a fresh one is
// created. A workspace that cannot grow worktrees (not a git repository,
// no git) yields (nil, nil): the task runs in the workspace dir and is
// queued instead. A creation failure in a usable repository is an error:
// the task must not run unisolated.
func (a *App) taskWorktreeFor(ctx context.Context, w *workspace.Workspace, plugin, name, issue, base string) (*worktree.Info, error) {
	previous := a.PanelTaskWorktree(plugin, w.ID, name)
	if previous != nil {
		st, err := os.Stat(previous.Path)
		switch {
		case err == nil && st.IsDir():
			return previous, nil
		case err == nil:
			return nil, fmt.Errorf("worktree path is not a directory: %s", previous.Path)
		case !errors.Is(err, os.ErrNotExist):
			return nil, err
		}
	}
	root, err := worktree.Available(w.Dir)
	if err != nil {
		if base == baseRemoteDefault {
			// A coding task needs a repository (ADR 0011 决定 3): say why
			// rather than run it in the plain folder.
			return nil, fmt.Errorf("工作区「%s」%v，编码任务只在 git 仓库里做", w.Name, err)
		}
		return nil, nil
	}
	at := "HEAD"
	if base == baseRemoteDefault {
		// The remote's default branch, so the pull request carries none of
		// the workspace's unpushed changes; HEAD only without a remote.
		sha, rerr := a.remoteBase(ctx, w, root)
		switch {
		case rerr == nil:
			at = sha
		case errors.Is(rerr, worktree.ErrNoRemote):
		default:
			return nil, rerr
		}
	}
	pathName := pluginSlug(plugin) + "--" + name
	branch := "alcove/" + pathName
	if issue != "" {
		// A code Issue's branch stays alcove/issue-…, so the cloister
		// plugin can push it as issue-… later; still under refs/heads/alcove.
		branch = "alcove/" + issue
	}
	if previous != nil && previous.Branch == branch {
		if restored, err := worktree.RestoreMissing(root, previous); err != nil || restored {
			return previous, err
		}
	}
	settings, err := a.Settings()
	if err != nil {
		return nil, err
	}
	parent, err := a.worktreeParent(root, settings.Git)
	if err != nil {
		return nil, err
	}
	info, err := worktree.CreateAt(root, filepath.Join(parent, w.ID), pathName, branch, at)
	if err != nil {
		return nil, fmt.Errorf("creating worktree %s: %w", name, err)
	}
	if rel, err := worktree.Rel(root, w.Dir); err == nil {
		info.Rel = rel
	}
	// A fresh checkout is new work: it must not inherit the pull request an
	// earlier checkout of the same name was published to.
	if err := a.delivery.forget(plugin, w.ID, name); err != nil {
		a.pluginLog("host", "warn", "forgetting the published branch of "+name+": "+err.Error())
	}
	return info, nil
}

// remoteBase fetches origin of the repository at root, workspace w's, and
// returns its default branch's commit. An organisation workspace's
// repository is fetched by the plugin that owns it (code_delivery op fetch):
// git here has no credential for the organisation's Gitea, and the member's
// stays in that plugin. A plugin from before the op, which refuses it as an
// unknown request, leaves the fetch to git here, as before; any other
// failure or refusal is the task's error, never a fall back to HEAD.
func (a *App) remoteBase(ctx context.Context, w *workspace.Workspace, root string) (string, error) {
	owner := w.OwnerName()
	if owner == workspace.Personal || !a.pluginHas(owner, codeDeliveryCap) {
		sha, _, err := worktree.RemoteBase(root)
		return sha, err
	}
	var out struct {
		OK     bool   `json:"ok"`
		Branch string `json:"branch"`
		Reason string `json:"reason"`
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	err := a.Sidecars.CodeDelivery(cctx, owner, orgDeliveryParams{Op: "fetch", WorkspaceID: w.ID, Worktree: root}, &out)
	var old *jsonrpc.Error
	switch {
	case errors.As(err, &old) && (old.Code == jsonrpc.CodeInvalidParams || old.Code == jsonrpc.CodeMethodNotFound):
		a.pluginLog("host", "info", owner+" does not fetch for coding tasks ("+old.Message+"); fetching "+w.Name+" here")
		sha, _, err := worktree.RemoteBase(root)
		return sha, err
	case errors.Is(err, sidecar.ErrNotRunning):
		return "", fmt.Errorf("认领工作区「%s」的插件 %s 没在运行，取不到远端的默认分支", w.Name, owner)
	case err != nil:
		return "", fmt.Errorf("%s 取远端的默认分支：%w", owner, err)
	case !out.OK:
		return "", fmt.Errorf("%s 没能取到远端的默认分支：%s", owner, out.Reason)
	}
	return worktree.RemoteBaseAt(root, out.Branch)
}

// runtimeTitle is the name users know a runtime kind by.
func (a *App) runtimeTitle(kind string) string {
	switch alrt.NormalizeKind(kind) {
	case alrt.KindIndex:
		return "内置执行者"
	case "dsh":
		return "内置执行者"
	}
	for _, p := range a.Runtimes.Providers() {
		if p.Kind == kind && p.Title != "" {
			return p.Title
		}
	}
	return kind
}

// whyNotReady is err for the user: of an executor that never came up, what it
// wrote last and how it ended.
func whyNotReady(err error) string {
	var nr *alrt.NotReady
	if !errors.As(err, &nr) {
		return err.Error()
	}
	why := strings.TrimSpace(nr.Stderr)
	switch {
	case nr.ExitCode < 0 && why == "":
		return "一直没有响应"
	case nr.ExitCode < 0:
		return "一直没有响应，最后的输出是 " + why
	case why == "":
		return fmt.Sprintf("一启动就退出了（退出码 %d）", nr.ExitCode)
	}
	return fmt.Sprintf("%s（退出码 %d）", why, nr.ExitCode)
}

// firstPrompt sends a granted task its prompt and records that it started.
func (a *App) firstPrompt(ctx context.Context, g TaskGrant, prompt string) (sidecar.TaskStart, error) {
	// A new project contains no copy of the bot. Resolve bundled tools
	// against its installation, keeping normal permission checks in force.
	if g.Isolated {
		prompt += "\n\n本任务在独立沙盒中运行，文件写在当前工作区内。只能只读使用此助手自带的技能和脚本，无法访问历史任务、其他项目或共享工具。需要预览或截图时，用 render_html 打开工作区相对路径的 HTML，指定宽高、点击步骤和 PNG 输出路径。页面依赖请放在工作区内。"
	}
	if !g.Isolated && g.Dedicated && g.Plugin == dailyBrain && g.Bot != "" && !isOrgBot(g.Bot) && a.Bots != nil {
		if b, ok := a.localBot(g.Bot); ok && b.Source == bots.SourceSelf && b.Home == a.Identity.ID {
			dir := filepath.Join(b.Dir, "scripts")
			if info, err := os.Lstat(dir); err == nil && info.IsDir() {
				prompt += fmt.Sprintf("\n\n本次助手随附的 scripts/ 位于 %q。按需从此处调用，项目文件写在本次工作区内。", dir)
			}
		}
	}
	// The plugin's request may end with the user's answer; the prompt is
	// Alcove's to finish.
	if _, err := a.promptForPlugin(context.WithoutCancel(ctx), g.Plugin, g.Workspace, g.Session, prompt); err != nil {
		// The daily plugin shows this to the user, and leaves the executor
		// named in 「」 out of those it offers instead.
		return sidecar.TaskStart{}, fmt.Errorf("执行者「%s」没有启动：%s", a.runtimeTitle(g.Runtime), whyNotReady(err))
	}
	g.Unstarted = false
	if err := a.addGrant(g); err != nil {
		a.pluginLog(g.Plugin, "warn", "recording that task "+g.Session+" started: "+err.Error())
	}
	if g.Plugin == dailyBrain && g.ReviewCard != "" {
		a.botsChanged() // the card may have been shown before its session existed
	}
	return grantStart(g, g.Session), nil
}

// grantState is the workspace task grants kept on App.
type grantState struct {
	botStarts sync.Map // session -> chan struct{}, while creating a fresh bot task
	// grants are the workspace tasks the user agreed to (task.start),
	// loaded on first use.
	grantsMu sync.Mutex
	choices  map[dispatchGroup]*dispatchChoice
	// wtMu serializes worktree lookup+creation+grant recording of
	// task.start, so two concurrent same-name tasks share one worktree.
	wtMu   sync.Mutex
	grants []TaskGrant
}
