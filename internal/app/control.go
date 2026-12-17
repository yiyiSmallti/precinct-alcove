package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/cli"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/hostipc"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
)

// The control service is what the alcove command talks to: a socket (a
// named pipe on Windows) only this user can open, with a token kept in the
// data directory. It does what the window does, through the same App
// methods.
type controlState struct {
	server *hostipc.Server
	shim   string // the command agents are told of
	named  bool   // its folder is on the PATH of what Alcove starts
}

// WindowDriver is the window, for commands that show something.
type WindowDriver interface {
	ShowSession(wsID, sessionID string) error // "" shows the workspace
	ShowFile(wsID, path string) error
}

// controlCall is one command being carried out.
type controlCall struct {
	cli.Call
	a *App
}

func (q *controlCall) str(name string) string { return strings.TrimSpace(q.Flags[name]) }
func (q *controlCall) on(name string) bool    { return q.Flags[name] == "true" }
func (q *controlCall) num(name string, def int) (int, error) {
	if q.str(name) == "" {
		return def, nil
	}
	n, err := strconv.Atoi(q.str(name))
	if err != nil || n <= 0 {
		return 0, refuse("invalid_argument", "", "--%s 要写一个正整数", name)
	}
	return n, nil
}

// list reads "a,b" or a JSON array.
func (q *controlCall) list(name string) ([]string, error) {
	v := q.str(name)
	var out []string
	if strings.HasPrefix(v, "[") {
		if err := json.Unmarshal([]byte(v), &out); err != nil {
			return nil, refuse("invalid_argument", "", "--%s 不是字符串数组：%v", name, err)
		}
	} else {
		out = strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == '，' })
	}
	for i := range out {
		out[i] = strings.TrimSpace(out[i])
	}
	out = slices.DeleteFunc(out, func(s string) bool { return s == "" })
	seen := map[string]bool{}
	return slices.DeleteFunc(out, func(s string) bool { was := seen[s]; seen[s] = true; return was }), nil
}

const (
	defaultWait = 10 * time.Minute
	maxWait     = 30 * time.Minute
	controlPoll = 300 * time.Millisecond
)

// poll calls done until it is true or --timeout-ms passed; false is that.
func (q *controlCall) poll(ctx context.Context, done func() (bool, error)) (bool, error) {
	ms, err := q.num("timeout-ms", int(defaultWait/time.Millisecond))
	if err != nil {
		return false, err
	}
	end := time.Now().Add(min(time.Duration(ms)*time.Millisecond, maxWait))
	for {
		if ok, err := done(); ok || err != nil {
			return ok, err
		}
		if !time.Now().Before(end) {
			return false, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(controlPoll):
		}
	}
}

type controlHandler func(context.Context, *controlCall) (any, error)

// controlHandlers are the commands by path; what internal/cli lists and
// does not do itself has to be here (TestControlServesEveryCommand).
var controlHandlers = map[string]controlHandler{}

func (a *App) startControl(ctx context.Context) {
	if shim, err := cli.WriteShims(a.Layout.Root); err != nil {
		a.pluginLog("host", "warn", "写入 alcove 命令失败："+err.Error())
	} else {
		a.control.shim = shim
		if runtime.GOOS == "windows" {
			// What starts from here on finds it by name (cliCommand).
			dir, path := filepath.Dir(shim)+string(os.PathListSeparator), os.Getenv("PATH")
			a.control.named = strings.HasPrefix(path, dir) || os.Setenv("PATH", dir+path) == nil
		}
	}
	s := &hostipc.Server{Protocol: cli.ProtocolName, Majors: []string{"1"}, Handler: controlServer{a}, Reusable: true}
	name := a.Identity.ID
	if len(name) > 8 {
		name = name[:8]
	}
	if err := s.Listen("alcove-c-" + name); err != nil {
		a.pluginLog("host", "warn", "本机控制服务没有启动："+err.Error())
		return
	}
	ep := cli.Endpoint{Protocol: cli.Protocol, Endpoint: s.Endpoint(), Token: s.Issue("cli"), PID: os.Getpid()}
	if err := fsutil.WriteJSON(cli.EndpointFile(a.Layout.Root), ep, 0o600); err != nil {
		s.Close()
		a.pluginLog("host", "warn", "本机控制服务没有启动："+err.Error())
		return
	}
	a.mu.Lock()
	a.control.server = s
	a.mu.Unlock()
	go s.Serve(ctx)
}

