package app

// MCP management (设置 › MCP 服务): the servers plugins declare
// (alcove.mcp, read-only here) and the ones the user adds, stdio or HTTP.
// A user's servers reach a runtime the way a plugin's do, through
// ALCOVE_MCP_CONFIG (pluginhost.go), merged per workspace; the servers
// turned off for a workspace are left out of the file.
//
// A value that looks like a credential (an env name with KEY, SECRET or
// TOKEN in it, an Authorization header) is kept in the system credential
// store and never written to mcp.json; the file keeps only which values are
// secrets. A launch gets them, the file and the page do not.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/pkg"
)

// The transports an MCP server speaks.
const (
	MCPStdio = "stdio"
	MCPHTTP  = "http"
)

// mcpProtocol is the MCP version Alcove speaks when it tests a server
// (precinct-index lib/mcp.js and the runtimes' adapters use the same).
const mcpProtocol = "2025-06-18"

// Errors the MCP page shows as is.
var (
	ErrMCPName  = errors.New("名字只能用小写字母、数字和连字符")
	ErrMCPTaken = errors.New("同名的服务已经在了")
	ErrMCPRead  = errors.New("插件带来的服务只能停用")
)

// mcpNameRe is what a server may be called: the runtime prefixes its tools
// with it, so it has to be what a tool name may hold.
var mcpNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// MCPVar is one environment variable or one request header. Secret values
// live in the system credential store: the file keeps the name and a mark.
type MCPVar struct {
	Key    string `json:"key"`
	Value  string `json:"value,omitempty"`
	Secret bool   `json:"secret,omitempty"`
}

// MCPServer is one MCP server, the user's or a plugin's.
type MCPServer struct {
	BridgeID string `json:"bridgeId,omitempty"`
	OAuth    bool   `json:"oauth,omitempty"`

	Name    string   `json:"name"`
	Type    string   `json:"type"` // MCPStdio or MCPHTTP
	Command string   `json:"command,omitempty"`
	Args    []string `json:"args,omitempty"`
	Env     []MCPVar `json:"env,omitempty"`
	URL     string   `json:"url,omitempty"`
	Headers []MCPVar `json:"headers,omitempty"`
	// Off are the workspaces the server is not used in; none is every
	// workspace.
	Off []string `json:"off,omitempty"`
	// On, when there are any, are the only workspaces the server is used in:
	// those a project's own server was imported for.
	On []string `json:"on,omitempty"`

	// Plugin is the plugin that declares it, set on a read-only entry; an
	// empty Plugin is the user's own server. Enabled is for the workspace
	// the list was read for, and Tools, when a test ran, what it listed.
	Plugin  string   `json:"-"`
	Enabled bool     `json:"-"`
	Tools   []string `json:"-"`
	Status  string   `json:"-"` // "", "ok" or "err"
	Reason  string   `json:"-"`
}

// mcpFile is what mcp.json holds.
type mcpFile struct {
	Servers []MCPServer `json:"servers"`
	// PluginOff turns a plugin's servers off per workspace:
	// "plugin|server" → workspace ids.
	PluginOff map[string][]string `json:"pluginOff,omitempty"`
}

func (v MCPServer) enabledIn(wsID string) bool {
	return !containsString(v.Off, wsID) && (len(v.On) == 0 || containsString(v.On, wsID))
}

func (f mcpFile) pluginServerEnabled(plugin, name, wsID string) bool {
	return !containsString(f.PluginOff[mcpKey(plugin, name)], wsID)
}

func (a *App) mcpPath() string { return filepath.Join(a.Layout.Root, "mcp.json") }

// mcpKey names a server: a plugin's by its plugin, the user's alone.
func mcpKey(plugin, name string) string {
	if plugin == "" {
		return name
	}
	return plugin + "|" + name
}

func (a *App) readMCPFile() (mcpFile, error) {
	var f mcpFile
	err := fsutil.ReadJSON(a.mcpPath(), &f)
	if errors.Is(err, os.ErrNotExist) {
		return mcpFile{}, nil
	}
	return f, err
}

func (a *App) writeMCPFile(f mcpFile) error {
	sort.SliceStable(f.Servers, func(i, j int) bool { return f.Servers[i].Name < f.Servers[j].Name })
	return fsutil.WriteJSON(a.mcpPath(), f, 0o600)
}

