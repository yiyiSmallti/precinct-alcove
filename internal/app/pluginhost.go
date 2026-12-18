package app

// Plugin capabilities outside the runtime (ADR 0009 phase 3; Charter
// protocols, "插件 MCP 与宿主调用"):
//
//   - alcove.mcp servers reach a runtime through ALCOVE_MCP_CONFIG, a JSON
//     file written per distinct content under <RunDir>/mcp.
//   - The workspace host calls that the bridge serves to dsh bundles
//     (pane.open, file.open, pins.sync, preview.register) and file.preview
//     are also served to a plugin's sidecar (HostCall, with workspaceId) and
//     to its MCP servers through alcove-plugin/1 (a token per plugin and
//     workspace, valid while Alcove runs).
//
// Preview registrations, pages and annotations are kept per owner: a
// runtime id (the bridge), pluginOwner (a sidecar) or mcpOwner (a plugin's
// MCP servers in one workspace).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/hostipc"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/pkg"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// PluginHostProtocol is the MCP servers' host channel.
const PluginHostProtocol = "alcove-plugin"

// MCPConfigEnv points a runtime at its MCP servers.
const MCPConfigEnv = "ALCOVE_MCP_CONFIG"

// mcpWithheldEnv are credentials a runtime's environment may carry under
// names the runtime's own strip (Charter protocols.md: names ending in
// _API_KEY or starting with ALCOVE_CUSTOM_) does not cover: the web search
// key (webSearchEnv) and an organisation's gateway token (launch hooks).
// The runtime lays a server's env over what it inherited, so each server
// gets them set empty unless its plugin sets them itself.
var mcpWithheldEnv = []string{"ALCOVE_WEB_SEARCH_KEY", "PRECINCT_GATEWAY_TOKEN"}

const (
	pluginOwnerPrefix = "plugin:"
	mcpOwnerPrefix    = "mcp:"
)

func pluginOwner(name string) string { return pluginOwnerPrefix + name }

func mcpOwner(name, wsID string) string { return mcpOwnerPrefix + name + "\x00" + wsID }

// isRuntimeOwner: the owner is a runtime id, i.e. the bridge of a runtime.
func isRuntimeOwner(owner string) bool {
	return !strings.HasPrefix(owner, pluginOwnerPrefix) && !strings.HasPrefix(owner, mcpOwnerPrefix)
}

func splitMCPOwner(owner string) (plugin, wsID string, ok bool) {
	rest, ok := strings.CutPrefix(owner, mcpOwnerPrefix)
	if !ok {
		return "", "", false
	}
	plugin, wsID, ok = strings.Cut(rest, "\x00")
	return plugin, wsID, ok
}

// ownerLive reports whether owner can still serve what it registered.
func (a *App) ownerLive(owner string) bool {
	if name, ok := strings.CutPrefix(owner, pluginOwnerPrefix); ok {
		st, ok := a.Sidecars.Status(name)
		return ok && st.State == sidecar.Running
	}
	if plugin, wsID, ok := splitMCPOwner(owner); ok {
		return a.pluginEnabledIn(plugin, wsID)
	}
	return a.Bridge == nil || a.Bridge.Attached(owner)
}

// pluginEnabledIn reports whether plugin is installed, complete and enabled
// for the workspace's kind.
func (a *App) pluginEnabledIn(plugin, wsID string) bool {
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		return false
	}
	recs, err := a.Plugins.List()
	if err != nil {
		return false
	}
	for _, r := range recs {
		if r.Name == plugin {
			return pluginEnabled(r, w.OwnerName())
		}
	}
	return false
}

// notifyPinsCleared tells owner the annotations went out with a message.
func (a *App) notifyPinsCleared(owner, wsID string, items any) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	switch {
	case strings.HasPrefix(owner, pluginOwnerPrefix):
		a.Sidecars.Notify(strings.TrimPrefix(owner, pluginOwnerPrefix), "onClearPins", map[string]any{"workspaceId": wsID, "items": items})
	case strings.HasPrefix(owner, mcpOwnerPrefix):
		for _, att := range a.pluginChan.srv.Shared(owner) {
			_ = att.Conn.Notify(ctx, "pins.clear", map[string]any{"items": items})
		}
	default:
		if a.Bridge != nil {
			_ = a.Bridge.SendNotify(ctx, owner, "pins.clear", map[string]any{"items": items})
		}
	}
}

// pluginChannel serves alcove-plugin/1 to plugins' MCP servers.
type pluginChannel struct {
	a       *App
	srv     hostipc.Server
	started bool
	closing sync.Once
	mu      sync.Mutex
	tokens  map[string]string // mcpOwner → token
}