func (a *App) closeControl() {
	a.mu.Lock()
	s := a.control.server
	a.control.server = nil
	a.mu.Unlock()
	if s == nil {
		return
	}
	os.Remove(cli.EndpointFile(a.Layout.Root))
	s.Close()
	s.Revoke("cli") // drops who is still connected
}

// CLICommand is the alcove command as an agent started here types it.
func (a *App) CLICommand() string {
	p := a.control.shim
	if p == "" {
		p = cli.ShimPath(a.Layout.Root)
	}
	return cliCommand(p, a.control.named)
}

// cliCommand is how a prompt writes the command at path. On Windows the
// agent's shell may be PowerShell, which takes a quoted path for a string
// unless & stands before it, cmd.exe, which knows no such &, or Git Bash,
// which eats the backslashes of an unquoted one: only a bare name runs in
// all three, so there its folder is on the PATH (named).
func cliCommand(path string, named bool) string {
	if named {
		return strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	if strings.ContainsAny(path, " ()&'$`\\") {
		return `"` + path + `"`
	}
	return path
}

// CLIEnv tells the agents Alcove starts which command reaches it.
func (a *App) CLIEnv() []string {
	if a.control.shim == "" {
		return nil
	}
	return []string{cli.EnvCommand + "=" + a.control.shim}
}

type controlServer struct{ a *App }

func (controlServer) OnAttach(*hostipc.Attachment)                        {}
func (controlServer) OnDetach(*hostipc.Attachment)                        {}
func (controlServer) Notify(*hostipc.Attachment, string, json.RawMessage) {}

func (s controlServer) Request(ctx context.Context, _ *hostipc.Attachment, method string, params json.RawMessage) (any, error) {
	var call cli.Call
	if method != cli.MethodRun {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: method}
	}
	if err := json.Unmarshal(params, &call); err != nil {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
	}
	out, err := s.a.Control(ctx, call)
	if err == nil {
		return out, nil
	}
	e := cli.Error{Code: "failed", Message: err.Error()}
	var why *cmdError
	if errors.As(err, &why) {
		e.Code, e.Next = why.Code, why.Next
	}
	data, _ := json.Marshal(e)
	return nil, &jsonrpc.Error{Code: cli.CodeRefused, Message: e.Message, Data: data}
}

// Control carries out one command.
func (a *App) Control(ctx context.Context, call cli.Call) (any, error) {
	spec, ok := cli.Find(call.Command)
	h := controlHandlers[call.Command]
	if !ok || h == nil {
		return nil, refuse("unknown_command", "Alcove 和 alcove 命令的版本可能不一致，重启 Alcove 再试", "这个 Alcove 不认识命令「%s」", call.Command)
	}
	if spec.Destructive && call.Flags["yes"] != "true" {
		return nil, refuse("confirmation_required", "得到用户同意后加 --yes 再执行", "「%s」会丢掉东西，需要确认", call.Command)
	}
	if call.Request == "" {
		call.Request = queuedMsgID()
	}
	return h(ctx, &controlCall{Call: call, a: a})
}

func resolvedPath(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return filepath.Clean(p)
}

// place is the workspace a folder belongs to, and the worktree when it is
// in one a task has.
func (a *App) place(dir string) (*workspace.Workspace, *tasks.Task) {
	if dir == "" {
		return nil, nil
	}
	dir = resolvedPath(dir)
	all, err := a.Workspaces.All()
	if err != nil {
		return nil, nil
	}
	if within(dir, resolvedPath(a.Layout.Worktrees())) || inLinkedCheckout(dir) {
		for i := range all {
			list, _ := a.Tasks.List(all[i].ID)
			for j := range list {
				if wt := list[j].Worktree; wt != nil && within(dir, resolvedPath(wt.Path)) {
					return &all[i], &list[j]
				}
			}
		}
	}
	var best *workspace.Workspace
	for i := range all {
		if all[i].Dir != "" && within(dir, resolvedPath(all[i].Dir)) && (best == nil || len(all[i].Dir) > len(best.Dir)) {
			best = &all[i]
		}
	}
	return best, nil
}

