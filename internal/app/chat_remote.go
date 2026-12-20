package app

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// ChatServer is a window that rewinds and forks its device's tasks for
// another device (remote.task.chat): it holds their views, so it does the
// cut as when its user asks for one. A device without a window (alcove
// --host) does it here.
type ChatServer interface {
	RemoteChat(ctx context.Context, req mesh.TaskChatRequest) (mesh.TaskChatResponse, error)
}

// ChatRow finds the row req names in entries: the Nth of its kind and
// text. -1 when there is none.
func ChatRow(entries []events.Entry, req mesh.TaskChatRequest) int {
	n := 0
	for i, e := range entries {
		if e.Kind != req.Kind || e.Text != req.Text {
			continue
		}
		if n == req.Nth {
			return i
		}
		n++
	}
	return -1
}

// serveChat answers remote.task.chat. Another device may cut a task only
// with full control, and only in a personal workspace; files stay as they
// are, the device's user restores them from its own window.
func (a *App) serveChat(ctx context.Context, role string, params json.RawMessage) (any, error) {
	if role != mesh.RoleFull {
		return nil, errors.New("需要设备控制权限")
	}
	var req mesh.TaskChatRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
	}
	if req.Kind != events.User && req.Kind != events.Assistant {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "kind 只能是 user 或 assistant"}
	}
	ws, err := a.Workspaces.Find(req.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if ws.OwnerName() != workspace.Personal {
		return nil, errors.New("组织工作区的任务不能回退或分叉")
	}
	source, ok := a.Tasks.Get(ws.ID, req.SessionID)
	if !ok || source.IsTerminal() || source.Source != "" || source.HandedFrom != "" || source.RepoSession != "" {
		return nil, errors.New("这个任务不能回退或分叉")
	}
	if err := a.heldError(ws.ID, source.ID); err != nil {
		return nil, err
	}
	if err := a.handedError(ws.ID, source.ID); err != nil {
		return nil, err
	}
	if srv, ok := a.Terminals.(ChatServer); ok {
		return srv.RemoteChat(ctx, req)
	}
	return a.cutChat(ctx, ws, source, req)
}

// cutChat is a rewind or fork done without a window.
func (a *App) cutChat(ctx context.Context, ws *workspace.Workspace, source tasks.Task, req mesh.TaskChatRequest) (mesh.TaskChatResponse, error) {
	var out mesh.TaskChatResponse
	dir := ws.Dir
	if source.Worktree != nil && source.Worktree.Dir() != "" {
		dir = source.Worktree.Dir()
	}
	if a.RestoringFiles(dir) {
		return out, ErrRestoring
	}
	live := a.liveTranscript(ws.ID, source.ID)
	if !live.Found || live.Status == "running" || a.taskRunning(source.ID) {
		return out, errors.New("任务正在执行，等这一轮结束后再试")
	}
	at := ChatRow(live.Snapshot.Entries, req)
	if at < 0 {
		return out, errChatChanged
	}
	p, err := a.PlanChat(ws.ID, source, live.Snapshot, at)
	if err != nil {
		return out, err
	}
	if p.Rewind && a.Layers != nil {
		// The old session's layer goes with it: what is only in it stays.
		if _, ok := a.Layers.Get(ws.ID, source.ID); ok {
			if un, err := a.Layers.Unmerged(ctx, layerWorkspace(ws), source.ID); err != nil || un {
				return out, errors.New("这个任务的改动还在会话层里，没合回文件夹")
			}
		}
	}
	next := ChatNext(source, p.Rewind, "chat-"+shortRandHex(8), "分叉 · ")
	if err := a.PublishChat(p, next, nil); err != nil {
		return out, err
	}
	return mesh.TaskChatResponse{SessionID: p.Next.ID, Rewind: p.Rewind, Rebuilt: p.Next.Rebuilt}, nil
}

// ChatNext is the record of the task that takes source's conversation on:
// source itself under id for a rewind, a new task beside it for a fork,
// titled forkTitle and source's title.
func ChatNext(source tasks.Task, rewind bool, id, forkTitle string) tasks.Task {
	next := source
	next.ID = id
	next.UpdatedAt = time.Now().UTC()
	if next.Worktree != nil && next.Checkout == "" {
		next.Checkout = source.ID
	}
	if !rewind {
		title := source.Title
		if title == "" {
			title = "任务"
		}
		next = tasks.Task{ID: next.ID, Title: forkTitle + title, Runtime: next.Runtime, Permission: next.Permission, Worktree: next.Worktree, Checkout: next.Checkout, CreatedAt: next.UpdatedAt, UpdatedAt: next.UpdatedAt, ForkedFrom: source.ID}
	}
	return next
}
