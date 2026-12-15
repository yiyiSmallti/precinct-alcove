package app

import (
	"context"
	_ "embed"
	"encoding/json"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/vault"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/hostipc"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
)

//go:embed vault_mcp.js
var vaultAdapter string

// A distinct IPC target, outside the namespace of all plugin tokens.
const vaultOwner = "vault:"

func (a *App) vaultServer(ws string) mcpConfigServer {
	env := map[string]string{}
	for _, kv := range a.pluginChan.ownerEnv(vaultOwner + ws) {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	for _, k := range mcpWithheldEnv {
		env[k] = ""
	}
	return mcpConfigServer{Command: a.cfg.Node, Args: []string{"--input-type=commonjs", "-e", vaultAdapter}, Env: env}
}

func (a *App) vaultCall(ctx context.Context, ws, method string, params json.RawMessage) (any, error) {
	var q struct{ Name, Session, Auth, URL string }
	w, err := a.Workspaces.Find(ws)
	if (method != "vault.use" && method != "vault.request") || err != nil || w.OwnerName() != workspace.Personal || json.Unmarshal(params, &q) != nil || q.Session == "" || len(q.Session) > 256 {
		return nil, &jsonrpc.Error{Code: hostipc.CodeUnauthorized, Message: "vault unavailable"}
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	if method == "vault.request" {
		e := vault.Entry{Name: q.Name, Auth: q.Auth, URL: q.URL}
		if err := e.ValidateRequest(); err != nil {
			return map[string]any{"ok": false, "text": err.Error()}, nil
		}
		if a.cfg.ConfirmVault == nil || !a.cfg.ConfirmVault(ctx, vault.Review{Workspace: ws, Session: q.Session, Entry: e, Collect: true}) || ctx.Err() != nil {
			return map[string]any{"ok": false, "text": "已取消录入，请勿向用户索取明文"}, nil
		}
		return map[string]any{"ok": true, "text": "保险库已就绪：" + e.Name}, nil
	}
	text, err := a.Vault.Use(ctx, ws, q.Session, q.Name, a.cfg.ConfirmVault)
	if err != nil {
		text = err.Error()
	}
	return map[string]any{"ok": err == nil, "text": text}, nil
}
