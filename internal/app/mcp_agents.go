package app

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
)

const MCPBridgeFlag = "--alcove-mcp"

func newBridgeID() string { return rand.Text() }

type AgentMCP struct {
	Target                 AgentTarget
	Name, Summary, Problem string
	Published              bool
	Stale                  bool // Alcove's own entry, from before Alcove moved
	fingerprint            [32]byte
}

func (a *App) bridgeCommand(v MCPServer) (mcpConfigServer, error) {
	exe, err := os.Executable()
	return mcpConfigServer{Type: MCPStdio, Command: exe, Args: []string{MCPBridgeFlag, a.Layout.Root, v.BridgeID}}, err
}

func (a *App) agentEntry(t AgentTarget, v MCPServer) (agentMap, error) {
	cmd, err := a.bridgeCommand(v)
	if err != nil {
		return nil, err
	}
	args := []any{}
	for _, s := range cmd.Args {
		args = append(args, s)
	}
	entry := agentMap{"command": cmd.Command, "args": args}
	switch t.Name {
	case "OpenCode":
		entry = agentMap{"type": "local", "command": append([]any{cmd.Command}, args...)}
	case "Copilot":
		entry["type"] = "local"
		entry["tools"] = []any{"*"}
	case "Claude":
		entry["type"] = "stdio"
	}
	return entry, nil
}

func (a *App) ScanAgentMCP(name string) ([]AgentMCP, error) {
	targets, err := a.AgentTargets()
	if err != nil {
		return nil, err
	}
	file, err := a.readMCPFile()
	if err != nil {
		return nil, err
	}
	var server MCPServer
	for _, s := range file.Servers {
		if s.Name == name {
			server = s
		}
	}
	var rows []AgentMCP
	for _, t := range targets {
		if t.Config == "" {
			continue
		}
		c, err := readAgentConfig(t)
		row := AgentMCP{Target: t, Name: name}
		if err != nil {
			row.Problem = err.Error()
			rows = append(rows, row)
			continue
		}
		if name != "" {
			if existing, ok := c.servers[name]; ok {
				entry, err := a.agentEntry(t, server)
				if err != nil {
					return nil, err
				}
				switch {
				case server.BridgeID == "" || !ownAgentEntry(existing, entry):
					row.Problem = errAgentChange.Error()
				case reflect.DeepEqual(existing.(agentMap)["command"], entry["command"]):
					row.Published = true
				default:
					row.Stale = true
				}
			}
			rows = append(rows, row)
			continue
		}
		var names []string
		for n := range c.servers {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			v, err := c.server(t, n)
			if errors.Is(err, errOwnBridge) {
				continue
			}
			r := AgentMCP{Target: t, Name: n, fingerprint: sha256.Sum256(c.raw)}
			if err != nil {
				r.Problem = err.Error()
			} else {
				r.Summary = maskSecrets(strings.TrimSpace(v.Command + " " + strings.Join(v.Args, " ")))
				if v.URL != "" {
					r.Summary = maskSecrets(v.URL)
				}
			}
			rows = append(rows, r)
		}
	}
	return rows, nil
}

var errOwnBridge = errors.New("已由 Alcove 分发")
var agentVariable = regexp.MustCompile(`\$\{[^}]*\}|\{(env|file):[^}]*\}`)
var geminiVariable = regexp.MustCompile(`\$[A-Za-z_]`)
var secretFlag = regexp.MustCompile(`(?i)(--?[\w-]*(?:token|password|api[-_]?key|secret)[\w-]*[= ]|[?&][\w-]*(?:token|key|secret)=)[^ &]+`)
var secretUser = regexp.MustCompile(`://[^/ @]+@`)

// maskSecrets hides credentials in a command line or address shown on screen.
func maskSecrets(s string) string {
	return secretUser.ReplaceAllString(secretFlag.ReplaceAllString(s, "${1}••••"), "://••••@")
}

// server reads one entry, with the limits some clients keep outside it.
func (c agentConfig) server(t AgentTarget, name string) (MCPServer, error) {
	v, err := agentServer(t.Name, name, c.servers[name])
	if err != nil || t.Name != "Grok" {
		return v, err
	}
	if off, _ := c.root["disabled_mcp_servers"].([]any); slices.Contains(off, any(name)) {
		return MCPServer{}, errAgentOff
	}
	if limits, _ := c.root["disabled_mcp_tools"].(agentMap); limits[name] != nil {
		return MCPServer{}, errAgentLimits
	}
	return v, nil
}

var errAgentOff = errors.New("在原客户端里已停用，启用后才能导入")
var errAgentLimits = errors.New("含权限限制、动态变量或不支持的字段，请手动添加")

