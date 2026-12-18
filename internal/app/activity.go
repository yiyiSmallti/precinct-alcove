package app

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/activity"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// activityState is 新完成's feed (internal/core/activity). Its lines are
// read and unread by the task's own Unread flag, as the sidebar's are.
type activityState struct {
	activityOnce  sync.Once
	activityStore *activity.Store
	activityMu    sync.Mutex
	onActivity    func()
}

// ActivityItem is a line of the feed with its read state.
type ActivityItem struct {
	activity.Entry
	Unread bool `json:"unread"`
}

// Activity is the feed's store.
func (a *App) Activity() *activity.Store {
	a.activityOnce.Do(func() {
		a.activityStore = &activity.Store{Path: filepath.Join(a.Layout.Root, "activity.json")}
	})
	return a.activityStore
}

// SetActivityHandler is the window's hook for a change another device made
// to the feed or to what is read: it reads both again.
func (a *App) SetActivityHandler(f func()) {
	a.activityMu.Lock()
	a.onActivity = f
	a.activityMu.Unlock()
}

// ActivityChanged tells other devices, and the window when another device
// made the change, that the feed or a task's read state changed.
func (a *App) ActivityChanged(fromRemote bool) {
	if fromRemote {
		a.activityMu.Lock()
		f := a.onActivity
		a.activityMu.Unlock()
		if f != nil {
			f()
		}
	}
	a.TasksChanged("activity")
}

// taskUnread reads the Unread flags of the workspaces list names.
func (a *App) taskUnread(list []activity.Entry) func(ws, task string) bool {
	flags := map[[2]string]bool{}
	read := map[string]bool{}
	return func(ws, task string) bool {
		if !read[ws] {
			read[ws] = true
			if ts, err := a.Tasks.List(ws); err == nil {
				for _, t := range ts {
					flags[[2]string{ws, t.ID}] = t.Unread
				}
			}
		}
		return flags[[2]string{ws, task}]
	}
}

// ActivityItems is the feed, newest first, each line with its read state.
func (a *App) ActivityItems() ([]ActivityItem, error) {
	list, err := a.Activity().List()
	if err != nil {
		return nil, err
	}
	unread := activity.Unread(list, a.taskUnread(list))
	out := make([]ActivityItem, len(list))
	for i, e := range list {
		out[i] = ActivityItem{Entry: e, Unread: unread[i]}
	}
	return out, nil
}

// ReadActivity marks a task read, as opening it does.
func (a *App) ReadActivity(ws, task string) error {
	return a.Tasks.SetUnread(ws, task, false)
}

// ReadAllActivity marks every task with an unread line read.
func (a *App) ReadAllActivity() error {
	items, err := a.ActivityItems()
	if err != nil {
		return err
	}
	for _, it := range items {
		if it.Unread {
			if err := a.ReadActivity(it.Workspace, it.Task); err != nil {
				return err
			}
		}
	}
	return nil
}

// ClearActivity clears lines by id. A cleared line that was its task's
// unread news is read too, so no older turn of it turns unread instead.
func (a *App) ClearActivity(ids []string) error {
	items, err := a.ActivityItems()
	if err != nil {
		return err
	}
	drop := map[string]bool{}
	for _, id := range ids {
		drop[id] = true
	}
	for _, it := range items {
		if drop[it.ID] && it.Unread {
			if err := a.ReadActivity(it.Workspace, it.Task); err != nil {
				return err
			}
		}
	}
	return a.Activity().Remove(func(e activity.Entry) bool { return drop[e.ID] })
}

// ClearReadActivity clears every line already read.
func (a *App) ClearReadActivity() error {
	items, err := a.ActivityItems()
	if err != nil {
		return err
	}
	drop := map[string]bool{}
	for _, it := range items {
		if !it.Unread {
			drop[it.ID] = true
		}
	}
	return a.Activity().Remove(func(e activity.Entry) bool { return drop[e.ID] })
}

// handleActivityRequest serves remote.activity.* (mobile/remote-tools.md).
func (a *App) handleActivityRequest(_ context.Context, peer mesh.TrustedPeer, method string, raw json.RawMessage) (any, bool, error) {
	switch method {
	case mesh.MethodActivityList, mesh.MethodActivityRead, mesh.MethodActivityClear:
	default:
		return nil, false, nil
	}
	if peer.Role != mesh.RoleFull && (peer.Role != mesh.RoleReadOnly || !mesh.IsReadOnlyMethod(method)) {
		return nil, true, errMobileRole
	}
	var r mesh.ActivityRequest
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, true, err
		}
	}
	if method == mesh.MethodActivityList {
		items, err := a.ActivityItems()
		if items == nil {
			items = []ActivityItem{}
		}
		return mobileResult{"entries": items}, true, err
	}
	var err error
	switch {
	case method == mesh.MethodActivityRead && r.All:
		err = a.ReadAllActivity()
	case method == mesh.MethodActivityRead:
		if r.WorkspaceID == "" || r.TaskID == "" {
			return nil, true, errors.New("缺少 workspaceId 或 taskId")
		}
		err = a.ReadActivity(r.WorkspaceID, r.TaskID)
	case r.Read:
		err = a.ClearReadActivity()
	default:
		err = a.ClearActivity(r.IDs)
	}
	if err != nil {
		return nil, true, err
	}
	a.ActivityChanged(true)
	return mobileResult{"ok": true}, true, nil
}
