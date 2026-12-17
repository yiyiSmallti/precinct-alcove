package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/tidwall/jsonc"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// AgentTarget identifies a user-level configuration. Never infer a destination
// from the contents of a repository being installed.
type AgentTarget struct{ Name, Config, Skills string }

func (a *App) AgentTargets() ([]AgentTarget, error) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return nil, errors.New("无法确定用户主目录")
	}
	join := filepath.Join
	dir := func(key, fallback string) string {
		if p := strings.TrimSpace(os.Getenv(key)); key != "" && filepath.IsAbs(p) {
			return filepath.Clean(p)
		}
		return join(home, fallback)
	}
	claude := dir("CLAUDE_CONFIG_DIR", ".claude")
	cc := join(home, ".claude.json")
	if filepath.IsAbs(os.Getenv("CLAUDE_CONFIG_DIR")) {
		cc = join(claude, ".claude.json")
	}
	oc := dir("OPENCODE_CONFIG_DIR", join(".config", "opencode"))
	if os.Getenv("OPENCODE_CONFIG_DIR") == "" {
		oc = join(dir("XDG_CONFIG_HOME", ".config"), "opencode")
	}
	op := join(oc, "opencode.json")
	if _, err := os.Stat(op + "c"); err == nil {
		op += "c"
	}
	if p := os.Getenv("OPENCODE_CONFIG"); filepath.IsAbs(p) {
		op = p
	}
	targets := []AgentTarget{{"Claude", cc, join(claude, "skills")}}
	add := func(name, base, conf string) {
		cfg := ""
		if conf != "" {
			cfg = join(base, conf)
		}
		targets = append(targets, AgentTarget{name, cfg, join(base, "skills")})
	}
	add("Codex", dir("CODEX_HOME", ".codex"), "config.toml")
	add("Gemini", dir("", ".gemini"), "settings.json")
	add("Cursor", dir("CURSOR_CONFIG_DIR", ".cursor"), "mcp.json")
	targets = append(targets, AgentTarget{"OpenCode", op, join(oc, "skills")})
	add("Copilot", dir("COPILOT_HOME", ".copilot"), "mcp-config.json")
	add("Windsurf", dir("", ".codeium/windsurf"), "mcp_config.json")
	add("Pi", dir("PI_CODING_AGENT_DIR", ".pi/agent"), "mcp.json")
	add("Grok", dir("GROK_HOME", ".grok"), "config.toml")
	targets = append(targets, AgentTarget{Name: "Amp", Config: join(dir("XDG_CONFIG_HOME", ".config"), "amp", "settings.json")})
	add("Droid", join(dir("FACTORY_HOME_OVERRIDE", "."), ".factory"), "mcp.json")
	add("Antigravity", dir("", ".gemini/config"), "mcp_config.json")
	add("共享目录（Codex、Gemini 等）", dir("", ".agents"), "")
	add("Alcove 个人", a.Layout.PersonalHome(), "")
	return targets, nil
}

type agentMap = map[string]any
type agentConfig struct {
	path    string // the file itself, behind any dotfile links
	raw     []byte
	root    agentMap
	keys    []string
	servers agentMap
	toml    bool
}

var errAgentFormat = errors.New("配置结构不受支持，未修改文件")
var errAgentChange = errors.New("同名配置已存在或已被修改，未覆盖")

func readAgentConfig(t AgentTarget) (agentConfig, error) {
	path, err := filepath.EvalSymlinks(t.Config)
	if errors.Is(err, os.ErrNotExist) {
		if _, e := os.Lstat(t.Config); e == nil {
			return agentConfig{}, errors.New("配置是失效的链接，未修改文件")
		}
		c, err := parseAgentConfig(t, nil)
		c.path = t.Config
		return c, err
	}
	if err != nil {
		return agentConfig{}, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return agentConfig{}, err
	}
	if !info.Mode().IsRegular() || info.Size() > 16<<20 {
		return agentConfig{}, errAgentFormat
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return agentConfig{}, err
	}
	c, err := parseAgentConfig(t, raw)
	c.path = path
	return c, err
}