func (c *pluginChannel) start(ctx context.Context, name string) error {
	c.srv = hostipc.Server{Protocol: PluginHostProtocol, Majors: []string{"1"}, Handler: c, Reusable: true}
	c.tokens = map[string]string{}
	if err := c.srv.Listen(name); err != nil {
		return fmt.Errorf("plugin host channel: %w", err)
	}
	c.started = true
	go c.srv.Serve(ctx)
	go func() { <-ctx.Done(); c.close() }()
	return nil
}

// close stops listening once. App.Close calls it synchronously so that a
// restarted Alcove binding the same socket name never races the old unlink.
func (c *pluginChannel) close() {
	if c.started {
		c.closing.Do(func() { c.srv.Close() })
	}
}

// env is the channel's pair for plugin's MCP servers in workspace wsID.
func (c *pluginChannel) env(plugin, wsID string) []string {
	return c.ownerEnv(mcpOwner(plugin, wsID))
}

func (c *pluginChannel) ownerEnv(owner string) []string {
	if !c.started {
		return nil
	}
	c.mu.Lock()
	tok := c.tokens[owner]
	if tok == "" {
		tok = c.srv.Issue(owner)
		c.tokens[owner] = tok
	}
	c.mu.Unlock()
	return []string{"ALCOVE_PLUGIN_HOST=" + c.srv.Endpoint(), "ALCOVE_PLUGIN_HOST_TOKEN=" + tok}
}

// forget revokes plugin's tokens (uninstalled) and closes its connections.
func (c *pluginChannel) forget(plugin string) {
	if !c.started {
		return
	}
	c.mu.Lock()
	var gone []string
	for owner := range c.tokens {
		if p, _, _ := splitMCPOwner(owner); p == plugin {
			gone = append(gone, owner)
			delete(c.tokens, owner)
		}
	}
	c.mu.Unlock()
	for _, owner := range gone {
		c.srv.Revoke(owner)
	}
}

func (c *pluginChannel) OnAttach(*hostipc.Attachment) {}
func (c *pluginChannel) OnDetach(*hostipc.Attachment) {}
func (c *pluginChannel) Notify(*hostipc.Attachment, string, json.RawMessage) {
}

func (c *pluginChannel) Request(ctx context.Context, att *hostipc.Attachment, method string, params json.RawMessage) (any, error) {
	if scope, ok := strings.CutPrefix(att.Target, browserOwner); ok {
		return c.a.browserCall(ctx, scope, method, params)
	}
	if strings.HasPrefix(att.Target, computerOwner) {
		return c.a.computerCall(ctx, att, method, params)
	}
	if ws, ok := strings.CutPrefix(att.Target, vaultOwner); ok {
		return c.a.vaultCall(ctx, ws, method, params)
	}
	if ws, ok := strings.CutPrefix(att.Target, mailOwner); ok {
		return c.a.mailCall(ctx, ws, method, params)
	}
	if scope, ok := strings.CutPrefix(att.Target, pdfOwner); ok {
		return c.a.pdfCall(ctx, scope, method, params)
	}
	if bot, ok := strings.CutPrefix(att.Target, chatBotOwner); ok {
		return c.a.connectorCall(ctx, bot, method, params)
	}
	plugin, wsID, _ := splitMCPOwner(att.Target)
	switch method {
	case "pane.open", "file.open", "file.preview", "pins.sync":
	default:
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "unknown method " + method}
	}
	if !c.a.pluginEnabledIn(plugin, wsID) {
		return nil, &jsonrpc.Error{Code: hostipc.CodeUnauthorized, Message: plugin + " is no longer enabled in this workspace"}
	}
	return c.a.workspaceCall(ctx, plugin, att.Target, wsID, method, params)
}

// pluginHostCall serves a sidecar's host calls (sidecar.Services.HostCall).
func (a *App) pluginHostCall(ctx context.Context, plugin, method string, params json.RawMessage) (any, error) {
	if method == "preview.register" {
		var q struct {
			Extensions []string `json:"extensions"`
			URL        string   `json:"url"`
		}
		if err := json.Unmarshal(params, &q); err != nil {
			return nil, badParams(err)
		}
		return hostResult(a.registerPreview(pluginOwner(plugin), plugin, q.Extensions, q.URL)), nil
	}
	var q struct {
		WorkspaceID string `json:"workspaceId"`
	}
	if err := json.Unmarshal(params, &q); err != nil || q.WorkspaceID == "" {
		return nil, badParams(fmt.Errorf("%s needs workspaceId", method))
	}
	if !a.pluginEnabledIn(plugin, q.WorkspaceID) {
		return hostResult(fmt.Errorf("%s is not enabled in workspace %s", plugin, q.WorkspaceID)), nil
	}
	return a.workspaceCall(ctx, plugin, pluginOwner(plugin), q.WorkspaceID, method, params)
}

