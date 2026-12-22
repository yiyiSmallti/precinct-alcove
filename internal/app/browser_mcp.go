package app

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/browserctl"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/hostipc"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

//go:embed browser_mcp.js
var browserAdapter string

const browserOwner = "browser:"

func (a *App) browserServer(ws, dir, task string) (mcpConfigServer, bool) {
	if _, ok := a.cfg.Browser.(browserctl.Controller); !ok || ws == "" || a.cfg.Node == "" || !a.pluginChan.started {
		return mcpConfigServer{}, false
	}
	if st, err := a.Settings(); err == nil && st.Browser.AgentOff {
		return mcpConfigServer{}, false
	}
	owner := browserOwner + ws + "\x00" + dir + "\x00" + task
	env := map[string]string{}
	for _, kv := range a.pluginChan.ownerEnv(owner) {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	for _, k := range mcpWithheldEnv {
		env[k] = ""
	}
	return mcpConfigServer{Command: a.cfg.Node, Args: []string{"--input-type=commonjs", "-e", browserAdapter}, Env: env}, true
}

func (a *App) browserCall(ctx context.Context, scope, method string, params json.RawMessage) (any, error) {
	ws, rest, ok := strings.Cut(scope, "\x00")
	dir, task, valid := strings.Cut(rest, "\x00")
	host, available := a.cfg.Browser.(browserctl.Controller)
	w, err := a.Workspaces.Find(ws)
	if !ok || !valid || !available || err != nil || w == nil {
		return nil, &jsonrpc.Error{Code: hostipc.CodeUnauthorized, Message: "浏览器不可用"}
	}
	switch method {
	case "browser.tools":
		return map[string]any{"tools": browserctl.Tools()}, nil
	case "browser.call":
		var q struct {
			Name, Session string
			Arguments     json.RawMessage
		}
		if err := json.Unmarshal(params, &q); err != nil {
			return nil, badParams(err)
		}
		c, err := browserctl.Parse(q.Name, q.Arguments)
		if err != nil {
			return nil, badParams(err)
		}
		c.Root = dir
		if c.Root == "" {
			c.Root = w.Dir
		}
		c.Task = task
		if task == "" {
			c.Task = q.Session
		}
		ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
		defer cancel()
		return host.ControlBrowser(ctx, ws, c)
	default:
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "未知浏览器操作"}
	}
}

// BrowserCLI adds only launch-local options. Keep the scoped host token out
// of argv, terminal history and user configuration. RunDir/mcp is cleared at
// startup, just like managed runtime MCP files.
func (a *App) BrowserCLI(ws string, l *termsess.Launch) error {
	if l.Program != termsess.Codex && l.Program != termsess.Claude || l.Options.Mode == "read-only" || l.Options.Mode == "plan" {
		return nil
	}
	srv, ok := a.browserServer(ws, l.Dir, l.ID)
	if !ok {
		return nil
	}
	env, _ := json.Marshal(srv.Env)
	source := []byte("Object.assign(process.env," + string(env) + ")\n" + browserAdapter)
	sum := sha256.Sum256(source)
	prefix := filepath.Join(a.Layout.RunDir(), "mcp", fmt.Sprintf("browser-%x", sum[:12]))
	if err := fsutil.WriteFile(prefix+".cjs", source, 0600); err != nil {
		return err
	}
	node, _ := json.Marshal(srv.Command)
	script, _ := json.Marshal(prefix + ".cjs")
	if l.Program == termsess.Codex {
		l.BrowserArgs = []string{"-c", "mcp_servers.alcove-browser.command=" + string(node), "-c", "mcp_servers.alcove-browser.args=[" + string(script) + "]"}
	} else {
		server := mcpConfigServer{Command: srv.Command, Args: []string{prefix + ".cjs"}}
		cfg := map[string]any{"mcpServers": map[string]any{"alcove-browser": server}}
		if err := fsutil.WriteJSON(prefix+".json", cfg, 0600); err != nil {
			return err
		}
		l.BrowserArgs = []string{"--mcp-config", prefix + ".json"}
	}
	return nil
}