func parseAgentConfig(t AgentTarget, raw []byte) (agentConfig, error) {
	c := agentConfig{raw: raw, keys: []string{"mcpServers"}, toml: filepath.Ext(t.Config) == ".toml"}
	root := agentMap{}
	if c.toml {
		c.keys = []string{"mcp_servers"}
		if toml.Unmarshal(raw, &root) != nil {
			return c, errAgentFormat
		}
	} else if len(bytes.TrimSpace(raw)) > 0 { // some clients leave an empty file
		d := json.NewDecoder(bytes.NewReader(jsonc.ToJSON(raw)))
		d.UseNumber()
		if d.Decode(&root) != nil || root == nil || !json.Valid(jsonc.ToJSON(raw)) {
			return c, errAgentFormat
		}
	}
	c.root = root
	if t.Name == "Amp" {
		c.keys = []string{"amp.mcpServers"}
	}
	if t.Name == "OpenCode" {
		c.keys = []string{"mcp"}
		block, _ := root["mcp"].(agentMap)
		if nested, ok := block["servers"].(agentMap); ok && nested["type"] == nil {
			c.keys = append(c.keys, "servers")
		}
	}
	c.servers = root
	for _, key := range c.keys {
		v, ok := c.servers[key]
		if !ok {
			c.servers = agentMap{}
			break
		}
		if c.servers, ok = v.(agentMap); !ok {
			return c, errAgentFormat
		}
	}
	return c, nil
}

// Change only the named property. The JSONC decoder keeps byte offsets,
// including comments and trailing commas. Refuse ambiguous duplicate keys.
func patchAgentJSON(raw []byte, path []string, value any, remove bool) ([]byte, error) {
	clean := jsonc.ToJSON(raw)
	d := json.NewDecoder(bytes.NewReader(clean))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return nil, errAgentFormat
	}
	start := int(d.InputOffset())
	found, beg, end, prev := false, 0, 0, 0
	seen := map[string]bool{}
	for d.More() {
		before := int(d.InputOffset())
		tok, err := d.Token()
		key, ok := tok.(string)
		if err != nil || !ok || seen[key] {
			return nil, errAgentFormat
		}
		seen[key] = true
		var body json.RawMessage
		if d.Decode(&body) != nil {
			return nil, errAgentFormat
		}
		if key == path[0] {
			found = true
			end = int(d.InputOffset())
			prev = before
			beg = end - len(body)
		}
	}
	splice := func(i, j int, b []byte) []byte { return bytes.Join([][]byte{raw[:i], b, raw[j:]}, nil) }
	if found {
		if len(path) > 1 {
			b, err := patchAgentJSON(raw[beg:end], path[1:], value, remove)
			if err != nil {
				return nil, err
			}
			return splice(beg, end, b), nil
		}
		if !remove {
			return nil, errAgentChange
		}
		// Include one separator, preferring the following one.
		i := prev + bytes.IndexByte(clean[prev:beg], '"')
		tail := bytes.TrimLeft(clean[end:], " \r\n\t")
		if len(tail) > 0 && tail[0] == ',' {
			end = len(clean) - len(tail) + 1
		} else if comma := bytes.IndexByte(clean[prev:i], ','); comma >= 0 {
			i = prev + comma
		} else if comma := bytes.IndexByte(raw[end:], ','); comma >= 0 && len(seen) == 1 {
			// A JSONC trailing comma was blanked out. Keep comments, drop the comma.
			for n := end; n < len(raw); n++ {
				if raw[n] == ',' {
					candidate := splice(i, n+1, nil)
					if json.Valid(jsonc.ToJSON(candidate)) {
						return candidate, nil
					}
				}
			}
		}
		return splice(i, end, nil), nil
	}
	if remove {
		return nil, errAgentChange
	}
	for i := len(path) - 1; i >= 0; i-- {
		value = agentMap{path[i]: value}
	}
	b, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, err
	}
	b = bytes.TrimSuffix(b[1:len(b)-1], []byte("\n"))
	if len(seen) > 0 {
		b = append(b, ',')
	}
	return splice(start, start, append(b, '\n')), nil
}

// launchArgs is what an entry passes to its command. It names this data
// folder and server, so it tells whose entry it is wherever Alcove moved to.
func launchArgs(entry agentMap) []any {
	if list, ok := entry["command"].([]any); ok && len(list) > 0 {
		return list[1:]
	}
	args, _ := entry["args"].([]any)
	return args
}

func ownAgentEntry(existing any, entry agentMap) bool {
	old, ok := existing.(agentMap)
	return ok && len(launchArgs(old)) > 0 && reflect.DeepEqual(launchArgs(old), launchArgs(entry))
}

