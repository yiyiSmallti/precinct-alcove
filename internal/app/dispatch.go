package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// Tasks run on another device of the user's (ADR 0019 决定 3). A plugin's
// task.start names a paired device; this device asks the user for the
// workspace as for any task, and hands the task to that device with the
// workspace's git remote. The other device runs it in its own workspace of
// that repository, if its user let other devices hand it tasks
// (Settings.AcceptRemoteTasks, off by default). Follow-up prompts go there
// too, and each turn's end comes back to the plugin as onSessionIdle, as a
// local task's does. Its approvals and questions are answered on that
// device's controllers (its window, a phone, this window switched to it).

// dispatched is a task this device handed to another one.
type dispatched struct {
	device, deviceWS, plugin, localWS string
}

type dispatchState struct {
	mu  sync.Mutex
	out map[string]dispatched // by session id
}

// gitRemote is the push URL of dir's origin, "" when there is none.
func gitRemote(dir string) string {
	out, err := exec.Command("git", "-C", dir, "remote", "get-url", "origin").Output()
	if err != nil {
		return ""
	}
	return normRemote(strings.TrimSpace(string(out)))
}

// normRemote makes git@host:o/r.git and https://host/o/r compare equal.
func normRemote(u string) string {
	u = strings.TrimSuffix(strings.TrimSpace(u), ".git")
	u = strings.TrimPrefix(strings.TrimPrefix(u, "https://"), "http://")
	u = strings.TrimPrefix(u, "ssh://")
	if at := strings.Index(u, "@"); at >= 0 {
		u = u[at+1:]
	}
	return strings.ToLower(strings.Replace(u, ":", "/", 1))
}

// dispatchStart is the sending side of task.start with another device.
func (a *App) dispatchStart(ctx context.Context, plugin string, req sidecar.TaskRequest, sid string) (sidecar.TaskStart, error) {
	// The tier still only narrows from this device's default.
	tier, why := a.taskPermission(req.Permission)
	if why != "" {
		return sidecar.TaskStart{Reason: why}, nil
	}
	if a.Mesh == nil {
		return sidecar.TaskStart{Reason: "这台 Alcove 没有多设备通道"}, nil
	}
	ws := req.WorkspaceID
	if ws == "" {
		if a.cfg.ConfirmTask == nil {
			return sidecar.TaskStart{Reason: "this Alcove cannot ask the user"}, nil
		}
		var ok bool
		if ws, ok = a.cfg.ConfirmTask(ctx, plugin, req); !ok {
			return sidecar.TaskStart{Reason: "the user declined"}, nil
		}
	}
	w, err := a.Workspaces.Find(ws)
	if err != nil {
		return sidecar.TaskStart{}, err
	}
	repo := gitRemote(w.Dir)
	if repo == "" {
		return sidecar.TaskStart{Reason: "工作区没有 git 远程地址，另一台设备认不出是哪个仓库"}, nil
	}
	rc, err := a.Mesh.Connect(ctx, req.Device)
	if err != nil {
		return sidecar.TaskStart{Reason: "连不上那台设备：" + err.Error()}, nil
	}
	fwd := req
	fwd.Device, fwd.WorkspaceID, fwd.ReuseOf, fwd.Permission = "", "", "", tier
	var res sidecar.TaskStart
	if err := rc.Call(ctx, mesh.MethodDispatchStart, mesh.DispatchStartRequest{Plugin: plugin, Request: fwd, Repo: repo}, &res); err != nil {
		return sidecar.TaskStart{Reason: "那台设备没有接下：" + err.Error()}, nil
	}
	if !res.Accepted {
		return res, nil
	}
	a.dispatch.mu.Lock()
	if a.dispatch.out == nil {
		a.dispatch.out = map[string]dispatched{}
	}
	d := dispatched{device: req.Device, deviceWS: res.WorkspaceID, plugin: plugin, localWS: ws}
	a.dispatch.out[sid] = d
	a.dispatch.mu.Unlock()
	go a.dispatchWatch(sid, d)
	// The plugin goes on naming the task by its local workspace.
	return sidecar.TaskStart{Accepted: true, WorkspaceID: ws, SessionID: sid}, nil
}

// dispatchedPrompt sends a plugin's follow-up to the device that runs the
// task; ok is false for a task this device runs.
func (a *App) dispatchedPrompt(ctx context.Context, sid, text string) (msg string, ok bool, err error) {
	a.dispatch.mu.Lock()
	d, ok := a.dispatch.out[sid]
	a.dispatch.mu.Unlock()
	if !ok {
		return "", false, nil
	}
	rc, err := a.Mesh.Connect(ctx, d.device)
	if err != nil {
		return "", true, err
	}
	var res mesh.TaskSendResponse
	if err := rc.Call(ctx, mesh.MethodTaskSend, mesh.TaskSendRequest{WorkspaceID: d.deviceWS, SessionID: sid, Text: text}, &res); err != nil {
		return "", true, err
	}
	go a.dispatchWatch(sid, d)
	return "dispatched-" + shortRandHex(6), true, nil
}