// workspace is the one --workspace names, else the caller's.
func (q *controlCall) workspace() (*workspace.Workspace, error) {
	want := q.str("workspace")
	if want == "" {
		if ws, _, ok := q.a.findSession(q.Caller.Session); ok {
			return q.a.Workspaces.Find(ws)
		}
		if w, _ := q.a.place(q.Caller.Cwd); w != nil {
			return w, nil
		}
		return nil, refuse("workspace_required", "用 --workspace 指明，或先 workspace create 添加这个文件夹", "当前目录不在任何工作区里")
	}
	return q.namedWorkspace(want)
}

// workspaceID is the workspace the command is about, "" when it names none.
func (q *controlCall) workspaceID() string {
	if w, err := q.workspace(); err == nil {
		return w.ID
	}
	return ""
}

func (q *controlCall) namedWorkspace(want string) (*workspace.Workspace, error) {
	if w, err := q.a.Workspaces.Find(want); err == nil {
		return w, nil
	}
	all, err := q.a.Workspaces.All()
	if err != nil {
		return nil, err
	}
	path := want
	if !filepath.IsAbs(path) {
		path = filepath.Join(q.Caller.Cwd, path)
	}
	var found []workspace.Workspace
	for _, w := range all {
		if w.Name == want {
			found = append(found, w)
		}
	}
	for _, w := range all {
		if len(found) == 0 && w.Dir != "" && resolvedPath(w.Dir) == resolvedPath(path) {
			found = append(found, w)
		}
	}
	switch len(found) {
	case 0:
		return nil, refuse("workspace_not_found", "用 workspace list 查看", "没有工作区「%s」", want)
	case 1:
		return &found[0], nil
	}
	return nil, refuse("workspace_ambiguous", "改用 ID，见 workspace list", "有 %d 个工作区都叫「%s」", len(found), want)
}

func (a *App) window() (WindowDriver, error) {
	if w, ok := a.Terminals.(WindowDriver); ok {
		return w, nil
	}
	return nil, refuse("no_window", "用 alcove open 打开窗口后再试", "Alcove 现在没有打开窗口")
}

func init() {
	controlHandlers["status"] = func(_ context.Context, q *controlCall) (any, error) {
		a := q.a
		_, hosted := a.Terminals.(*HostTerminals)
		_, windowErr := a.window()
		out := map[string]any{"app": map[string]any{"running": true, "pid": os.Getpid(), "version": a.cfg.AlcoveVersion, "data": a.Layout.Root,
			"window": windowErr == nil, "resident": hosted}, "command": a.CLICommand()}
		if v, err := a.orchestrated(); err == nil {
			c, err := q.caller(v)
			if err == nil {
				out["caller"] = c
			}
			if run := v.bound[c.Address]; run != "" {
				out["run"] = run
			}
			out["workers"] = len(v.db.RunningTasks(workerKind))
		} else {
			out["problem"] = err.Error()
		}
		return out, nil
	}
	controlHandlers["open"] = func(_ context.Context, q *controlCall) (any, error) {
		win, err := q.a.window()
		if err != nil {
			return nil, err
		}
		if sid := q.str("task"); sid != "" {
			ws, _, ok := q.a.findSession(sid)
			if !ok {
				return nil, refuse("task_not_found", "用 task list 查看", "没有会话 %s", sid)
			}
			return map[string]any{"opened": sid}, win.ShowSession(ws, sid)
		}
		if len(q.Args) == 0 {
			return map[string]any{"running": true}, win.ShowSession("", "")
		}
		w, err := q.namedWorkspace(q.Args[0])
		if err != nil {
			return nil, err
		}
		return map[string]any{"opened": w.Name}, win.ShowSession(w.ID, "")
	}
	controlHandlers["file open"] = func(_ context.Context, q *controlCall) (any, error) {
		win, err := q.a.window()
		if err != nil {
			return nil, err
		}
		path := q.Args[0]
		if !filepath.IsAbs(path) {
			path = filepath.Join(q.Caller.Cwd, path)
		}
		if _, err := os.Stat(path); err != nil {
			return nil, refuse("file_not_found", "", "找不到文件 %s", path)
		}
		ws := ""
		if w, err := q.workspace(); err == nil {
			ws = w.ID
		} else if q.str("workspace") != "" {
			return nil, err
		}
		return map[string]any{"opened": path}, win.ShowFile(ws, path)
	}
}

