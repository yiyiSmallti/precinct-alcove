package app

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"slices"
	"strings"
	"sync"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/computeruse"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/hostipc"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

//go:embed computer_mcp.js
var computerAdapter string

const computerOwner = "computer:"

type computerAccess struct {
	mu         sync.Mutex
	workspaces map[string]computerGrant
}
type computerGrant struct {
	session *computeruse.Session
	owner   string
	configs map[string]bool
}

func (a *App) computerGrant(ws string) computerGrant {
	a.computer.mu.Lock()
	defer a.computer.mu.Unlock()
	return a.computer.workspaces[ws]
}

func (a *App) ComputerSession(ws string) *computeruse.Session {
	return a.computerGrant(ws).session
}

func (a *App) EnableComputer(ws string, on bool) *computeruse.Session {
	if on {
		w, err := a.Workspaces.Find(ws)
		if st, readErr := a.Settings(); !computeruse.Supported || readErr != nil || st.More.ComputerOff || err != nil || w.OwnerName() != workspace.Personal || !a.pluginChan.started || a.cfg.Node == "" {
			return nil
		}
	}
	a.computer.mu.Lock()
	defer a.computer.mu.Unlock()
	if a.computer.workspaces == nil {
		a.computer.workspaces = make(map[string]computerGrant)
	}
	g := a.computer.workspaces[ws]
	if !on {
		if g.session != nil {
			g.session.Close()
			delete(a.computer.workspaces, ws)
			a.pluginChan.mu.Lock()
			delete(a.pluginChan.tokens, g.owner)
			a.pluginChan.srv.Revoke(g.owner)
			a.pluginChan.mu.Unlock()
		}
		return nil
	}
	if g.session == nil {
		// Rotate the IPC target on every activation. An old task never regains
		// the ability to call tools after the user turns them off and back on.
		g = computerGrant{
			session: computeruse.New(computeruse.Native{}),
			owner:   computerOwner + rand.Text() + ":" + ws,
			configs: make(map[string]bool),
		}
		a.computer.workspaces[ws] = g
	}
	return g.session
}

func (a *App) addComputerServer(ws string, servers map[string]mcpConfigServer) string {
	a.computer.mu.Lock()
	defer a.computer.mu.Unlock()
	g := a.computer.workspaces[ws]
	if g.session == nil {
		return ""
	}
	env := map[string]string{}
	for _, kv := range a.pluginChan.ownerEnv(g.owner) {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	for _, k := range mcpWithheldEnv {
		env[k] = ""
	}
	servers["alcove-computer"] = mcpConfigServer{Command: a.cfg.Node, Args: []string{"--input-type=commonjs", "-e", computerAdapter}, Env: env}
	return g.owner
}

// Remember the content-addressed paths computed by the host for this activation.
// Never trust the current contents of a file a different workspace can edit.
func (a *App) bindComputerConfig(ws, owner, path string) {
	a.computer.mu.Lock()
	defer a.computer.mu.Unlock()
	if g := a.computer.workspaces[ws]; g.owner == owner {
		g.configs[path] = true
	}
}

// The token in a readable MCP config is only a routing key. Index starts
// stdio servers as direct children. Match the kernel's peer information to
// the actual launch, then match the Index-supplied session to its live tasks.
func (a *App) computerRuntime(att *hostipc.Attachment, w *workspace.Workspace) *alrt.Process {
	parent := a.pluginChan.srv.PeerParentPID(att)
	if parent <= 0 {
		return nil
	}
	for _, key := range a.Runtimes.Keys() {
		if key.Profile != w.Profile || key.Cwd != w.Dir || key.Kind != alrt.KindIndex {
			continue
		}
		p := a.Runtimes.Get(key)
		if p == nil || p.Pid() != parent || p.Spec.ReadOnly || p.Spec.Owner != "" || p.Stopping() {
			continue
		}
		select {
		case <-p.Exited():
			return nil
		default:
		}
		a.computer.mu.Lock()
		g := a.computer.workspaces[w.ID]
		ok := g.owner == att.Target && g.configs[envValue(p.Spec.Env, MCPConfigEnv)]
		a.computer.mu.Unlock()
		if ok {
			return p
		}
	}
	return nil
}

func (a *App) computerTask(p *alrt.Process, ws, session string) bool {
	if session == "" || !slices.Contains(p.Running(), session) {
		return false
	}
	t, ok := a.Tasks.Get(ws, session)
	if !ok || t.RuntimeKind() != alrt.KindIndex || t.IsTerminal() || t.HeldBy != "" || t.HandedTo != "" ||
		t.Source != "" || permission.Stricter(t.Permission, permission.Ask) {
		return false
	}
	if t.Worktree != nil {
		return t.Worktree.Name == p.Spec.Worktree
	}
	return p.Spec.Worktree == "" || p.Spec.Worktree == layerPrefix+session
}

func (a *App) computerCall(ctx context.Context, att *hostipc.Attachment, method string, params json.RawMessage) (any, error) {
	owner := att.Target
	_, ws, _ := strings.Cut(strings.TrimPrefix(owner, computerOwner), ":")
	g := a.computerGrant(ws)
	w, err := a.Workspaces.Find(ws)
	if err != nil || w.OwnerName() != workspace.Personal || g.owner != owner || g.session == nil {
		return nil, &jsonrpc.Error{Code: hostipc.CodeUnauthorized, Message: "电脑操作未开启"}
	}
	runtime := a.computerRuntime(att, w)
	if runtime == nil {
		return nil, &jsonrpc.Error{Code: hostipc.CodeUnauthorized, Message: "电脑操作仅供当前工作区获授权的 Index 运行时使用"}
	}
	switch method {
	case "computer.list":
		return map[string]any{"tools": computeruse.Tools()}, nil
	case "computer.call":
		var p struct {
			Name, Session string
			Arguments     map[string]any
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, badParams(err)
		}
		if !a.computerTask(runtime, ws, p.Session) {
			return nil, &jsonrpc.Error{Code: hostipc.CodeUnauthorized, Message: "电脑操作需要当前工作区正在运行的交互式任务"}
		}
		r, err := g.session.Call(ctx, p.Name, p.Arguments)
		if err != nil {
			return map[string]any{"isError": true, "content": []any{map[string]string{"type": "text", "text": err.Error()}}}, nil
		}
		content := []any{map[string]string{"type": "text", "text": string(r.Data)}}
		if r.Image != "" {
			content = append(content, map[string]string{"type": "image", "mimeType": "image/png", "data": r.Image})
		}
		return map[string]any{"content": content}, nil
	default:
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "未知的电脑操作"}
	}
}