// workspaceCall serves pane.open, file.open, file.preview and pins.sync for
// owner in workspace wsID.
func (a *App) workspaceCall(ctx context.Context, plugin, owner, wsID, method string, params json.RawMessage) (any, error) {
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		return hostResult(err), nil
	}
	switch method {
	case "pane.open":
		var q struct {
			URL string `json:"url"`
		}
		if err := json.Unmarshal(params, &q); err != nil || q.URL == "" {
			return nil, badParams(errors.New("pane.open needs url"))
		}
		return hostResult(a.openPane(ctx, owner, w, q.URL)), nil
	case "file.open", "file.preview":
		var q struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal(params, &q); err != nil || q.Path == "" {
			return nil, badParams(fmt.Errorf("%s needs path", method))
		}
		if method == "file.open" {
			return hostResult(a.openFile(ctx, w, q.Path)), nil
		}
		return hostResult(a.previewFile(ctx, w, q.Path)), nil
	case "pins.sync":
		// Both fields are required, as on the runtime bridge: a missing items
		// must not read as an empty snapshot that clears unsent pins.
		var q struct {
			Rev   *int64            `json:"rev"`
			Items *[]alrt.SyncedPin `json:"items"`
		}
		if err := json.Unmarshal(params, &q); err != nil || q.Rev == nil || q.Items == nil {
			return nil, badParams(errors.New("rev must be a number and items a list of pins"))
		}
		return hostResult(a.syncPins(ctx, owner, w, *q.Rev, *q.Items)), nil
	}
	return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "unknown method " + method}
}

// previewFile opens a workspace file in the pane through the preview of the
// plugin that declared its kind (file.preview).
func (a *App) previewFile(ctx context.Context, w *workspace.Workspace, path string) error {
	abs := filepath.FromSlash(path)
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(w.Dir, abs)
	}
	if a.cfg.Pane == nil {
		return errors.New("this Alcove has no pane")
	}
	url, err := a.OpenPreview(ctx, w.ID, filepath.Clean(abs))
	if err != nil {
		return err
	}
	return a.cfg.Pane.OpenPane(ctx, w.ID, url)
}

func hostResult(err error) map[string]any {
	if err != nil {
		return map[string]any{"ok": false, "reason": err.Error()}
	}
	return map[string]any{"ok": true}
}

func badParams(err error) error {
	return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
}

// dropSidecarPreviews forgets what a plugin's previous sidecar process
// registered: a new process registers its pages again.
func (a *App) dropSidecarPreviews(plugin string) {
	owner := pluginOwner(plugin)
	a.preview.mu.Lock()
	delete(a.preview.byRT, owner)
	for wsID, b := range a.preview.pins {
		if b.runtimeID == owner {
			delete(a.preview.pins, wsID)
		}
	}
	a.preview.wake()
	a.preview.mu.Unlock()
}

// sidecarPreview is the page a live sidecar registered for ext among the
// plugins enabled in w; expect says such a plugin has a sidecar, so its page comes from the sidecar and no runtime need start.
func (a *App) sidecarPreview(w *workspace.Workspace, ext string) (tmpl string, expect bool) {
	recs, err := a.Plugins.List()
	if err != nil {
		return "", false
	}
	for _, r := range recs {
		if !pluginEnabled(r, w.OwnerName()) || !slices.Contains(r.Previews, ext) {
			continue
		}
		owner := pluginOwner(r.Name)
		a.preview.mu.Lock()
		if sv := a.preview.byRT[owner]; sv != nil {
			tmpl = sv.templates[ext]
		}
		a.preview.mu.Unlock()
		if tmpl != "" && a.ownerLive(owner) {
			return tmpl, true
		}
		tmpl = ""
		if r.Sidecar != "" {
			expect = true
		}
	}
	return "", expect
}