// mcpSecretKey is where a secret value of a server is kept.
func mcpSecretKey(plugin, name, kind, key string) string {
	return "mcp/" + mcpKey(plugin, name) + "/" + kind + "/" + key
}

// looksSecret reports whether a variable or header name carries a
// credential, so that its value is kept out of the file.
func looksSecret(key string) bool {
	k := strings.ToUpper(key)
	switch k {
	case "AUTHORIZATION", "PROXY_AUTHORIZATION", "COOKIE", "X_API_KEY", "API-KEY", "X-AUTH-TOKEN":
		return true
	}
	for _, word := range []string{"KEY", "SECRET", "TOKEN", "PASSWORD", "PASSWD", "CREDENTIAL", "AUTH"} {
		if strings.Contains(k, word) {
			return true
		}
	}
	return false
}

// keepMCPSecrets moves what looks like a credential of server v into the
// credential store, and reports v with only the marks left.
func (a *App) keepMCPSecrets(plugin string, v MCPServer) (MCPServer, error) {
	for _, set := range []struct {
		kind string
		vars []MCPVar
	}{{"env", v.Env}, {"header", v.Headers}} {
		for _, kv := range set.vars {
			if (kv.Secret && kv.Value == "") || (!kv.Secret && !looksSecret(kv.Key)) {
				continue
			}
			if err := a.cfg.Secrets.Set(mcpSecretKey(plugin, v.Name, set.kind, kv.Key), []byte(kv.Value)); err != nil {
				return v, fmt.Errorf("把 %s 存进钥匙串：%w", kv.Key, err)
			}
		}
	}
	for i, kv := range v.Env {
		if kv.Secret || looksSecret(kv.Key) {
			v.Env[i].Secret, v.Env[i].Value = true, ""
		}
	}
	for i, kv := range v.Headers {
		if kv.Secret || looksSecret(kv.Key) {
			v.Headers[i].Secret, v.Headers[i].Value = true, ""
		}
	}
	return v, nil
}

// mcpValues are the variables of server v with the secrets read back.
func (a *App) mcpValues(plugin string, v MCPServer) (env, headers map[string]string, err error) {
	read := func(kind string, vars []MCPVar) (map[string]string, error) {
		out := map[string]string{}
		for _, kv := range vars {
			if kv.Key == "" {
				continue
			}
			if !kv.Secret {
				out[kv.Key] = kv.Value
				continue
			}
			b, err := a.cfg.Secrets.Get(mcpSecretKey(plugin, v.Name, kind, kv.Key))
			switch {
			case errors.Is(err, credentials.ErrNotFound):
				out[kv.Key] = ""
			case err != nil:
				return nil, fmt.Errorf("%s 的 %s 读不出来：%w", v.Name, kv.Key, err)
			default:
				out[kv.Key] = string(b)
			}
		}
		return out, nil
	}
	if env, err = read("env", v.Env); err != nil {
		return nil, nil, err
	}
	if headers, err = read("header", v.Headers); err != nil {
		return nil, nil, err
	}
	return env, headers, nil
}