// dispatchWatch waits for the task's turn to end on the other device and
// tells the plugin, as watchSession does for a local one.
func (a *App) dispatchWatch(sid string, d dispatched) {
	ev := map[string]any{"sessionId": sid, "workspaceId": d.localWS}
	var res mesh.DispatchWaitResponse
	err := errors.New("no answer")
	for try := 0; try < 3; try++ {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Hour)
		var rc *mesh.RemoteClient
		if rc, err = a.Mesh.Connect(ctx, d.device); err == nil {
			err = rc.Call(ctx, mesh.MethodDispatchWait, mesh.DispatchWaitRequest{WorkspaceID: d.deviceWS, SessionID: sid}, &res)
		}
		cancel()
		if err == nil {
			break
		}
		time.Sleep(10 * time.Second)
	}
	ev["text"] = res.Text
	switch {
	case err != nil:
		ev["error"] = "the task on the other device did not report back: " + err.Error()
	case res.Error != "":
		ev["error"] = res.Error
	}
	a.Sidecars.Notify(d.plugin, "onSessionIdle", ev)
}

// handleDispatch serves the receiving side.
func (a *App) handleDispatch(ctx context.Context, peer mesh.TrustedPeer, method string, params json.RawMessage) (any, bool, error) {
	switch method {
	case mesh.MethodDispatchStart:
		var req mesh.DispatchStartRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, true, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
		}
		res, err := a.acceptDispatch(ctx, peer, req)
		return res, true, err
	case mesh.MethodDispatchWait:
		var req mesh.DispatchWaitRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, true, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
		}
		res, err := a.waitDispatched(ctx, req)
		return res, true, err
	}
	return nil, false, nil
}

// acceptDispatch runs a task another device handed over, in this device's
// workspace of the same repository, if the user lets other devices do so.
func (a *App) acceptDispatch(ctx context.Context, peer mesh.TrustedPeer, req mesh.DispatchStartRequest) (sidecar.TaskStart, error) {
	if st, _ := a.Settings(); !st.AcceptRemoteTasks {
		return sidecar.TaskStart{Reason: "这台设备没有打开「接受别的设备派来的任务」"}, nil
	}
	wss, err := a.Workspaces.All()
	if err != nil {
		return sidecar.TaskStart{}, err
	}
	ws := ""
	for _, w := range wss {
		if w.OwnerName() != workspace.Personal || w.Missing() {
			continue
		}
		if ws == "" && gitRemote(w.Dir) == normRemote(req.Repo) {
			ws = w.ID
		}
	}
	if ws == "" {
		return sidecar.TaskStart{Reason: "这台设备上没有这个仓库（" + req.Repo + "）的工作区"}, nil
	}
	sid := TaskSessionID(req.Plugin, req.Request.ID)
	if !pluginSessionID.MatchString(sid) {
		return sidecar.TaskStart{}, fmt.Errorf("%w: a task id may hold letters, digits and . _ : - only", sidecar.ErrNotPermitted)
	}
	if g, ok := a.grantFor(req.Plugin, sid); ok && !g.Unstarted {
		return grantStart(g, sid), nil
	}
	rtKind := a.DefaultRuntimeFor(req.Request.Origin)
	if req.Request.Executor != "" {
		rtKind = req.Request.Executor
	}
	tier, why := a.taskPermission(req.Request.Permission)
	if why != "" {
		return sidecar.TaskStart{Reason: why}, nil
	}
	a.pluginLog(req.Plugin, "info", fmt.Sprintf("task %s handed over by %s", sid, peer.DeviceName))
	return a.startIn(ctx, req.Plugin, req.Request, sid, rtKind, tier, ws, false)
}

// waitDispatched waits until a handed-over task's turn ended and answers
// with its last reply.
func (a *App) waitDispatched(ctx context.Context, req mesh.DispatchWaitRequest) (mesh.DispatchWaitResponse, error) {
	a.sessions.mu.Lock()
	s := a.sessions.get(req.WorkspaceID, req.SessionID)
	a.sessions.mu.Unlock()
	if s == nil {
		return mesh.DispatchWaitResponse{}, errors.New("这台设备上没有这个任务")
	}
	p := a.Runtimes.ByID(s.runtime)
	if p == nil {
		return mesh.DispatchWaitResponse{}, errors.New("任务的运行时不在了")
	}
	err := p.Wait(ctx, req.SessionID)
	a.sessions.mu.Lock()
	text, failed := lastAnswer(s.view)
	a.sessions.mu.Unlock()
	out := mesh.DispatchWaitResponse{Text: text, Error: failed}
	if err != nil {
		out.Error = "the session did not finish: " + err.Error()
	}
	return out, nil
}
