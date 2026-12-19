package app

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// Panel tasks (task_source): what plugins pushed onto the task panel. The
// host keeps them in memory only — the plugin is the source of truth and
// re-pushes everything after a restart; the panel never applies an edit
// locally, it forwards it (onTaskEdit) and waits for the next upsert.

// maxPluginTasks bounds how many panel tasks one plugin may push.
const maxPluginTasks = 500

// DefaultTaskEditTimeout is how long the panel waits for the next upsert
// after an accepted edit before saying the engine has not confirmed it.
const DefaultTaskEditTimeout = 30 * time.Second

// PanelTask is one task on the panel, with where it came from and how the
// last edit went.
type PanelTask struct {
	sidecar.PanelTask
	Plugin string `json:"plugin"`
	// Session is the conversation an orchestration worker does the task in.
	Session string `json:"session,omitempty"`
	// Offline is set while the pushing sidecar is not running; the panel
	// greys the task and labels it 来源离线.
	Offline bool `json:"offline"`
	// PendingEdit is set after an edit the plugin accepted (已提交，等待采纳)
	// until the next upsert of the task.
	PendingEdit bool `json:"pendingEdit,omitempty"`
	// EditTimedOut is set when no upsert followed an accepted edit in time
	// (引擎尚未确认这项改动).
	EditTimedOut bool `json:"editTimedOut,omitempty"`
	// EditRefused is why the plugin did not forward the last edit (未采纳).
	EditRefused string `json:"editRefused,omitempty"`
	// Restored is set on a task read back from disk after a restart (ADR
	// 0017), until its plugin pushes again: 等待插件确认.
	Restored bool `json:"restored,omitempty"`
	// UpdatedAt is when the task last changed state, title or detail, as
	// the board's time column says it; a push that changes none of them
	// keeps it.
	UpdatedAt time.Time `json:"updatedAt,omitzero"`
	// Deps are an orchestration task's dependencies, for this device's
	// board only.
	Deps *OrchDeps `json:"-"`
	// BotReviewing is set while the main bot reads the plan of a task
	// waiting for 开工 (主 Bot 代审): it does not wait on the person yet.
	BotReviewing bool `json:"botReviewing,omitempty"`
}

type panelState struct {
	mu     sync.Mutex
	byPlug map[string]map[string]*PanelTask // plugin -> id -> task
	// moved keeps, across a plugin's restart, when each of its tasks last
	// changed: the new process pushes them again unchanged.
	moved map[string]panelMoved
	// reviewing are the tasks (plugin, id) whose plan the main bot is
	// reading for 开工, reviewed the plans it read (startreview.go).
	reviewing, reviewed map[string]bool
}

type panelMoved struct {
	task sidecar.PanelTask
	at   time.Time
}

func invalidParams(format string, args ...any) error {
	return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: fmt.Sprintf(format, args...)}
}

// upsertTask is the sidecars' tasks.upsert. A fresh upsert is the engine's
// answer to whatever edit was pending, so the feedback markers go with the
// replaced task.
func (a *App) upsertTask(plugin string, t sidecar.PanelTask) error {
	review := a.startReviewFor(plugin, t)
	a.panel.mu.Lock()
	if a.panel.byPlug == nil {
		a.panel.byPlug = map[string]map[string]*PanelTask{}
	}
	m := a.panel.byPlug[plugin]
	if m == nil {
		m = map[string]*PanelTask{}
		a.panel.byPlug[plugin] = m
	}
	if t.ParentID != "" && m[t.ParentID] == nil {
		a.panel.mu.Unlock()
		return invalidParams("父任务 %q 不是这个插件推的", t.ParentID)
	}
	if m[t.ID] == nil && len(m) >= maxPluginTasks {
		a.panel.mu.Unlock()
		return invalidParams("一个插件最多推 %d 个任务", maxPluginTasks)
	}
	old := m[t.ID]
	at := time.Now()
	if prev := a.panel.moved[plugin+"\x00"+t.ID]; old == nil && !prev.at.IsZero() {
		old = &PanelTask{PanelTask: prev.task, UpdatedAt: prev.at}
	}
	if old != nil && old.State == t.State && old.Title == t.Title && old.Detail == t.Detail && !old.UpdatedAt.IsZero() {
		at = old.UpdatedAt
	}
	m[t.ID] = &PanelTask{PanelTask: t, Plugin: plugin, UpdatedAt: at}
	// A task come to wait for 开工 goes to the main bot first; the person
	// hears of it only if the bot does not start it.
	reviewing := review != nil && a.claimStartReview(review)
	a.panel.mu.Unlock()
	a.savePanel()
	a.panelChanged()
	if reviewing {
		go a.runStartReview(review)
		return nil
	}
	if old != nil && t.ParentID == "" {
		a.alertTransition(plugin, t.ID, old.State, t.State)
	}
	return nil
}

// removeTask is the sidecars' tasks.remove; removing a parent removes its
// children.
func (a *App) removeTask(plugin, id string) error {
	a.panel.mu.Lock()
	m := a.panel.byPlug[plugin]
	if m != nil {
		removePanelTree(m, id)
		if len(m) == 0 {
			delete(a.panel.byPlug, plugin)
		}
	}
	a.panel.mu.Unlock()
	a.savePanel()
	a.panelChanged()
	return nil
}