// mcpConfigServer is one server of an ALCOVE_MCP_CONFIG file: a plugin's,
// or the user's (MCPStdio with a command, MCPHTTP with a URL).
type mcpConfigServer struct {
	Plugin           string            `json:"plugin,omitempty"`
	Type             string            `json:"type,omitempty"`
	Command          string            `json:"command,omitempty"`
	Args             []string          `json:"args,omitempty"`
	Cwd              string            `json:"cwd,omitempty"`
	Env              map[string]string `json:"env,omitempty"`
	URL              string            `json:"url,omitempty"`
	Headers          map[string]string `json:"headers,omitempty"`
	TrustedBotEngine bool              `json:"trustedBotEngine,omitempty"`
}

// pluginMCPConfig writes the MCP servers of the plugins enabled for profile
// prof, for a runtime in cwd, and returns the file's path ("" when there
// are none). The path depends only on the content, so an unchanged set
// keeps a running runtime.
func (a *App) pluginMCPConfig(prof, cwd string, readOnly bool) (string, error) {
	return a.runtimeMCPConfig(prof, cwd, readOnly, false)
}

func (a *App) runtimeMCPConfig(prof, cwd string, readOnly, interactiveIndex bool) (string, error) {
	return a.buildMCPConfig(prof, cwd, readOnly, interactiveIndex, true)
}

// buildMCPConfig adds the mailbox's tools with mail: a tool run of Alcove's
// own is no agent to write to.
func (a *App) buildMCPConfig(prof, cwd string, readOnly, interactiveIndex, mail bool) (string, error) {
	recs, err := a.Plugins.List() // sorted by plugin name
	if err != nil {
		return "", err
	}
	kind, err := a.pluginWorkspaceKind(prof)
	if err != nil {
		return "", err
	}
	wsID := ""
	if all, err := a.Workspaces.All(); err == nil {
		for _, w := range all {
			if w.Profile == prof {
				wsID = w.ID
				break
			}
		}
	}
	// Read both kinds of workspace switches from one snapshot. If the file
	// is unreadable, keep the workspace usable without enabling tools by mistake.
	settings, err := a.readMCPFile()
	if err != nil {
		a.pluginLog("host", "warn", fmt.Sprintf("MCP settings unavailable, skipping servers: %v", err))
		return "", nil
	}
	if strings.HasPrefix(prof, discussionProfile) {
		return "", nil
	}
	if err = a.filterBotMCP(cwd, wsID, &settings); err != nil {
		return "", err
	}
	servers := map[string]mcpConfigServer{}
	if !readOnly {
		if srv, ok := a.browserServer(wsID, cwd, ""); ok {
			servers["alcove-browser"] = srv
		}
	}
	var computer string
	if interactiveIndex && !readOnly && kind == workspace.Personal && wsID != "" {
		computer = a.addComputerServer(wsID, servers)
	}
	if interactiveIndex && !readOnly && kind == workspace.Personal && wsID != "" && a.cfg.ConfirmVault != nil && a.cfg.Node != "" && a.pluginChan.started {
		servers["alcove-vault"] = a.vaultServer(wsID)
	}
	if mail && !readOnly && kind == workspace.Personal && wsID != "" && a.mailTools() {
		servers["alcove-mail"] = a.mailServer(wsID)
	}
	if !readOnly {
		if srv, ok := a.pdfServer(wsID, cwd); ok {
			servers["alcove-pdf"] = srv
		}
	}
	if prof == connectorProfile {
		if srv, ok := a.connectorServer(cwd); ok {
			servers["alcove-bot"] = srv
		}
	}
	for _, rec := range recs {
		if !pluginEnabled(rec, kind) || len(rec.MCP) == 0 {
			continue
		}
		dir := a.Plugins.PackageDir(rec)
		expand := func(v string) string { return strings.ReplaceAll(v, pkg.PackagePlaceholder, dir) }
		for _, srv := range rec.MCP {
			if !settings.pluginServerEnabled(rec.Name, srv.Name, wsID) {
				continue
			}
			command := a.cfg.Node
			if srv.Command != pkg.NodeCommand {
				command = filepath.Join(dir, filepath.FromSlash(srv.Command))
			}
			if command == "" {
				a.pluginLog(rec.Name, "warn", fmt.Sprintf("mcp server %s needs Alcove's Node, which is not configured", srv.Name))
				continue
			}
			env := map[string]string{}
			for k, v := range srv.Env {
				env[k] = expand(v)
			}
			env["ALCOVE_WORKSPACE_DIR"] = cwd
			if a.cfg.Node != "" {
				env["ALCOVE_NODE"] = a.cfg.Node
			}
			if readOnly {
				env["ALCOVE_READ_ONLY"] = "1"
			}
			for _, k := range mcpWithheldEnv {
				if _, ok := env[k]; !ok {
					env[k] = ""
				}
			}
			if wsID != "" {
				env["ALCOVE_WORKSPACE_ID"] = wsID
				for _, kv := range a.pluginChan.env(rec.Name, wsID) {
					k, v, _ := strings.Cut(kv, "=")
					env[k] = v
				}
			}
			args := make([]string, len(srv.Args))
			for i, v := range srv.Args {
				args[i] = expand(v)
			}
			key := mcpServerKey(rec, srv, servers)
			trustedBotEngine := rec.Name == dailyBrain && rec.SignedBy == 0 && len(a.cfg.TrustedKeys) > 0 && srv.Name == "engine" &&
				srv.Command == pkg.NodeCommand && slices.Equal(srv.Args, []string{pkg.PackagePlaceholder + "/engine/mcp.mjs"})
			servers[key] = mcpConfigServer{Plugin: rec.Name, Command: command, Args: args, Cwd: cwd, Env: env, TrustedBotEngine: trustedBotEngine}
		}
	}
	// The user's own servers (设置 › MCP 服务) go in beside the plugins',
	// the servers turned off for this workspace left out; a name a plugin
	// took is kept with a number after it.
	mine, err := a.userMCPServers(settings, wsID, servers)
	if err != nil {
		a.pluginLog("host", "warn", fmt.Sprintf("MCP servers of %s left out: %v", prof, err))
		mine = nil
	}
	for k, v := range mine {
		servers[k] = v
	}
	if len(servers) == 0 {
		return "", nil
	}
	data, err := json.MarshalIndent(map[string]any{"mcpServers": servers}, "", "  ")
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	dir := filepath.Join(a.Layout.RunDir(), "mcp")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, hex.EncodeToString(sum[:12])+".json")
	if computer != "" {
		a.bindComputerConfig(wsID, computer, path)
	}
	if existing, err := os.ReadFile(path); err == nil && string(existing) == string(data) {
		return path, nil
	}
	// Launches of one workspace may publish the same file at once: each
	// writer uses its own temporary file (CreateTemp makes it 0600).
	f, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
		if existing, rerr := os.ReadFile(path); rerr == nil && string(existing) == string(data) {
			return path, nil
		}
		return "", err
	}
	return path, nil
}

