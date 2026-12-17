package app

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"strings"
	"sync"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/computeruse"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/hostipc"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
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
		if !computeruse.Supported || err != nil || w.OwnerName() != workspace.Personal || !a.pluginChan.started || a.cfg.Node == "" {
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
		g = computerGrant{computeruse.New(computeruse.Native{}), computerOwner + rand.Text() + ":" + ws}
		a.computer.workspaces[ws] = g
	}
	return g.session
}

func (a *App) addComputerServer(ws string, servers map[string]mcpConfigServer) {
	a.computer.mu.Lock()
	defer a.computer.mu.Unlock()
	g := a.computer.workspaces[ws]
	if g.session == nil {
		return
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
}

func (a *App) computerCall(ctx context.Context, owner, method string, params json.RawMessage) (any, error) {
	_, ws, _ := strings.Cut(strings.TrimPrefix(owner, computerOwner), ":")
	g := a.computerGrant(ws)
	w, err := a.Workspaces.Find(ws)
	if err != nil || w.OwnerName() != workspace.Personal || g.owner != owner || g.session == nil {
		return nil, &jsonrpc.Error{Code: hostipc.CodeUnauthorized, Message: "电脑操作未开启"}
	}
	switch method {
	case "computer.list":
		return map[string]any{"tools": computeruse.Tools()}, nil
	case "computer.call":
		var p struct {
			Name      string
			Arguments map[string]any
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, badParams(err)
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
