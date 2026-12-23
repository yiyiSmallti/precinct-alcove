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
	// remoteSID is the task's session on that device: its id there is
	// namespaced by this device, so tasks of two devices never meet.
	remoteSID string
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
// Only the host is case-insensitive: a path may tell two repositories apart.
func normRemote(u string) string {
	u = strings.TrimSuffix(strings.TrimSpace(u), ".git")
	u = strings.TrimPrefix(strings.TrimPrefix(u, "https://"), "http://")
	u = strings.TrimPrefix(u, "ssh://")
	if at := strings.Index(u, "@"); at >= 0 {
		u = u[at+1:]
	}
	u = strings.Replace(u, ":", "/", 1)
	host, path, _ := strings.Cut(u, "/")
	return strings.ToLower(host) + "/" + strings.TrimPrefix(path, "/")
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
	// A workspace the plugin names is taken as is only when it is the
	// plugin's own; any other is the user's to pick, as for a local task.
	ws := ""
	if req.WorkspaceID != "" {
		if ow, err := a.Workspaces.Find(req.WorkspaceID); err == nil && ow.OwnerName() == plugin {
			ws = ow.ID
		}
	}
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
	if p, ok, err := a.Mesh.Peers.Get(req.Device); err != nil || !ok || !mesh.MailPeer(*p) {
		return sidecar.TaskStart{Reason: "连不上那台设备：没有配对，或者它不接受派工"}, nil
	}
	fwd := req
	fwd.Device, fwd.WorkspaceID, fwd.ReuseOf, fwd.Permission = "", "", "", tier
	d := dispatched{device: req.Device, plugin: plugin, localWS: ws, remoteSID: TaskSessionID(plugin, dispatchTag(a.Identity.ID)+req.ID)}
	ask := mesh.DispatchStartRequest{Plugin: plugin, Request: fwd, Repo: repo}
	key, _ := json.Marshal(ask)
	o, queued, err := a.askDispatch(ctx, sid, d, mesh.MethodDispatchStart, ask, string(key))
	if err != nil {
		return sidecar.TaskStart{Reason: "没能交给那台设备：" + err.Error()}, nil
	}
	if queued {
		// It is away: the task waits here and goes there once it is back.
		// A refusal then ends the task's turn (dispatchOutcome).
		a.setDispatched(sid, d)
		if ctx.Err() != nil {
			return sidecar.TaskStart{Accepted: true, WorkspaceID: ws, SessionID: sid, Reason: "任务已经交给那台设备，还没有等到回话"}, nil
		}
		return sidecar.TaskStart{Accepted: true, WorkspaceID: ws, SessionID: sid, Reason: "那台设备现在连不上" + a.peerWhy(req.Device) + "，任务已经排队，连上后自动开始"}, nil
	}
	if err := opError(o); err != nil {
		return sidecar.TaskStart{Reason: "那台设备没有接下：" + err.Error()}, nil
	}
	var res sidecar.TaskStart
	if err := json.Unmarshal(o.Result, &res); err != nil {
		return sidecar.TaskStart{}, err
	}
	if !res.Accepted {
		return res, nil
	}
	d.deviceWS, d.remoteSID = res.WorkspaceID, res.SessionID
	a.setDispatched(sid, d)
	a.dispatchWatch(sid, d)
	// The plugin goes on naming the task by its local workspace.
	return sidecar.TaskStart{Accepted: true, WorkspaceID: ws, SessionID: sid}, nil
}

// dispatchedPrompt sends a plugin's follow-up to the device that runs the
// task; ok is false for a task this device runs.
func (a *App) dispatchedPrompt(ctx context.Context, plugin, wsID, sid, text string) (msg string, ok bool, err error) {
	d, ok := a.dispatchedOf(plugin, wsID, sid)
	if !ok {
		return "", false, nil
	}
	o, queued, err := a.askDispatch(ctx, sid, d, mesh.MethodDispatchPrompt, mesh.DispatchPromptRequest{Plugin: plugin, WorkspaceID: d.deviceWS, SessionID: d.remoteSID, Text: text}, "")
	if err != nil || queued {
		return o.ID, true, err // in line: dispatchOutcome goes on with it
	}
	if err := opError(o); err != nil {
		return "", true, err
	}
	var res struct {
		MessageID string `json:"messageId"`
	}
	if err := json.Unmarshal(o.Result, &res); err != nil {
		return "", true, err
	}
	a.dispatchWatch(sid, d)
	return res.MessageID, true, nil
}