// change adds, repairs or removes Alcove's own entry, nobody else's.
func (c agentConfig) change(t AgentTarget, name string, entry agentMap, remove bool) (string, error) {
	old, exists := c.servers[name]
	if exists && !ownAgentEntry(old, entry) || !exists && remove {
		return "", errAgentChange
	}
	next := c.raw
	if exists {
		var err error
		if next, err = c.remove(name); err != nil {
			return "", err
		}
		// A repair keeps what the user added beside the command.
		kept := maps.Clone(old.(agentMap))
		maps.Copy(kept, entry)
		entry = kept
	}
	if !remove {
		base, err := parseAgentConfig(t, next)
		if err != nil {
			return "", err
		}
		if next, err = base.add(name, entry); err != nil {
			return "", err
		}
	}
	check, err := parseAgentConfig(t, next)
	if err != nil {
		return "", err
	}
	if got, ok := check.servers[name]; ok == remove || ok && !reflect.DeepEqual(got, any(entry)) {
		return "", errAgentFormat
	}
	before, err := c.without(t, name)
	if err != nil {
		return "", err
	}
	if after, err := check.without(t, name); err != nil || !reflect.DeepEqual(before, after) {
		return "", errAgentFormat
	}
	return writeAgentConfig(c.path, c.raw, next)
}

func (c agentConfig) add(name string, entry agentMap) ([]byte, error) {
	if !c.toml {
		raw := c.raw
		if len(bytes.TrimSpace(raw)) == 0 {
			raw = []byte("{}\n")
		}
		return patchAgentJSON(raw, append(slices.Clone(c.keys), name), entry, false)
	}
	block, err := toml.Marshal(agentMap{c.keys[0]: agentMap{name: entry}})
	if err != nil {
		return nil, err
	}
	block = bytes.TrimPrefix(block, []byte("[mcp_servers]\n"))
	return slices.Concat(c.raw, []byte("\n"+tomlMark+name+"\n"), block), nil
}

func (c agentConfig) remove(name string) ([]byte, error) {
	if !c.toml {
		return patchAgentJSON(c.raw, append(slices.Clone(c.keys), name), nil, true)
	}
	q := regexp.QuoteMeta(name)
	own := regexp.MustCompile(`^\s*\[\s*mcp_servers\s*\.\s*(?:` + q + `|"` + q + `"|'` + q + `')\s*[.\]]`)
	var out, held []byte // held: comments that may belong to the next table
	inside := false
	for line := range bytes.Lines(c.raw) {
		text := bytes.TrimSpace(line)
		switch {
		case own.Match(line):
			inside, held = true, nil
			continue
		case bytes.Equal(text, []byte(tomlMark+name)):
			continue
		case inside && (len(text) == 0 || text[0] == '#'):
			held = append(held, line...)
			continue
		case inside && text[0] != '[':
			held = nil
			continue
		}
		if inside {
			out, held, inside = append(out, held...), nil, false
		}
		out = append(out, line...)
	}
	return append(out, held...), nil
}

const tomlMark = "# Alcove MCP "

// without is everything in the file but one server, to check that an edit
// touched nothing else.
func (c agentConfig) without(t AgentTarget, name string) (agentMap, error) {
	c, err := parseAgentConfig(t, c.raw)
	if err != nil {
		return nil, err
	}
	delete(c.servers, name)
	for n := len(c.keys); n > 0; n-- {
		m := c.root
		for _, key := range c.keys[:n-1] {
			m, _ = m[key].(agentMap)
		}
		if block, ok := m[c.keys[n-1]].(agentMap); ok && len(block) == 0 {
			delete(m, c.keys[n-1])
		}
	}
	return c.root, nil
}

func writeAgentConfig(path string, old, next []byte) (string, error) {
	var backup string
	if old != nil {
		f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".alcove-*.bak")
		if err != nil {
			return "", err
		}
		backup = f.Name()
		_, err = f.Write(old)
		if err == nil {
			err = f.Sync()
		}
		if e := f.Close(); err == nil {
			err = e
		}
		if err != nil {
			return "", err
		}
	}
	b, err := os.ReadFile(path)
	if old == nil && !errors.Is(err, os.ErrNotExist) || old != nil && (err != nil || !bytes.Equal(b, old)) {
		return backup, errAgentChange
	}
	if old == nil {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return "", err
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return "", err
		}
		_, err = f.Write(next)
		if e := f.Close(); err == nil {
			err = e
		}
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return backup, err
	}
	return backup, fsutil.WriteFile(path, next, info.Mode().Perm())
}
