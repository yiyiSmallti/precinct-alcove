package app

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// Executors' permission tiers (ADR 0018). A task carries its tier; its
// runtime runs at it, a process of its own when it is not the default, with
// ALCOVE_PERMISSION set for the adapter. The tier only ever narrows: an
// organization's cap (PRECINCT_PERMISSION_MAX from the owner's launch hook)
// and a read-only period bound it, and an executor that cannot keep to it
// runs at the nearest stricter tier it can.

// PermissionEnv is the variable that tells an adapter its tier.
const PermissionEnv = "ALCOVE_PERMISSION"

type permissionKey struct{}

// withPermission has the runtime opened under ctx run at tier.
func withPermission(ctx context.Context, tier string) context.Context {
	if tier == "" {
		return ctx
	}
	return context.WithValue(ctx, permissionKey{}, tier)
}

func permissionFrom(ctx context.Context) string {
	t, _ := ctx.Value(permissionKey{}).(string)
	return t
}

// pstackPlugin is the package of the method a coding task's executor
// follows (ADR 0011).
const pstackPlugin = "@precinct/pstack"

type codingTaskKey struct{}

// withCodingTask marks a launch as a coding task's executor's, or the brain
// of a bot that gives out coding work (givesOutCode), which gets pstack's
// skills whatever the profile.
func withCodingTask(ctx context.Context) context.Context {
	return context.WithValue(ctx, codingTaskKey{}, true)
}

func codingTask(ctx context.Context) bool {
	v, _ := ctx.Value(codingTaskKey{}).(bool)
	return v
}

// givesOutCode reports whether the bot whose folder dir is gives out coding
// work: its hands run executors (each a coding task, see withTask) or, as
// Loom, it gives cards to 编码. Its brain then gets pstack as those executors do,
// so the owner can ask it for /poteto-mode; the organisation's bots count
// too, 编码's instance there among them.
func (a *App) givesOutCode(dir string) bool {
	if a.Bots == nil {
		return false
	}
	list, _ := a.Bots.List()
	list = append(list, a.orgLocalBots(a.botPolicy())...)
	dir = filepath.Clean(dir)
	for _, b := range list {
		if b.Dir != "" && filepath.Clean(b.Dir) == dir {
			return len(b.Hands.Executors) > 0 || b.CanAssign("code")
		}
	}
	return false
}

// withTask carries a task's permission tier and coding-task flag onto the
// runtime launch context.
func withTask(ctx context.Context, task *tasks.Task) context.Context {
	if task == nil {
		return ctx
	}
	ctx = withModelPick(withPermission(ctx, task.Permission), task.Model)
	if task.GitAction != "" {
		ctx = context.WithValue(ctx, gitModelKey{}, BotModel{Credential: task.GitCredential, Model: task.GitModel})
	}
	if task.Source == dailyBrain || strings.HasPrefix(task.Source, "bot:") || strings.HasPrefix(task.Source, handPluginPrefix) {
		ctx = context.WithValue(ctx, botExecutorKey{}, true)
	}
	if strings.HasPrefix(task.Source, handPluginPrefix) || task.Source == "bot:code" {
		ctx = withCodingTask(ctx)
	}
	return ctx
}

// effectivePermission is the tier a launch runs at: the one asked for,
// bounded by the organization's cap, and fitted to what the executor
// keeps to (readOnly: under ALCOVE_READ_ONLY; declared: its other tiers).
func effectivePermission(want, orgMax string, readOnly bool, declared []string, title string) (string, error) {
	tier := permission.Min(want, orgMax)
	got, ok := permission.Fit(tier, func(t string) bool {
		return t == permission.ReadOnly && readOnly || slices.Contains(declared, t)
	})
	if !ok {
		return "", fmt.Errorf("执行者 %s 做不到「%s」，没有拉起", title, permission.Labels[tier])
	}
	return got, nil
}

// RuntimePermission is the tier the runtime with id runs its tasks at, ""
// when no such runtime runs. An Index runtime runs each task at its own
// mode: see IndexMode.
func (a *App) RuntimePermission(id string) string {
	for _, info := range a.Runtimes.List() {
		if info.ID == id {
			return permission.Norm(info.Key.Permission)
		}
	}
	return ""
}

// runtimeProcess is the running runtime with id, or nil.
func (a *App) runtimeProcess(id string) *alrt.Process {
	for _, info := range a.Runtimes.List() {
		if info.ID == id {
			return a.Runtimes.Get(info.Key)
		}
	}
	return nil
}

// IndexMode is the mode an Index task asking for want runs at on the
// runtime with id: want within the organization's cap that runtime was
// launched under.
func (a *App) IndexMode(runtimeID, want string) string {
	if p := a.runtimeProcess(runtimeID); p != nil {
		return permission.Min(want, p.Spec.PermissionMax)
	}
	return permission.Norm(want)
}

// taskMode is the permission mode p's session sid runs at: the task's,
// for an Index runtime; "" (leave it be) for other runtimes, which run at
// their process's tier, and for sessions with no task record.
func (a *App) taskMode(p *alrt.Process, wsID, sid string) string {
	if alrt.NormalizeKind(p.Spec.Kind) != alrt.KindIndex {
		return ""
	}
	if t, ok := a.Tasks.Get(wsID, sid); ok {
		return permission.Norm(t.Permission)
	}
	return ""
}