// dispatchedCancel stops a handed-over task's turn on its device; ok is
// false for a task this device runs.
func (a *App) dispatchedCancel(ctx context.Context, plugin, wsID, sid string) (cancelled, ok bool, err error) {
	d, ok := a.dispatchedOf(plugin, wsID, sid)
	if !ok {
		return false, false, nil
	}
	if a.withdrawDispatch(sid) {
		return true, true, nil // it had not left yet
	}
	o, queued, err := a.askDispatch(ctx, sid, d, mesh.MethodDispatchCancel, mesh.DispatchPromptRequest{Plugin: plugin, WorkspaceID: d.deviceWS, SessionID: d.remoteSID}, "")
	if err == nil && queued {
		err = errors.New("那台设备现在连不上" + a.peerWhy(d.device) + "，停止已经排队，连上后先停下")
	}
	if err == nil {
		err = opError(o)
	}
	if err != nil {
		return false, true, err
	}
	var res struct {
		Cancelled bool `json:"cancelled"`
	}
	err = json.Unmarshal(o.Result, &res)
	return res.Cancelled, true, err
}

// dispatchedOf is the handed-over task of plugin at wsID/sid: only the
// plugin that handed it over, naming it where it did, reaches it.
func (a *App) dispatchedOf(plugin, wsID, sid string) (dispatched, bool) {
	a.dispatch.mu.Lock()
	defer a.dispatch.mu.Unlock()
	d, ok := a.dispatch.out[sid]
	return d, ok && d.plugin == plugin && d.localWS == wsID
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
	case mesh.MethodDispatchPrompt, mesh.MethodDispatchCancel:
		var req mesh.DispatchPromptRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, true, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
		}
		if !strings.Contains(req.SessionID, dispatchTag(peer.DeviceID)) {
			return nil, true, errors.New("这个任务不是那台设备派来的")
		}
		req.WorkspaceID = a.dispatchWorkspace(req.Plugin, req.WorkspaceID, req.SessionID)
		if method == mesh.MethodDispatchCancel {
			ok, err := a.cancelForPlugin(ctx, req.Plugin, req.WorkspaceID, req.SessionID)
			return map[string]bool{"cancelled": ok}, true, err
		}
		id, err := a.promptForPlugin(ctx, req.Plugin, req.WorkspaceID, req.SessionID, req.Text)
		return map[string]string{"messageId": id}, true, err
	case mesh.MethodDispatchWait:
		var req mesh.DispatchWaitRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, true, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
		}
		if !strings.Contains(req.SessionID, dispatchTag(peer.DeviceID)) {
			return nil, true, errors.New("这个任务不是那台设备派来的")
		}
		res, err := a.waitDispatched(ctx, req)
		return res, true, err
	}
	return nil, false, nil
}

// dispatchTag starts the id of a task the device id handed over.
func dispatchTag(deviceID string) string {
	if len(deviceID) > 8 {
		deviceID = deviceID[:8]
	}
	return "from." + deviceID + "."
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
	if err := checkTaskShape(req.Request); err != nil {
		return sidecar.TaskStart{}, err
	}
	// The task's id here carries the sending device's, so two devices'
	// tasks of the same id are two tasks.
	req.Request.ID = dispatchTag(peer.DeviceID) + req.Request.ID
	if req.Request.LayerFrom != "" {
		req.Request.LayerFrom = dispatchTag(peer.DeviceID) + req.Request.LayerFrom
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
	return a.startIn(ctx, req.Plugin, req.Request, sid, rtKind, tier, ws, taskPersonal)
}

// dispatchWorkspace is where a handed-over task runs here: a device that
// queued its prompt before this one took the task does not know.
func (a *App) dispatchWorkspace(plugin, ws, sid string) string {
	if g, ok := a.grantFor(plugin, sid); ok && ws == "" {
		return g.Workspace
	}
	return ws
}

// waitDispatched waits until a handed-over task's turn ended and answers
// with its last reply.
func (a *App) waitDispatched(ctx context.Context, req mesh.DispatchWaitRequest) (mesh.DispatchWaitResponse, error) {
	find := func() *pluginSession {
		a.sessions.mu.Lock()
		defer a.sessions.mu.Unlock()
		return a.sessions.get(req.WorkspaceID, req.SessionID)
	}
	s := find()
	for s == nil && a.TaskQueued(req.WorkspaceID, req.SessionID) {
		// Taken, but waiting for its place here.
		select {
		case <-ctx.Done():
			return mesh.DispatchWaitResponse{}, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
		s = find()
	}
	if s == nil {
		if _, ok := a.Tasks.Get(req.WorkspaceID, req.SessionID); ok {
			return mesh.DispatchWaitResponse{Error: "那台设备重启过，这一轮停在了半路；再发一条消息可以接着做"}, nil
		}
		return mesh.DispatchWaitResponse{}, errors.New("这台设备上没有这个任务")
	}
	p := a.Runtimes.ByID(s.runtime)
	if p == nil {
		return mesh.DispatchWaitResponse{}, errors.New("任务的运行时不在了")
	}
	err := p.Wait(ctx, req.SessionID)
	if err == nil {
		a.settle(p, s) // the turn's last events, as watchSession does
	}
	a.sessions.mu.Lock()
	text, failed := lastAnswer(s.view)
	a.sessions.mu.Unlock()
	out := mesh.DispatchWaitResponse{Text: text, Error: failed}
	if err != nil {
		out.Error = "the session did not finish: " + err.Error()
	}
	return out, nil
}