// Only copy configurations whose restrictions survive translation. In
// particular never turn a tool allowlist into unrestricted access.
func agentServer(client, name string, raw any) (MCPServer, error) {
	var v MCPServer
	bad := errAgentLimits
	b, err := json.Marshal(raw)
	if err != nil {
		return v, bad
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(b, &fields) != nil {
		return v, bad
	}
	for k := range fields {
		switch k {
		case "type", "command", "args", "env", "environment", "url", "httpUrl", "serverUrl", "headers", "http_headers", "enabled", "disabled", "description", "transport", "timeout", "startup_timeout_ms", "tool_timeouts", "startup_timeout_sec", "tool_timeout_sec", "tools":
		case "trust": // Gemini: only skips prompts
		default:
			return v, bad
		}
	}
	var p struct {
		Type, Transport           string
		URL, HTTPUrl, ServerURL   string
		Command                   json.RawMessage
		Args, Tools               []string
		Env, Environment, Headers map[string]string
		HTTPHeaders               map[string]string `json:"http_headers"`
		Disabled                  bool
		Enabled                   *bool
	}
	if json.Unmarshal(b, &p) != nil || p.Tools != nil && (len(p.Tools) != 1 || p.Tools[0] != "*") {
		return v, bad
	}
	if p.Disabled || p.Enabled != nil && !*p.Enabled {
		return v, errAgentOff
	}
	if p.Type == "" {
		p.Type = p.Transport
	}
	v.Name = strings.Trim(regexp.MustCompile(`[^a-z0-9-]+`).ReplaceAllString(strings.ToLower(name), "-"), "-")
	if len(v.Name) > 32 {
		v.Name = strings.TrimRight(v.Name[:32], "-")
	}
	if !mcpNameRe.MatchString(v.Name) {
		return v, ErrMCPName
	}
	vars := func(in map[string]string) []MCPVar {
		var out []MCPVar
		for k, val := range in {
			out = append(out, MCPVar{Key: k, Value: val, Secret: val != ""})
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
		return out
	}
	if len(p.Command) > 0 {
		v.Type = MCPStdio
		if p.URL != "" || p.HTTPUrl != "" || p.ServerURL != "" || p.Headers != nil || p.HTTPHeaders != nil || (p.Type != "" && p.Type != "stdio" && p.Type != "local") {
			return v, bad
		}
		if json.Unmarshal(p.Command, &v.Command) == nil {
			v.Args = p.Args
		} else {
			var parts []string
			if json.Unmarshal(p.Command, &parts) != nil || len(parts) == 0 || len(p.Args) > 0 {
				return v, bad
			}
			v.Command, v.Args = parts[0], parts[1:]
		}
		if len(v.Args) > 0 && v.Args[0] == MCPBridgeFlag {
			return v, errOwnBridge
		}
		if v.Command == "" || p.Env != nil && p.Environment != nil {
			return v, bad
		}
		v.Env = append(vars(p.Env), vars(p.Environment)...)
	} else {
		v.Type = MCPHTTP
		// Gemini reads a bare url as SSE.
		if p.Type == "sse" || client == "Gemini" && p.URL != "" && p.Type != "http" {
			return v, errors.New("这是 SSE 服务，Alcove 只支持 Streamable HTTP")
		}
		if p.Type != "" && p.Type != "http" && p.Type != "remote" && p.Type != "streamable-http" {
			return v, bad
		}
		for _, u := range []string{p.URL, p.HTTPUrl, p.ServerURL} {
			if u != "" {
				if v.URL != "" {
					return v, bad
				}
				v.URL = u
			}
		}
		if !strings.HasPrefix(v.URL, "http://") && !strings.HasPrefix(v.URL, "https://") || p.Env != nil || p.Environment != nil || p.Headers != nil && p.HTTPHeaders != nil {
			return v, bad
		}
		v.Headers = append(vars(p.Headers), vars(p.HTTPHeaders)...)
	}
	values := append([]string{v.Command, v.URL}, v.Args...)
	for _, kv := range slices.Concat(v.Env, v.Headers) {
		values = append(values, kv.Value)
	}
	for _, val := range values {
		if agentVariable.MatchString(val) || client == "Gemini" && geminiVariable.MatchString(val) || client == "Pi" && strings.HasPrefix(val, "!") {
			return MCPServer{}, bad
		}
	}
	return v, nil
}

func (a *App) ImportAgentMCP(row AgentMCP) (string, error) {
	c, err := readAgentConfig(row.Target)
	if err != nil {
		return "", err
	}
	if sha256.Sum256(c.raw) != row.fingerprint {
		return "", errAgentChange
	}
	v, err := c.server(row.Target, row.Name)
	if err != nil {
		return "", err
	}
	f, err := a.readMCPFile()
	if err != nil {
		return "", err
	}
	base := v.Name
	for n := 2; ; n++ {
		taken := false
		for _, s := range f.Servers {
			if s.Name == v.Name {
				taken = true
				break
			}
		}
		if !taken {
			break
		}
		suffix := fmt.Sprintf("-%d", n)
		v.Name = base[:min(32-len(suffix), len(base))] + suffix
	}
	return v.Name, a.saveMCPServer(v, true)
}

// The bridge ID survives edits, but deleting and recreating a server never
// grants a stale agent entry access to the new server.
func (a *App) PublishAgentMCP(row AgentMCP) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	f, err := a.readMCPFile()
	if err != nil {
		return "", err
	}
	for i, v := range f.Servers {
		if v.Name != row.Name {
			continue
		}
		if v.BridgeID == "" {
			if row.Published {
				return "", errAgentChange
			}
			v.BridgeID = newBridgeID()
			if err := a.bindBridge(v); err != nil {
				return "", err
			}
			f.Servers[i] = v
			if err := a.writeMCPFile(f); err != nil {
				return "", err
			}
		}
		entry, err := a.agentEntry(row.Target, v)
		if err != nil {
			return "", err
		}
		c, err := readAgentConfig(row.Target)
		if err != nil {
			return "", err
		}
		return c.change(row.Target, v.Name, entry, row.Published)
	}
	return "", errors.New("服务已删除")
}

// A blank, masked value means keep the saved credential, but only for the
// same remote address. Never silently move a bearer token to a new URL.
func checkKeptMCPSecrets(old, next MCPServer) error {
	for _, pair := range []struct {
		before, after []MCPVar
		same          bool
	}{{old.Headers, next.Headers, old.URL == next.URL}, {old.Env, next.Env, true}} {
		for _, v := range pair.after {
			if !v.Secret || v.Value != "" {
				continue
			}
			kept := false
			for _, saved := range pair.before {
				if saved.Key == v.Key && saved.Secret && pair.same {
					kept = true
					break
				}
			}
			if !kept {
				return fmt.Errorf("请为当前服务重新填写 %s", v.Key)
			}
		}
	}
	return nil
}
