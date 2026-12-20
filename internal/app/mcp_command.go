package app

// Reading `claude mcp add …`, `claude mcp add-json …` and `codex mcp add …`
// as each client reads its own arguments. The line is only ever read: no
// shell sees it, and anything a shell would have to work out is refused.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/tidwall/jsonc"
)

var (
	errMCPShell   = errors.New("命令里有变量、管道或其他要由终端处理的写法，请换成实际的值，含特殊字符的地址要加引号")
	errMCPQuote   = errors.New("命令里的引号没有配对")
	errMCPCommand = errors.New("这条命令读不懂，请粘贴完整的 claude mcp add 或 codex mcp add 命令")
	errMCPInline  = errors.New("启动参数或地址里带着密钥，Alcove 不会把它写进配置文件，请改用环境变量或请求头")
)

var (
	envAssign  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	headerLine = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+:")
	urlLike    = regexp.MustCompile(`(?i)^https?://`)
	// inlineSecret is stricter than secretFlag, which only masks: names such
	// as --max-tokens and --token-file are not credentials.
	inlineSecret = regexp.MustCompile(`(?i)(?:^|\s)--?(?:[\w-]*[-_])?(?:token|password|passwd|secret|api[-_]?key|access[-_]?key)[= ]+[^\s-]|[?&][\w-]*(?:token|key|secret|password)=[^&\s]|\bbearer\s+\S|://[^/\s@]+:[^/\s@]+@`)
)

// IsMCPCommand reports whether text looks like an mcp add command rather than
// a configuration document.
func IsMCPCommand(text string) bool {
	for line := range strings.Lines(text) {
		words := strings.Fields(strings.TrimLeft(strings.TrimSpace(line), "$%> "))
		if len(words) >= 2 {
			return mcpClient(words[0]) != "" && words[1] == "mcp"
		}
		if len(words) == 1 {
			return mcpClient(words[0]) != ""
		}
	}
	return false
}