func removePanelTree(m map[string]*PanelTask, id string) {
	delete(m, id)
	for cid, c := range m {
		if c.ParentID == id {
			removePanelTree(m, cid)
		}
	}
}

// dropPluginTasks forgets everything a plugin pushed, at its handshake: the
// new process re-pushes what still exists.
func (a *App) dropPluginTasks(plugin string) {
	a.panel.mu.Lock()
	tasks, had := a.panel.byPlug[plugin]
	for id, t := range tasks {
		if a.panel.moved == nil {
			a.panel.moved = map[string]panelMoved{}
		}
		a.panel.moved[plugin+"\x00"+id] = panelMoved{t.PanelTask, t.UpdatedAt}
	}
	delete(a.panel.byPlug, plugin)
	a.panel.mu.Unlock()
	if had {
		a.savePanel()
		a.panelChanged()
	}
}

// PanelTasks lists every pushed task for the panel: by plugin, parents
// before their children, siblings by order.
func (a *App) PanelTasks() []PanelTask {
	a.panel.mu.Lock()
	var out []PanelTask
	plugins := make([]string, 0, len(a.panel.byPlug))
	for name := range a.panel.byPlug {
		plugins = append(plugins, name)
	}
	sort.Strings(plugins)
	for _, name := range plugins {
		m := a.panel.byPlug[name]
		seen := map[string]bool{}
		var emit func(parent string, depth int)
		emit = func(parent string, depth int) {
			if depth > 32 {
				return // a cycle in the plugin's parent ids
			}
			var kids []*PanelTask
			for _, t := range m {
				if t.ParentID == parent && !seen[t.ID] {
					kids = append(kids, t)
				}
			}
			sort.SliceStable(kids, func(i, j int) bool {
				if kids[i].Order != kids[j].Order {
					return kids[i].Order < kids[j].Order
				}
				return kids[i].ID < kids[j].ID
			})
			for _, t := range kids {
				seen[t.ID] = true
				out = append(out, *t)
				emit(t.ID, depth+1)
			}
		}
		emit("", 0)
		// Orphans (a cycle, or a removed parent): visible rather than
		// hiding the plugin's data.
		var rest []string
		for id := range m {
			if !seen[id] {
				rest = append(rest, id)
			}
		}
		sort.Strings(rest)
		for _, id := range rest {
			out = append(out, *m[id])
		}
	}
	a.panel.mu.Unlock()
	a.panel.mu.Lock()
	for i := range out {
		out[i].BotReviewing = a.panel.reviewing[out[i].Plugin+"\x00"+out[i].ID]
	}
	a.panel.mu.Unlock()
	for i := range out {
		st, ok := a.Sidecars.Status(out[i].Plugin)
		out[i].Offline = !ok || st.State != sidecar.Running
	}
	// Workspace cards are kept by the host itself (ADR 0012 design 3).
	return append(append(out, a.boardPanelTasks()...), a.orchestrationPanelTasks()...)
}

func (a *App) panelChanged() {
	// Other devices show the panel too (ADR 0019 决定 1).
	a.broadcastStateChanged("panel")
	if a.OnPanelTasks != nil {
		a.OnPanelTasks()
	}
}

// EditPanelTask forwards a panel action or plan edit to the pushing plugin
// (onTaskEdit). The panel never applies it locally: after an accepted edit
// the task is marked 已提交，等待采纳 until the plugin's next upsert.
func (a *App) EditPanelTask(ctx context.Context, plugin, id string, change map[string]any) error {
	if plugin == BoardPlugin {
		action, _ := change["action"].(string)
		text, _ := change["text"].(string)
		_, err := a.CardAction(ctx, mesh.CardUpdateRequest{ID: id, Action: action, Text: text})
		return err
	}
	if plugin == OrchestrationPlugin {
		return a.editOrchestration(id, change)
	}
	a.panel.mu.Lock()
	t := a.panel.byPlug[plugin][id]
	a.panel.mu.Unlock()
	if t == nil {
		return fmt.Errorf("任务 %q 不在面板上", id)
	}
	res, err := a.Sidecars.TaskEdit(ctx, plugin, id, change)
	a.panel.mu.Lock()
	cur := a.panel.byPlug[plugin][id]
	if cur != nil {
		switch {
		case err != nil:
			cur.EditRefused = err.Error()
		case res.Accepted && cur != t:
			// The plugin upserted the task before answering: that upsert
			// already confirmed the edit.
		case res.Accepted:
			cur.PendingEdit = true
			cur.EditTimedOut = false
			cur.EditRefused = ""
			timeout := a.cfg.TaskEditTimeout
			if timeout == 0 {
				timeout = DefaultTaskEditTimeout
			}
			time.AfterFunc(timeout, func() {
				a.panel.mu.Lock()
				c2 := a.panel.byPlug[plugin][id]
				if c2 != nil && c2.PendingEdit {
					c2.PendingEdit = false
					c2.EditTimedOut = true
				}
				a.panel.mu.Unlock()
				a.panelChanged()
			})
		default:
			cur.EditRefused = res.Reason
		}
	}
	a.panel.mu.Unlock()
	a.panelChanged()
	return err
}
