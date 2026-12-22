package app

// The MCP servers a workspace's own files declare for other clients, read
// only, and moving a server out of a client's own configuration.

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"
)

var projectMCPFiles = []struct{ client, path string }{
	{"Claude", ".mcp.json"},
	{"Codex", ".codex/config.toml"},
	{"Gemini", ".gemini/settings.json"},
	{"Cursor", ".cursor/mcp.json"},
	{"OpenCode", "opencode.json"},
	{"OpenCode", "opencode.jsonc"},
	{"OpenCode", ".opencode/opencode.json"},
	{"OpenCode", ".opencode/opencode.jsonc"},
	{"Pi", ".pi/mcp.json"},
	{"Grok", ".grok/config.toml"},
	{"Droid", ".factory/mcp.json"},
}

// readProjectConfig reads a repository's file without leaving the repository
// through a link.
func readProjectConfig(dir, client, rel string) (agentConfig, error) {
	t := AgentTarget{Name: client, Config: filepath.Join(dir, filepath.FromSlash(rel))}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return agentConfig{}, err
	}
	defer root.Close()
	name := filepath.FromSlash(rel)
	// Looked at before it is opened: opening a pipe would wait.
	if info, err := root.Stat(name); err != nil {
		return agentConfig{}, err
	} else if !info.Mode().IsRegular() {
		return agentConfig{}, errAgentFormat
	}
	f, err := root.Open(name)
	if err != nil {
		return agentConfig{}, err
	}
	defer f.Close()
	const limit = 4 << 20
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return agentConfig{}, err
	}
	if len(raw) > limit {
		return agentConfig{}, errAgentFormat
	}
	return parseAgentConfig(t, raw)
}

// ScanProjectMCP lists what the files of workspace wsID declare.
func (a *App) ScanProjectMCP(wsID string) ([]AgentMCP, error) {
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		return nil, err
	}
	var rows []AgentMCP
	for _, file := range projectMCPFiles {
		c, err := readProjectConfig(w.Dir, file.client, file.path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		target := AgentTarget{Name: file.client, Config: file.path}
		if err != nil {
			rows = append(rows, AgentMCP{Target: target, Name: file.path, Project: wsID, Problem: "读不出来：" + err.Error()})
			continue
		}
		for _, r := range c.rows(target) {
			r.Project = wsID
			rows = append(rows, r)
		}
	}
	return rows, nil
}

// rows are the importable servers of a file, and why the others are not.
func (c agentConfig) rows(t AgentTarget) []AgentMCP {
	var rows []AgentMCP
	for _, n := range slices.Sorted(maps.Keys(c.servers)) {
		v, err := c.server(t, n)
		if errors.Is(err, errOwnBridge) {
			continue
		}
		r := AgentMCP{Target: t, Name: n, fingerprint: c.print(n)}
		if err != nil {
			r.Problem, r.Summary = err.Error(), rawSummary(c.servers[n])
		} else {
			r.Summary, r.Vars = MCPCommandLine(v), MCPVarNames(v)
		}
		rows = append(rows, r)
	}
	return rows
}

// rawSummary is what an entry runs when it cannot be imported.
func rawSummary(raw any) string {
	entry, _ := raw.(agentMap)
	var words []string
	for _, key := range []string{"command", "args", "url", "httpUrl", "serverUrl"} {
		switch v := entry[key].(type) {
		case string:
			words = append(words, v)
		case []any:
			for _, x := range v {
				words = append(words, fmt.Sprint(x))
			}
		}
	}
	return maskSecrets(strings.Join(words, " "))
}

// print tells an entry changed since it was listed, the rest of the file
// left aside: moving one server out must not make the next look changed.
func (c agentConfig) print(name string) [32]byte {
	b, _ := json.Marshal(c.servers[name])
	return sha256.Sum256(b)
}