// MCPServers are the MCP servers workspace wsID has: the user's and the
// enabled plugins' declarations, by name, the user's first among equals.
func (a *App) MCPServers(wsID string) ([]MCPServer, error) {
	f, err := a.readMCPFile()
	if err != nil {
		return nil, err
	}
	var out []MCPServer
	for _, v := range f.Servers {
		v.Enabled = v.enabledIn(wsID)
		if v.Type == "" {
			v.Type = MCPStdio
		}
		out = append(out, v)
	}
	recs, err := a.Plugins.List()
	if err != nil {
		return nil, err
	}
	kind, err := a.pluginWorkspaceKindFor(wsID)
	if err != nil {
		return nil, err
	}
	for _, rec := range recs {
		if !pluginEnabled(rec, kind) || len(rec.MCP) == 0 {
			continue
		}
		for _, srv := range rec.MCP {
			v := MCPServer{Name: srv.Name, Type: MCPStdio, Plugin: rec.Name}
			v.Enabled = f.pluginServerEnabled(rec.Name, srv.Name, wsID)
			var env []MCPVar
			for k := range srv.Env {
				env = append(env, MCPVar{Key: k, Value: "<由插件设置>"})
			}
			sort.Slice(env, func(i, j int) bool { return env[i].Key < env[j].Key })
			v.Env = env
			if command, args, ok := pluginMCPCommand(a, rec, srv); ok {
				v.Command, v.Args = command, args
			}
			out = append(out, v)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if (out[i].Plugin == "") != (out[j].Plugin == "") {
			return out[i].Plugin == ""
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// pluginMCPCommand is how a plugin's server is started, as
// pluginMCPConfig writes it.
func pluginMCPCommand(a *App, rec host.Installed, srv host.MCPServer) (string, []string, bool) {
	dir := a.Plugins.PackageDir(rec)
	expand := func(v string) string { return strings.ReplaceAll(v, pkg.PackagePlaceholder, dir) }
	command := a.cfg.Node
	if srv.Command != pkg.NodeCommand {
		if srv.Command == "" {
			return "", nil, false
		}
		command = filepath.Join(dir, filepath.FromSlash(srv.Command))
	}
	if command == "" {
		return "", nil, false
	}
	args := make([]string, len(srv.Args))
	for i, v := range srv.Args {
		args[i] = expand(v)
	}
	return command, args, true
}

func (a *App) pluginWorkspaceKindFor(wsID string) (string, error) {
	if wsID == "" {
		return a.pluginWorkspaceKind("")
	}
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		return "", err
	}
	return w.OwnerName(), nil
}

func containsString(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// SaveMCPServer adds or changes one of the user's servers. Secrets among its
// values go to the credential store, never to mcp.json.
func (a *App) SaveMCPServer(v MCPServer) error { return a.saveMCPServer(v, false) }

func (a *App) AddMCPServer(v MCPServer) error { return a.saveMCPServer(v, true) }

func (a *App) saveMCPServer(v MCPServer, add bool) error {
	v.Name = strings.ToLower(strings.TrimSpace(v.Name))
	if !mcpNameRe.MatchString(v.Name) {
		return ErrMCPName
	}
	v.Plugin, v.Enabled, v.Tools, v.Status, v.Reason = "", true, nil, "", ""
	if v.Type == "" {
		v.Type = MCPStdio
	}
	v.OAuth, v.BridgeID = false, ""
	switch v.Type {
	case MCPStdio:
		v.Command = strings.TrimSpace(v.Command)
		if v.Command == "" {
			return errors.New("stdio 服务要填启动命令")
		}
		v.URL, v.Headers = "", nil
	case MCPHTTP:
		v.URL = strings.TrimSpace(v.URL)
		if !strings.HasPrefix(v.URL, "http://") && !strings.HasPrefix(v.URL, "https://") {
			return errors.New("HTTP 服务要填以 http:// 或 https:// 开头的地址")
		}
		v.Command, v.Args, v.Env = "", nil, nil
	default:
		return errors.New("服务类型只能是 stdio 或 HTTP")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	f, err := a.readMCPFile()
	if err != nil {
		return err
	}
	index := -1
	var old MCPServer
	for i, existing := range f.Servers {
		if existing.Name != v.Name {
			continue
		}
		if add {
			return ErrMCPTaken
		}
		index, old = i, existing
		v.BridgeID, v.Off, v.On = old.BridgeID, old.Off, old.On
		v.OAuth = old.OAuth && old.URL == v.URL
		break
	}
	if v.OAuth {
		for _, h := range v.Headers {
			if strings.EqualFold(h.Key, "Authorization") {
				return errors.New("请先退出浏览器登录，再设置 Authorization 请求头")
			}
		}
	}
	if err := checkKeptMCPSecrets(old, v); err != nil {
		return err
	}
	if v, err = a.keepMCPSecrets("", v); err != nil {
		return err
	}
	if err := a.bindBridge(v); err != nil {
		return err
	}
	if index >= 0 {
		f.Servers[index] = v
	} else {
		f.Servers = append(f.Servers, v)
	}
	if err := a.writeMCPFile(f); err != nil {
		_ = a.bindBridge(old)
		return err
	}
	if old.OAuth && !v.OAuth {
		a.clearOAuth(old)
	}
	return nil
}

// DeleteMCPServer removes one of the user's servers and its secrets.
func (a *App) DeleteMCPServer(name string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	f, err := a.readMCPFile()
	if err != nil {
		return err
	}
	var kept []MCPServer
	var gone *MCPServer
	for _, v := range f.Servers {
		if v.Name == name {
			v := v
			gone = &v
			continue
		}
		kept = append(kept, v)
	}
	if gone == nil {
		return nil
	}
	if gone.BridgeID != "" {
		rows, err := a.ScanAgentMCP(name)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if r.Published || r.Stale {
				return fmt.Errorf("请先从 %s 撤回分发，再删除服务", r.Target.Name)
			}
		}
	}
	f.Servers = kept
	if err := a.writeMCPFile(f); err != nil {
		return err
	}
	if gone.BridgeID != "" {
		_ = a.cfg.Secrets.Delete(a.bridgeKey(*gone))
		a.clearOAuth(*gone)
	}
	for _, kv := range gone.Env {
		if kv.Secret {
			_ = a.cfg.Secrets.Delete(mcpSecretKey("", name, "env", kv.Key))
		}
	}
	for _, kv := range gone.Headers {
		if kv.Secret {
			_ = a.cfg.Secrets.Delete(mcpSecretKey("", name, "header", kv.Key))
		}
	}
	return nil
}

// SetMCPServerEnabled turns a server on or off for workspace wsID, the
// user's or a plugin's.
func (a *App) SetMCPServerEnabled(plugin, name, wsID string, on bool) error {
	if wsID == "" {
		return errors.New("先选一个工作区")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	f, err := a.readMCPFile()
	if err != nil {
		return err
	}
	if plugin != "" {
		if f.PluginOff == nil {
			f.PluginOff = map[string][]string{}
		}
		key := mcpKey(plugin, name)
		f.PluginOff[key] = setMembership(f.PluginOff[key], wsID, !on)
		if len(f.PluginOff[key]) == 0 {
			delete(f.PluginOff, key)
		}
		return a.writeMCPFile(f)
	}
	found := false
	for i := range f.Servers {
		if f.Servers[i].Name == name {
			f.Servers[i].Off = setMembership(f.Servers[i].Off, wsID, !on)
			if on && len(f.Servers[i].On) > 0 {
				f.Servers[i].On = setMembership(f.Servers[i].On, wsID, true)
			}
			found = true
		}
	}
	if !found {
		return ErrMCPRead
	}
	return a.writeMCPFile(f)
}

// setMembership is list with v added (on) or left out.
func setMembership(list []string, v string, on bool) []string {
	var out []string
	for _, x := range list {
		if x != v {
			out = append(out, x)
		}
	}
	if on {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

// ImportMCPServers adds the servers of an mcpServers document (the shape
// every MCP client uses) or of mcp add commands, and reports the names that
// went in.
func (a *App) ImportMCPServers(text string) ([]string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, errors.New("先粘一段 mcpServers 配置或 mcp add 命令")
	}
	if IsMCPCommand(text) {
		return a.addMCPCommands(text)
	}
	var doc struct {
		MCPServers map[string]struct {
			Type    string            `json:"type"`
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(text), &doc); err != nil {
		// A bare map of servers is accepted too.
		var bare map[string]struct {
			Type    string            `json:"type"`
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		}
		if err2 := json.Unmarshal([]byte(text), &bare); err2 != nil {
			return nil, errors.New("这段 JSON 读不出来，要 mcpServers 那样的结构")
		}
		doc.MCPServers = bare
	}
	if len(doc.MCPServers) == 0 {
		return nil, errors.New("这段 JSON 里没有 mcpServers 项")
	}
	names := make([]string, 0, len(doc.MCPServers))
	for name := range doc.MCPServers {
		names = append(names, name)
	}
	sort.Strings(names)
	var added []string
	for _, name := range names {
		in := doc.MCPServers[name]
		v := MCPServer{Name: name, Type: MCPStdio}
		switch {
		case in.URL != "":
			v.Type, v.URL = MCPHTTP, in.URL
			for k, val := range in.Headers {
				v.Headers = append(v.Headers, MCPVar{Key: k, Value: val})
			}
		default:
			v.Command, v.Args = in.Command, in.Args
			for k, val := range in.Env {
				v.Env = append(v.Env, MCPVar{Key: k, Value: val})
			}
		}
		sort.Slice(v.Env, func(i, j int) bool { return v.Env[i].Key < v.Env[j].Key })
		sort.Slice(v.Headers, func(i, j int) bool { return v.Headers[i].Key < v.Headers[j].Key })
		if v.Type == "sse" || v.Type == "streamable-http" {
			v.Type = MCPHTTP
		}
		if err := a.AddMCPServer(v); err != nil {
			return added, fmt.Errorf("%s：%w", name, err)
		}
		added = append(added, v.Name)
	}
	return added, nil
}

// mcpTestTimeout bounds one connection test.
const mcpTestTimeout = 20 * time.Second

// MCPTest is what one test of a server found.
type MCPTest struct {
	OK     bool
	Tools  []string
	Reason string
}

// TestMCPServer starts server (the user's, or plugin's read-only one),
// initializes the connection and lists its tools. A plugin's server is looked
// up in workspace wsID, the one whose list showed it: plugins are enabled per
// workspace kind, so another workspace may not have it.
func (a *App) TestMCPServer(ctx context.Context, wsID, plugin, name string) MCPTest {
	ctx, cancel := context.WithTimeout(ctx, mcpTestTimeout)
	defer cancel()
	var v MCPServer
	if plugin == "" {
		f, err := a.readMCPFile()
		if err != nil {
			return MCPTest{Reason: describeMCP(err)}
		}
		for _, s := range f.Servers {
			if s.Name == name {
				v = s
			}
		}
		if v.Name == "" {
			return MCPTest{Reason: "找不到这个服务"}
		}
	} else {
		list, err := a.MCPServers(wsID)
		if err != nil {
			return MCPTest{Reason: describeMCP(err)}
		}
		for _, s := range list {
			if s.Plugin == plugin && s.Name == name {
				v = s
			}
		}
		if v.Name == "" {
			return MCPTest{Reason: "这个插件现在没有声明的服务"}
		}
	}
	env, headers, err := a.mcpValues(plugin, v)
	if err != nil {
		return MCPTest{Reason: describeMCP(err)}
	}
	if err := a.mcpAuthHeaders(ctx, v, headers); err != nil {
		return MCPTest{Reason: err.Error()}
	}
	tools, err := a.probeMCP(ctx, v, env, headers, filepath.Join(a.Layout.Root, "run", "mcp-probe"))
	if err != nil {
		return MCPTest{Reason: describeMCP(err)}
	}
	return MCPTest{OK: true, Tools: tools}
}

// describeMCP turns a start-up failure into what a person can act on.
func describeMCP(err error) string {
	var execErr *exec.Error
	var pathErr *os.PathError
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return "找不到要启动的命令，检查命令名或 PATH"
	case errors.As(err, &execErr):
		return "无法启动「" + execErr.Name + "」：" + execErr.Err.Error()
	case errors.As(err, &pathErr):
		if errors.Is(pathErr.Err, os.ErrNotExist) {
			return "找不到 " + pathErr.Path
		}
		if errors.Is(pathErr.Err, os.ErrPermission) {
			return "没有权限运行 " + pathErr.Path
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "等了 20 秒还没有回应，服务可能没启动起来"
	}
	var rpcErr *jsonrpc.Error
	if errors.As(err, &rpcErr) {
		return "服务拒绝了请求：" + rpcErr.Message
	}
	msg := err.Error()
	if strings.Contains(msg, "initialize") {
		return "服务没有完成 MCP 握手：" + msg
	}
	if strings.Contains(msg, "EOF") || strings.Contains(msg, "exited") {
		return "服务起来后立刻退出了，可能是命令或参数不对（" + msg + "）"
	}
	return msg
}

// probeMCP speaks MCP to server v: initialize, initialized, tools/list.
func (a *App) probeMCP(ctx context.Context, v MCPServer, env, headers map[string]string, workDir string) ([]string, error) {
	switch v.Type {
	case MCPHTTP:
		return probeMCPHTTP(ctx, v.URL, headers)
	default:
		return probeMCPStdio(ctx, v, env, workDir)
	}
}

// probeEnv is the environment a probed server gets: Alcove's own, without
// the variables the runtimes strip, with its own over them.
func probeEnv(env map[string]string) []string {
	out := make([]string, 0, len(os.Environ())+len(env))
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		up := strings.ToUpper(key)
		if strings.HasSuffix(up, "_API_KEY") || strings.HasPrefix(up, "ALCOVE_CUSTOM_") || up == MCPConfigEnv || up == "ALCOVE_PLUGIN_HOST_TOKEN" {
			continue
		}
		out = append(out, kv)
	}
	for k, val := range env {
		out = append(out, k+"="+val)
	}
	sort.Strings(out)
	return out
}

func probeMCPStdio(ctx context.Context, v MCPServer, env map[string]string, workDir string) ([]string, error) {
	if workDir != "" {
		_ = os.MkdirAll(workDir, 0o700)
	}
	cmd := exec.Command(v.Command, v.Args...)
	cmd.Env = probeEnv(env)
	cmd.Dir = workDir
	cmd.Stderr = io.Discard
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	defer func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}()
	conn := jsonrpc.New(stdout, stdin, nil)
	go func() { _ = conn.Serve(ctx) }()
	return mcpHandshake(ctx, conn)
}

// mcpHandshake is the part of a session that lists the tools.
func mcpHandshake(ctx context.Context, conn *jsonrpc.Conn) ([]string, error) {
	var init struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	err := conn.Call(ctx, "initialize", map[string]any{
		"protocolVersion": mcpProtocol,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]string{"name": "alcove", "version": "test"},
	}, &init)
	if err != nil {
		return nil, fmt.Errorf("initialize: %w", err)
	}
	if err := conn.Notify(ctx, "notifications/initialized", map[string]any{}); err != nil {
		return nil, err
	}
	var list struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := conn.Call(ctx, "tools/list", map[string]any{}, &list); err != nil {
		return nil, fmt.Errorf("tools/list: %w", err)
	}
	names := make([]string, 0, len(list.Tools))
	for _, t := range list.Tools {
		names = append(names, t.Name)
	}
	sort.Strings(names)
	return names, nil
}

// probeMCPHTTP is the same over the streamable HTTP transport: one POST per
// message, the answer JSON or a server-sent event.
func probeMCPHTTP(ctx context.Context, url string, headers map[string]string) ([]string, error) {
	client := &http.Client{Timeout: mcpTestTimeout, CheckRedirect: noMCPRedirect}
	var session, protocol string
	send := func(body map[string]any) (json.RawMessage, error) {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		req.Header.Set("content-type", "application/json")
		req.Header.Set("accept", "application/json, text/event-stream")
		if protocol != "" {
			req.Header.Set("mcp-protocol-version", protocol)
		}
		if session != "" {
			req.Header.Set("mcp-session-id", session)
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		res, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		if id := res.Header.Get("mcp-session-id"); id != "" {
			session = id
		}
		id, ok := body["id"]
		if !ok {
			return mcpHTTPAnswer(res, nil, nil)
		}
		raw, _ := json.Marshal(id)
		return mcpHTTPAnswer(res, raw, nil)
	}
	if data, err := send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize",
		"params": map[string]any{"protocolVersion": mcpProtocol, "capabilities": map[string]any{},
			"clientInfo": map[string]string{"name": "alcove", "version": "test"}}}); err != nil {
		return nil, fmt.Errorf("initialize: %w", err)
	} else if protocol = initializeVersion(data); protocol == "" {
		return nil, errors.New("initialize: 服务拒绝握手")
	}
	if _, err := send(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized", "params": map[string]any{}}); err != nil {
		return nil, err
	}
	res, err := send(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list", "params": map[string]any{}})
	if err != nil {
		return nil, fmt.Errorf("tools/list: %w", err)
	}
	var list struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
		Error *jsonrpc.Error `json:"error"`
	}
	if err := json.Unmarshal(res, &list); err != nil {
		return nil, fmt.Errorf("tools/list: %w", err)
	}
	if list.Error != nil {
		return nil, fmt.Errorf("tools/list: %s", list.Error.Message)
	}
	names := make([]string, 0, len(list.Result.Tools))
	for _, t := range list.Result.Tools {
		names = append(names, t.Name)
	}
	sort.Strings(names)
	return names, nil
}

// userMCPServers is the user's servers for workspace wsID, secrets read, as
// pluginMCPConfig merges them.
func (a *App) userMCPServers(f mcpFile, wsID string, taken map[string]mcpConfigServer) (map[string]mcpConfigServer, error) {
	out := map[string]mcpConfigServer{}
	for _, v := range f.Servers {
		if !v.enabledIn(wsID) {
			continue
		}
		// Only the bridge can renew an OAuth token during a long session.
		if v.OAuth {
			cmd, err := a.bridgeCommand(v)
			if err != nil {
				return nil, err
			}
			out[mcpUserServerKey(v.Name, taken)] = cmd
			continue
		}
		env, headers, err := a.mcpValues("", v)
		if err != nil {
			return nil, err
		}
		key := mcpUserServerKey(v.Name, taken)
		switch v.Type {
		case MCPHTTP:
			out[key] = mcpConfigServer{Type: MCPHTTP, URL: v.URL, Headers: headers}
		default:
			out[key] = mcpConfigServer{Type: MCPStdio, Command: v.Command, Args: v.Args, Env: env}
		}
	}
	return out, nil
}

// mcpUserServerKey is the name a user's server has in the file: its own,
// with a number added where a plugin's server is named the same.
func mcpUserServerKey(name string, taken map[string]mcpConfigServer) string {
	key := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
			return r
		}
		return '-'
	}, strings.ToLower(name))
	if key == "" {
		key = "server"
	}
	for n := 2; ; n++ {
		if _, ok := taken[key]; !ok {
			return key
		}
		key = fmt.Sprintf("%s-%d", strings.TrimSuffix(key, fmt.Sprintf("-%d", n-1)), n)
	}
}