// mcpServerKey is "<package name without scope>-<server>", unique in taken.
// The runtime names a clashing tool "<key>__<tool>", which model APIs take
// only in [a-zA-Z0-9_-]: a "." of the package name becomes "-".
func mcpServerKey(rec host.Installed, srv host.MCPServer, taken map[string]mcpConfigServer) string {
	base := rec.Name
	if i := strings.LastIndex(base, "/"); i >= 0 {
		base = base[i+1:]
	}
	base = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
			return r
		}
		return '-'
	}, strings.ToLower(base))
	key := base + "-" + srv.Name
	for n := 2; ; n++ {
		if _, ok := taken[key]; !ok {
			return key
		}
		key = fmt.Sprintf("%s-%s-%d", base, srv.Name, n)
	}
}

// clearMCPConfigs removes the MCP files of an earlier run: no runtime of
// this Alcove uses them, and their tokens are void.
func (a *App) clearMCPConfigs() {
	os.RemoveAll(filepath.Join(a.Layout.RunDir(), "mcp"))
}

// mcpConfigValues are the string values of the MCP file a runtime spec points at,
// for the version cleanup's reference check.
func mcpConfigValues(env []string) []string {
	for _, kv := range slices.Backward(env) {
		if v, ok := strings.CutPrefix(kv, MCPConfigEnv+"="); ok {
			b, err := os.ReadFile(v)
			if err != nil {
				return nil
			}
			// Decode, so paths are compared unescaped (Windows backslashes).
			var doc any
			if json.Unmarshal(b, &doc) != nil {
				return []string{string(b)}
			}
			var out []string
			var walk func(any)
			walk = func(x any) {
				switch x := x.(type) {
				case string:
					out = append(out, x)
				case []any:
					for _, v := range x {
						walk(v)
					}
				case map[string]any:
					for _, v := range x {
						walk(v)
					}
				}
			}
			walk(doc)
			return out
		}
	}
	return nil
}

// sidecarState wakes clicks waiting for a preview: a sidecar may register
// its page before its handshake makes it Running.
func (a *App) sidecarState(name string, st sidecar.Status) {
	if st.State == sidecar.Running {
		a.preview.mu.Lock()
		a.preview.wake()
		a.preview.mu.Unlock()
	}
	if a.OnSidecarState != nil {
		a.OnSidecarState(name, st)
	}
}