func mcpClient(word string) string {
	name := strings.ToLower(word[strings.LastIndexAny(word, `/\`)+1:])
	for _, ext := range []string{".exe", ".cmd", ".ps1"} {
		name = strings.TrimSuffix(name, ext)
	}
	switch name {
	case "claude":
		return "Claude"
	case "codex":
		return "Codex"
	}
	return ""
}

// ReadMCPCommands are the servers the mcp add commands in text would save,
// one command a line.
func ReadMCPCommands(text string) ([]MCPServer, error) {
	return readMCPCommands(text, runtime.GOOS == "windows")
}

func readMCPCommands(text string, windows bool) ([]MCPServer, error) {
	lines, err := shellWords(text, windows)
	if err != nil {
		return nil, err
	}
	var out []MCPServer
	for _, words := range lines {
		if words[0] == "$" || words[0] == "%" || words[0] == ">" {
			words = words[1:]
		}
		if len(words) < 4 || mcpClient(words[0]) == "" || words[1] != "mcp" {
			return nil, errMCPCommand
		}
		client, verb, rest := mcpClient(words[0]), words[2], words[3:]
		var name string
		var entry agentMap
		switch {
		case client == "Claude" && verb == "add":
			name, entry, err = claudeMCPAdd(rest)
		case client == "Claude" && verb == "add-json":
			name, entry, err = claudeMCPAddJSON(rest)
		case client == "Codex" && verb == "add":
			name, entry, err = codexMCPAdd(rest)
		default:
			err = errMCPCommand
		}
		if err != nil {
			return nil, err
		}
		v, err := agentServer(client, name, entry)
		if err == nil {
			err = refuseInlineSecret(v)
		}
		if err != nil {
			return nil, fmt.Errorf("%s：%w", name, err)
		}
		out = append(out, v)
	}
	if len(out) == 0 {
		return nil, errMCPCommand
	}
	return out, nil
}

// refuseInlineSecret keeps a credential in the arguments or the address out
// of mcp.json: only variables and headers can go to the credential store.
func refuseInlineSecret(v MCPServer) error {
	if inlineSecret.MatchString(v.URL) || inlineSecret.MatchString(strings.Join(v.Args, " ")) {
		return errMCPInline
	}
	return nil
}

// MCPCommandLine is what v runs or connects to, for reading before it is
// added, credentials hidden.
func MCPCommandLine(v MCPServer) string {
	if v.Type == MCPHTTP {
		return maskSecrets(v.URL)
	}
	words := []string{v.Command}
	for _, arg := range v.Args {
		if arg == "" || strings.ContainsAny(arg, " \t\n\"'") {
			arg = `"` + strings.ReplaceAll(arg, `"`, `\"`) + `"`
		}
		words = append(words, arg)
	}
	return maskSecrets(strings.Join(words, " "))
}

// MCPVarNames are the environment variables and headers v sets.
func MCPVarNames(v MCPServer) []string {
	var out []string
	for _, kv := range append(v.Env[:len(v.Env):len(v.Env)], v.Headers...) {
		out = append(out, kv.Key)
	}
	return out
}

// shellWords splits text into commands, one a line, and those into words,
// quotes taken off. What a shell would expand or run is an error. On Windows
// a backslash is a path's.
func shellWords(text string, windows bool) ([][]string, error) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	home, _ := os.UserHomeDir()
	var lines [][]string
	var words []string
	var word strings.Builder
	started, quoted := false, false // a word is open; it began with a quote
	endWord := func() {
		if started {
			w := word.String()
			if !quoted && home != "" && (w == "~" || strings.HasPrefix(w, "~/")) {
				w = filepath.Join(home, w[1:])
			}
			words = append(words, w)
		}
		word.Reset()
		started, quoted = false, false
	}
	endLine := func() {
		endWord()
		if len(words) > 0 {
			lines = append(lines, words)
		}
		words = nil
	}
	expands := func(i int) bool {
		if text[i] == '`' {
			return true
		}
		return text[i] == '$' && i+1 < len(text) && (text[i+1] == '{' || text[i+1] == '(' || text[i+1] == '_' || text[i+1] >= 'A' && text[i+1] <= 'Z' || text[i+1] >= 'a' && text[i+1] <= 'z')
	}
	begin := func(q bool) {
		if !started {
			started, quoted = true, q
		}
	}
	for i := 0; i < len(text); i++ {
		ch := text[i]
		next := byte(0)
		if i+1 < len(text) {
			next = text[i+1]
		}
		switch {
		case next == '\n' && (ch == '\\' || windows && (ch == '^' || ch == '`')):
			endWord()
			i++
		case ch == '\n':
			endLine()
		case ch == ' ' || ch == '\t':
			endWord()
		case ch == '\'':
			end := strings.IndexByte(text[i+1:], '\'')
			if end < 0 {
				return nil, errMCPQuote
			}
			begin(true)
			word.WriteString(text[i+1 : i+1+end])
			i += end + 1
		case ch == '"':
			begin(true)
			for i++; ; i++ {
				if i >= len(text) {
					return nil, errMCPQuote
				}
				if text[i] == '"' {
					break
				}
				if expands(i) {
					return nil, errMCPShell
				}
				if text[i] == '\\' && i+1 < len(text) && (text[i+1] == '"' || !windows && strings.IndexByte("\\$`", text[i+1]) >= 0) {
					i++
				}
				word.WriteByte(text[i])
			}
		case ch == '\\' && next != 0 && (!windows || next == '"'):
			begin(true)
			word.WriteByte(next)
			i++
		case expands(i), strings.IndexByte("|&;<()", ch) >= 0, ch == '>' && (started || len(words) > 0):
			return nil, errMCPShell
		case ch == '#' && !started:
			for i+1 < len(text) && text[i+1] != '\n' {
				i++
			}
		default:
			begin(false)
			word.WriteByte(ch)
		}
	}
	endLine()
	return lines, nil
}

// flagWords walks the words after `mcp add`.
type flagWords struct {
	words []string
	at    int
}

func (f *flagWords) more() bool { return f.at < len(f.words) }

// flag takes a flag and its value, written as one word or two.
func (f *flagWords) flag() (name string, value func() (string, error)) {
	word := f.words[f.at]
	f.at++
	if name, inline, ok := strings.Cut(word, "="); ok && strings.HasPrefix(word, "--") {
		return name, func() (string, error) { return inline, missing(inline) }
	}
	return word, func() (string, error) {
		if !f.more() {
			return "", errMCPCommand
		}
		f.at++
		return f.words[f.at-1], missing(f.words[f.at-1])
	}
}

func missing(value string) error {
	if value == "" {
		return errMCPCommand
	}
	return nil
}

func setPair(m map[string]any, re *regexp.Regexp, word, sep string) error {
	if !re.MatchString(word) {
		return errMCPCommand
	}
	key, value, _ := strings.Cut(word, sep)
	if sep == ":" {
		value = strings.TrimSpace(value)
	}
	m[key] = value
	return nil
}

func unsupportedFlag(flag string) error {
	return fmt.Errorf("还不支持 %s，请在「添加」里填写这个服务", flag)
}

func claudeMCPAdd(words []string) (string, agentMap, error) {
	f := flagWords{words: words}
	var positional []string
	var transport string
	env, headers := agentMap{}, agentMap{}
	for f.more() {
		word := f.words[f.at]
		if word == "--" {
			positional = append(positional, f.words[f.at+1:]...)
			break
		}
		// Once the command is named the words after it are its own; an
		// address takes none, so flags may follow it.
		remote := transport != "" && transport != "stdio" || transport == "" && len(positional) > 1 && urlLike.MatchString(positional[1])
		if len(positional) >= 2 && !remote || !strings.HasPrefix(word, "-") {
			positional = append(positional, word)
			f.at++
			continue
		}
		flag, value := f.flag()
		switch flag {
		case "-t", "--transport", "-s", "--scope":
			v, err := value()
			if err != nil {
				return "", nil, err
			}
			if flag == "-t" || flag == "--transport" {
				transport = v
			}
		case "-e", "--env", "-H", "--header":
			into, re, sep := env, envAssign, "="
			if flag == "-H" || flag == "--header" {
				into, re, sep = headers, headerLine, ":"
			}
			v, err := value()
			if err == nil {
				err = setPair(into, re, v, sep)
			}
			// These flags take every such word that follows.
			for err == nil && !strings.Contains(word, "=") && f.more() && re.MatchString(f.words[f.at]) && !urlLike.MatchString(f.words[f.at]) {
				err = setPair(into, re, f.words[f.at], sep)
				f.at++
			}
			if err != nil {
				return "", nil, err
			}
		default:
			return "", nil, unsupportedFlag(flag)
		}
	}
	if len(positional) < 2 {
		return "", nil, errMCPCommand
	}
	name, target, args := positional[0], positional[1], positional[2:]
	if transport == "" && urlLike.MatchString(target) {
		transport = MCPHTTP
	}
	if transport != "" && transport != MCPStdio {
		if len(args) > 0 || len(env) > 0 {
			return "", nil, errMCPCommand
		}
		entry := agentMap{"type": transport, "url": target}
		if len(headers) > 0 {
			entry["headers"] = headers
		}
		return name, entry, nil
	}
	if len(headers) > 0 {
		return "", nil, errMCPCommand
	}
	return name, stdioEntry(target, args, env), nil
}

func stdioEntry(command string, args []string, env agentMap) agentMap {
	entry := agentMap{"type": MCPStdio, "command": command, "args": args}
	if len(env) > 0 {
		entry["env"] = env
	}
	return entry
}

func claudeMCPAddJSON(words []string) (string, agentMap, error) {
	f := flagWords{words: words}
	var positional []string
	for f.more() {
		if word := f.words[f.at]; word == "--" {
			positional = append(positional, f.words[f.at+1:]...)
			break
		} else if !strings.HasPrefix(word, "-") {
			positional = append(positional, word)
			f.at++
			continue
		}
		flag, value := f.flag()
		if flag != "-s" && flag != "--scope" {
			return "", nil, unsupportedFlag(flag)
		}
		if _, err := value(); err != nil {
			return "", nil, err
		}
	}
	var entry agentMap
	if len(positional) != 2 || json.Unmarshal(jsonc.ToJSON([]byte(positional[1])), &entry) != nil || entry == nil {
		return "", nil, errMCPCommand
	}
	return positional[0], entry, nil
}

// codexMCPAdd reads `<name> [--env K=V]… (--url <url> | -- <command> [args]…)`.
func codexMCPAdd(words []string) (string, agentMap, error) {
	f := flagWords{words: words}
	var name, url string
	env := agentMap{}
	for f.more() {
		word := f.words[f.at]
		if word == "--" {
			command := f.words[f.at+1:]
			if name == "" || url != "" || len(command) == 0 {
				return "", nil, errMCPCommand
			}
			return name, stdioEntry(command[0], command[1:], env), nil
		}
		if !strings.HasPrefix(word, "-") {
			if name != "" {
				return "", nil, errMCPCommand
			}
			name = word
			f.at++
			continue
		}
		flag, value := f.flag()
		if flag != "--env" && flag != "--url" {
			return "", nil, unsupportedFlag(flag)
		}
		v, err := value()
		if err == nil && flag == "--env" {
			err = setPair(env, envAssign, v, "=")
		} else {
			url = v
		}
		if err != nil {
			return "", nil, err
		}
	}
	if name == "" || url == "" || len(env) > 0 {
		return "", nil, errMCPCommand
	}
	return name, agentMap{"type": MCPHTTP, "url": url}, nil
}

// addMCPCommands adds the servers of the commands in text, none of them when
// one's name is taken.
func (a *App) addMCPCommands(text string) ([]string, error) {
	list, err := ReadMCPCommands(text)
	if err != nil {
		return nil, err
	}
	f, err := a.readMCPFile()
	if err != nil {
		return nil, err
	}
	taken := map[string]bool{}
	for _, v := range f.Servers {
		taken[v.Name] = true
	}
	for _, v := range list {
		if taken[v.Name] {
			return nil, fmt.Errorf("%s：%w", v.Name, ErrMCPTaken)
		}
		taken[v.Name] = true
	}
	var added []string
	for _, v := range list {
		if err := a.AddMCPServer(v); err != nil {
			return added, fmt.Errorf("%s：%w", v.Name, err)
		}
		added = append(added, v.Name)
	}
	return added, nil
}