// caller is who runs the command: the one --from names, the terminal it
// runs in, the conversation Alcove runs in that folder, or the folder.
func (q *controlCall) caller(v *orchView) (orchCaller, error) {
	a := q.a
	c := orchCaller{Folder: q.Caller.Cwd}
	session := q.Caller.Session
	switch from := q.str("from"); {
	case strings.HasPrefix(from, "session:"):
		session = strings.TrimPrefix(from, "session:")
		if _, _, ok := a.findSession(session); !ok {
			return c, refuse("task_not_found", "用 task list 查看", "没有会话 %s", session)
		}
	case strings.HasPrefix(from, "dir:") && from == "dir:"+resolvedPath(q.Caller.Cwd):
		session = ""
	case from != "":
		d, ok := v.dispatch(from)
		if !ok {
			return c, refuse("invalid_argument", "", "--from 要写 dispatch:<派发 ID> 或 session:<会话 ID>，没有「%s」", from)
		}
		return orchCaller{Address: "dispatch:" + d.ID, Session: d.Job.Session, Workspace: d.Job.Workspace, Dispatch: activeID(d), Folder: c.Folder}, nil
	case session == "" && q.Caller.Agent:
		session = a.agentSession(q.Caller.Cwd)
	}
	if ws, _, ok := a.findSession(session); ok {
		c.Session, c.Workspace, c.Address = session, ws, "session:"+session
		if d, ok := v.of(session); ok && d.active() {
			c.Address, c.Dispatch = "dispatch:"+d.ID, d.ID
		}
		return c, nil
	}
	if w, _ := a.place(q.Caller.Cwd); w != nil {
		c.Workspace = w.ID
	}
	c.Address = "dir:" + resolvedPath(q.Caller.Cwd)
	return c, nil
}

func activeID(d orchDispatch) string {
	if d.active() {
		return d.ID
	}
	return ""
}

// agentSession is the conversation Alcove's runtime works on in dir, when
// there is exactly one: its process is shared by several, so the
// environment cannot name it.
func (a *App) agentSession(dir string) string {
	dir = resolvedPath(dir)
	found := ""
	for _, info := range a.RunningRuntimes() {
		p := a.Runtimes.ByID(info.ID)
		if p == nil {
			continue
		}
		cwd := info.Cwd
		if info.Worktree != "" {
			cwd = filepath.Join(a.Layout.Worktrees(), info.Worktree)
			if _, err := os.Stat(cwd); err != nil {
				cwd = p.Spec.Dir // in a folder the settings chose
			}
		}
		if cwd == "" || !within(dir, resolvedPath(cwd)) {
			continue
		}
		for _, sid := range p.Running() {
			if _, _, ok := a.findSession(sid); !ok || sid == found {
				continue // a subagent's
			}
			if found != "" {
				return ""
			}
			found = sid
		}
	}
	return found
}

func (q *controlCall) sessionFlag(name string) (string, tasks.Task, error) {
	sid := q.str(name)
	if sid == "" && name == "terminal" {
		sid = q.Caller.Session
	}
	if sid == "" {
		return "", tasks.Task{}, refuse("invalid_argument", "", "用 --%s 写明是哪个", name)
	}
	ws, t, ok := q.a.findSession(strings.TrimPrefix(sid, "session:"))
	if !ok {
		return "", t, refuse("task_not_found", fmt.Sprintf("用 %s list 查看", name), "没有会话 %s", sid)
	}
	if name == "terminal" && !t.IsTerminal() {
		return "", t, refuse("invalid_argument", "用 task 开头的命令", "%s 不是终端会话", sid)
	}
	return ws, t, nil
}