// mcpProbes are the last test of each server, so a page redraw does not run
// a server again; a test in flight is waited on.
type mcpProbes struct {
	mu    sync.Mutex
	tests map[string]MCPTest
	busy  map[string]bool
}

// MCPProbeOf is the last test of server key, if one ran.
func (a *App) MCPProbeOf(plugin, name string) (MCPTest, bool) {
	a.mcpProbes.mu.Lock()
	defer a.mcpProbes.mu.Unlock()
	t, ok := a.mcpProbes.tests[mcpKey(plugin, name)]
	return t, ok
}

// RememberMCPProbe keeps the result of a test for the page.
func (a *App) RememberMCPProbe(plugin, name string, t MCPTest) {
	a.mcpProbes.mu.Lock()
	defer a.mcpProbes.mu.Unlock()
	if a.mcpProbes.tests == nil {
		a.mcpProbes.tests = map[string]MCPTest{}
	}
	a.mcpProbes.tests[mcpKey(plugin, name)] = t
}

// ForgetMCPProbe drops the stored test of a server that changed or went.
func (a *App) ForgetMCPProbe(plugin, name string) {
	a.mcpProbes.mu.Lock()
	defer a.mcpProbes.mu.Unlock()
	delete(a.mcpProbes.tests, mcpKey(plugin, name))
}