// promptTask sends text to a task's session on p, with the task's mode
// for an Index session: the runtime always has the mode the task has now,
// whoever sends the prompt.
func (a *App) promptTask(ctx context.Context, p *alrt.Process, wsID, sid, text string) (string, error) {
	return a.promptTaskFrom(ctx, p, wsID, sid, text, "")
}

// promptTaskFrom is promptTask for text plugin sends ("" for the user's):
// its message comes back as the plugin's (plugin_sends.go).
func (a *App) promptTaskFrom(ctx context.Context, p *alrt.Process, wsID, sid, text, plugin string) (string, error) {
	prompt, sent := a.RebuiltPrompt(wsID, sid, text)
	forget := func() {}
	if plugin != "" {
		forget = a.sends.expect(sid, prompt, plugin)
	}
	id, err := p.PromptMode(ctx, sid, prompt, a.taskMode(p, wsID, sid))
	if err != nil {
		forget()
		return id, err
	}
	sent()
	return id, nil
}

// taskModeEvent keeps an Index task's saved mode in step with a switch
// Index made itself (a plan approved, session/permission-mode): every later
// prompt carries the task's mode, so a stale one would put the session back
// in plan mode. The app does it, not the window: a headless host has none.
func (a *App) taskModeEvent(runtimeID string, e alrt.Event) {
	if e.Method != "session.event" {
		return
	}
	var env struct {
		SessionID string `json:"sessionId"`
		Event     struct {
			Type string `json:"type"`
			Data struct {
				Mode string `json:"mode"`
			} `json:"data"`
		} `json:"event"`
	}
	if json.Unmarshal(e.Params, &env) != nil || env.Event.Type != "session/permission-mode" {
		return
	}
	mode := env.Event.Data.Mode
	if mode != permission.Norm(mode) {
		return
	}
	wsID := a.RuntimeWorkspace(runtimeID)
	if wsID == "" {
		return
	}
	mu := a.taskModeLock(wsID, env.SessionID)
	mu.Lock()
	defer mu.Unlock()
	t, ok := a.Tasks.Get(wsID, env.SessionID)
	if !ok || t.Terminal != nil {
		return
	}
	if mode == permission.Workspace {
		mode = ""
	}
	if t.Permission == mode {
		return
	}
	t.Permission, t.UpdatedAt = mode, time.Now().UTC()
	if err := a.Tasks.Put(wsID, t); err != nil {
		a.pluginLog("host", "warn", fmt.Sprintf("saving task %s's mode after a plan approved: %v", t.ID, err))
		return
	}
	if a.cfg.TaskChanged != nil {
		a.cfg.TaskChanged(wsID, t.ID)
	}
	a.TasksChanged("task.permission")
}

// SetSessionMode switches an Index task's session on the runtime with id
// to mode now, mid-turn included; nothing to do when that runtime is gone
// (the next prompt carries the mode) or is not Index.
func (a *App) SetSessionMode(ctx context.Context, runtimeID, sid, mode string) error {
	p := a.runtimeProcess(runtimeID)
	if p == nil || alrt.NormalizeKind(p.Spec.Kind) != alrt.KindIndex {
		return nil
	}
	return p.SetPermissionMode(ctx, sid, permission.Norm(mode))
}

// taskModeLock is the lock another device's change of a task's mode holds
// while it saves the mode and sends it to the session, so its sends go out
// in the order of its saves; a switch Index made itself is saved under it.
func (a *App) taskModeLock(wsID, taskID string) *sync.Mutex {
	mu, _ := a.modeLocks.LoadOrStore(wsID+"\x00"+taskID, new(sync.Mutex))
	return mu.(*sync.Mutex)
}

// permissionOfKey is k's tier.
func permissionOfKey(k alrt.Key) string { return permission.Norm(k.Permission) }

// DefaultPermission is the tier new tasks get: Settings.DefaultPermission.
func (a *App) DefaultPermission() string {
	st, _ := a.Settings()
	return permission.Norm(st.DefaultPermission)
}

// DefaultPermissionIn is the tier a new task in workspace id gets.
func (a *App) DefaultPermissionIn(id string) string {
	st, _ := a.Settings()
	return st.ProjectPermission(id)
}

// taskPermission is the tier of a plugin's task.start asking for want: the
// default when it names none; why it is refused when it asks for more than
// the default, the tier of the user's own conversations it came from.
func (a *App) taskPermission(want string) (tier, why string) {
	def := a.DefaultPermission()
	if want == "" {
		return def, ""
	}
	if want != permission.Norm(want) {
		return "", fmt.Sprintf("permission %q 不是 %s 之一", want, strings.Join(permission.Tiers, "、"))
	}
	if permission.Stricter(def, want) {
		return "", fmt.Sprintf("插件发起的任务不能比你的默认权限更宽：要「%s」，默认是「%s」。要放宽，到 设置 › 权限 调高「新任务的默认权限」后再试", permission.Labels[want], permission.Labels[def])
	}
	return want, ""
}