// importProjectServer reads row again and limits it to its workspace.
func (a *App) importProjectServer(row AgentMCP) (MCPServer, error) {
	w, err := a.Workspaces.Find(row.Project)
	if err != nil {
		return MCPServer{}, err
	}
	c, err := readProjectConfig(w.Dir, row.Target.Name, row.Target.Config)
	if err != nil {
		return MCPServer{}, err
	}
	if c.print(row.Name) != row.fingerprint {
		return MCPServer{}, errAgentChange
	}
	v, err := c.server(row.Target, row.Name)
	if err != nil {
		return v, err
	}
	if err := refuseInlineSecret(v); err != nil {
		return v, err
	}
	if strings.ContainsAny(v.Command, `/\`) && !filepath.IsAbs(v.Command) {
		v.Command = filepath.Join(w.Dir, filepath.FromSlash(v.Command))
	}
	v.On = []string{w.ID}
	return v, nil
}

// MoveAgentMCP adds a client's server here, then takes it out of the client's
// own file, which is copied beside it first. It reports the server's name and
// the copy. A name with an error is a server added but not taken out.
func (a *App) MoveAgentMCP(row AgentMCP) (name, backup string, err error) {
	if row.Project != "" {
		return "", "", errors.New("项目里的配置由大家共用，只能复制")
	}
	path := row.Target.Config
	if row.Target.Name == "Claude" {
		unlock, err := lockClaudeConfig(path)
		if err != nil {
			return "", "", err
		}
		defer unlock()
	}
	c, err := readAgentConfig(row.Target)
	if err != nil {
		return "", "", err
	}
	if c.print(row.Name) != row.fingerprint {
		return "", "", errAgentChange
	}
	// Worked out first, so a file that cannot be edited adds nothing.
	next, err := c.withoutServer(row.Target, row.Name)
	if err != nil {
		return "", "", err
	}
	v, err := c.server(row.Target, row.Name)
	if err != nil {
		return "", "", err
	}
	if err := refuseInlineSecret(v); err != nil {
		return "", "", err
	}
	if name, err = a.sameMCPServer(v); err != nil {
		return "", "", err
	}
	if name == "" {
		if name, err = a.addImported(v); err != nil {
			return "", "", err
		}
	}
	backup, err = writeAgentConfig(c.path, c.raw, next)
	return name, backup, err
}

// withoutServer is the file with one server gone and all else as it was.
func (c agentConfig) withoutServer(t AgentTarget, name string) ([]byte, error) {
	next, err := c.remove(name)
	if err != nil {
		return nil, err
	}
	after, err := parseAgentConfig(t, next)
	if err != nil {
		return nil, err
	}
	if _, left := after.servers[name]; left {
		return nil, errAgentFormat
	}
	want, err := c.without(t, name)
	if err != nil {
		return nil, err
	}
	if got, err := after.without(t, name); err != nil || !reflect.DeepEqual(want, got) {
		return nil, errAgentFormat
	}
	return next, nil
}

// sameMCPServer is the name of a server already here, on in every workspace,
// that is v: one copied before it was moved.
func (a *App) sameMCPServer(v MCPServer) (string, error) {
	f, err := a.readMCPFile()
	if err != nil {
		return "", err
	}
	values := func(vars []MCPVar) map[string]string {
		out := map[string]string{}
		for _, kv := range vars {
			out[kv.Key] = kv.Value
		}
		return out
	}
	for _, s := range f.Servers {
		if s.Type != v.Type || s.Command != v.Command || s.URL != v.URL || !slices.Equal(s.Args, v.Args) || len(s.Off)+len(s.On) > 0 {
			continue
		}
		env, headers, err := a.mcpValues("", s)
		if err != nil {
			return "", err
		}
		if maps.Equal(env, values(v.Env)) && maps.Equal(headers, values(v.Headers)) {
			return s.Name, nil
		}
	}
	return "", nil
}

// lockClaudeConfig holds the lock Claude Code takes to write its own file, a
// directory beside it.
func lockClaudeConfig(path string) (unlock func(), err error) {
	lock := path + ".lock"
	for try := range 8 {
		if err = os.Mkdir(lock, 0o700); err == nil {
			return func() { _ = os.Remove(lock) }, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		time.Sleep(time.Duration(20*(try+1)) * time.Millisecond)
	}
	return nil, errors.New("Claude 正在写它的配置，请稍后再试")
}