// MCPConfigFor is the ALCOVE_MCP_CONFIG file a launch of cwd on profile prof
// is given, "" when there are no servers: the file the window's MCP page
// describes as reaching the next task.
func (a *App) MCPConfigFor(prof, cwd string) (string, error) {
	return a.pluginMCPConfig(prof, cwd, false)
}

// botWorkspaceID is the workspace a bot's skills and MCP servers are read
// for: the one of its most recent task, so that a bot's settings show what
// its next task there would get. "" reads the personal context alone.
func (a *App) botWorkspaceID(botID string) string {
	if botID == "" || a.Tasks == nil {
		return ""
	}
	all, err := a.workspaces()
	if err != nil {
		return ""
	}
	best, bestAt := "", time.Time{}
	for _, w := range all {
		list, err := a.Tasks.List(w.ID)
		if err != nil {
			continue
		}
		for _, t := range list {
			if t.Source != botID || !t.UpdatedAt.After(bestAt) {
				continue
			}
			best, bestAt = w.ID, t.UpdatedAt
		}
	}
	return best
}

// BotSkills are the skills a bot can use, for its settings page: the ones
// of the workspace of its latest task, and the personal context's. Each
// says whether it is enabled; a bot has no switches of its own yet, so this
// is the workspace's answer (bots.go's 技能 row).
func (a *App) BotSkills(botID string) ([]Skill, error) {
	return a.Skills(a.botWorkspaceID(botID))
}

// BotMCPServers are the MCP servers a bot's next task would get, for its
// settings page (the 住处 and MCP rows there).
func (a *App) BotMCPServers(botID string) ([]MCPServer, error) {
	return a.MCPServers(a.botWorkspaceID(botID))
}
