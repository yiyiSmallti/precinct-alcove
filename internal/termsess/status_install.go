package termsess

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// hookFile is a file ChangeStatusHooks changes. old is nil for one that is
// not there; next is nil for one to delete.
type hookFile struct {
	path      string
	old, next []byte
}

var (
	errNotOurs     = errors.New("这个文件里有不是 Alcove 写的内容，未修改")
	errKimiMissing = errors.New("状态钩子需要新版 Kimi Code，请先在终端运行一次")
)

// HookFileError is a file of a program's configuration Alcove left as it
// was: Why says what stopped it.
type HookFileError struct {
	Path string
	Err  error
}

func (e *HookFileError) Error() string { return e.Path + "：" + e.Err.Error() }
func (e *HookFileError) Unwrap() error { return e.Err }

// ChangeStatusHooks puts Alcove's status hooks in program's configuration,
// or takes them out. Every file is worked out before the first is written;
// handlers that are not Alcove's stay, including those sharing a matcher.
func ChangeStatusHooks(program, node, script string, enable bool) error {
	_, err := changeStatusHooks(program, node, script, enable)
	return err
}

// changeStatusHooks is ChangeStatusHooks, with the files it wrote.
func changeStatusHooks(program, node, script string, enable bool) ([]string, error) {
	p, ok := statusPrograms[program]
	path := StatusPath(program)
	if !ok || path == "" || node == "" || script == "" {
		return nil, errors.New("此环境无法配置状态钩子")
	}
	if runtime.GOOS == "windows" && strings.ContainsAny(node+script, "%!\"\r\n") {
		return nil, errors.New("钩子路径包含特殊字符")
	}
	if program == "kimi" && enable {
		if _, err := os.Stat(statusDir(program)); err != nil {
			return nil, &HookFileError{Path: statusDir(program), Err: errKimiMissing}
		}
	}
	in := installer{statusHooks: p, launch: Launch{Node: node, HookFile: script}, enable: enable}
	_, in.mark, _ = strings.Cut(Launch{HookFile: script}.hookCommand("status-"), " ")

	files := []*hookFile{}
	add := func(path string, optional bool, change func(*hookFile) error) error {
		if real, err := filepath.EvalSymlinks(path); err == nil {
			path = real // a linked configuration stays linked
		}
		f := &hookFile{path: path}
		b, err := os.ReadFile(path)
		switch {
		case errors.Is(err, os.ErrNotExist):
			if optional || !enable {
				return nil
			}
		case err != nil:
			return err
		default:
			f.old = append([]byte{}, b...)
		}
		if err := change(f); err != nil {
			return &HookFileError{Path: path, Err: err}
		}
		if f.old == nil || f.next == nil || !bytes.Equal(f.old, f.next) {
			files = append(files, f)
		}
		return nil
	}
	var err error
	switch {
	case p.shape == plugged:
		err = add(path, false, in.plugin)
	case p.shape == toml:
		err = add(path, false, in.toml)
	case p.own:
		err = add(path, false, in.ownFile)
	default:
		err = add(path, false, func(f *hookFile) error { return in.shared(f, p.at, false) })
	}
	if err != nil {
		return nil, err
	}
	switch program {
	case "droid":
		// Its hooks file, when there is one, hides the settings' hooks for
		// the events it names: Alcove's go there too, for those alone.
		extra := filepath.Join(statusDir(program), "hooks.json")
		if _, err := os.Stat(extra); errors.Is(err, os.ErrNotExist) {
			extra = filepath.Join(statusDir(program), "hooks", "hooks.json")
		}
		err = add(extra, true, func(f *hookFile) error { return in.shared(f, nil, true) })
	case "zcode":
		// The npm build reads this one instead.
		extra := filepath.Join(statusDir(program), "cli", "setting.json")
		if o := os.Getenv("ZCODE_CLI_SETTINGS_FILE"); filepath.IsAbs(o) {
			extra = o
		}
		err = add(extra, true, func(f *hookFile) error { return in.shared(f, p.at, false) })
	}
	if err != nil {
		return nil, err
	}
	var wrote []string
	for _, f := range files {
		if err := f.write(); err != nil {
			return wrote, &HookFileError{Path: f.path, Err: err}
		}
		if f.old != nil || f.next != nil {
			wrote = append(wrote, f.path)
		}
	}
	return wrote, nil
}

// write puts the file in place, with a backup of what it replaces.
func (f *hookFile) write() error {
	perm := os.FileMode(0o600)
	if f.old != nil {
		now, err := os.ReadFile(f.path)
		if err != nil || !bytes.Equal(f.old, now) {
			return errors.New("配置已变更，请重试")
		}
		if fi, err := os.Stat(f.path); err == nil {
			perm = fi.Mode().Perm()
		}
		if err := fsutil.WriteFile(fmt.Sprintf("%s.alcove-%d.bak", f.path, time.Now().UnixNano()), f.old, 0o600); err != nil {
			return err
		}
	}
	if f.next == nil {
		if f.old == nil {
			return nil
		}
		return os.Remove(f.path)
	}
	return fsutil.WriteFile(f.path, f.next, perm)
}

type installer struct {
	statusHooks
	launch Launch
	enable bool
	// mark is the part of a command that says it is Alcove's: the script
	// and the kind of event. The Node before it moves with an update.
	mark string
}

func (in *installer) command(ev string) string {
	c := in.launch.hookCommand("status-" + ev)
	if in.quiet {
		c += " quiet"
	}
	return c
}

func (in *installer) ours(v any) bool {
	s, _ := v.(string)
	return strings.Contains(s, in.mark)
}

func isToolEvent(ev string) bool { return strings.Contains(strings.ToLower(ev), "tooluse") }

// entry is the event's hook as the program writes one.
func (in *installer) entry(ev string) map[string]any {
	command := in.command(ev)
	e := map[string]any{}
	switch in.shape {
	case flat:
		return map[string]any{"command": command, "timeout": in.timeout}
	case shells:
		if runtime.GOOS == "windows" {
			return map[string]any{"type": "command", "powershell": "& " + command, "timeoutSec": in.timeout}
		}
		return map[string]any{"type": "command", "bash": command, "timeoutSec": in.timeout}
	case listed:
		e = map[string]any{"name": "alcove-" + ev, "trigger": ev, "action": map[string]any{"type": "command", "command": command}, "timeout": in.timeout}
	default:
		e["hooks"] = []any{map[string]any{"type": "command", "command": command, "timeout": in.timeout}}
	}
	if in.tools != "" && isToolEvent(ev) {
		e["matcher"] = in.tools
	}
	return e
}

// without takes Alcove's commands out of an event's list.
func (in *installer) without(list []any) []any {
	next := []any{}
	for _, item := range list {
		g, _ := item.(map[string]any)
		if in.ours(g["command"]) || in.ours(g["bash"]) || in.ours(g["powershell"]) {
			continue
		}
		if entries, ok := g["hooks"].([]any); ok {
			keep := []any{}
			for _, entry := range entries {
				if e, _ := entry.(map[string]any); !in.ours(e["command"]) {
					keep = append(keep, entry)
				}
			}
			if len(keep) != len(entries) {
				if len(keep) == 0 {
					continue
				}
				g["hooks"] = keep
			}
		}
		next = append(next, item)
	}
	return next
}

// shared changes the events at `at` of a JSON file that is the user's.
// defined limits it to the events the file already has, which stay there
// even when nothing is left of them.
func (in *installer) shared(f *hookFile, at []string, defined bool) error {
	cfg := map[string]any{}
	if f.old != nil && len(bytes.TrimSpace(f.old)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(f.old))
		dec.UseNumber()
		if !json.Valid(f.old) || dec.Decode(&cfg) != nil || cfg == nil {
			return errors.New("配置不是有效的 JSON 对象（可能带注释），未修改")
		}
	}
	before, _ := json.Marshal(cfg)
	events := cfg
	for _, key := range at {
		next, ok := events[key].(map[string]any)
		if !ok {
			if _, found := events[key]; found {
				return errors.New("已有钩子格式不兼容，未修改")
			}
			if !in.enable {
				f.next = f.old
				return nil
			}
			next = map[string]any{}
			events[key] = next
		}
		events = next
	}
	for _, ev := range in.events {
		raw, present := events[ev]
		if !present && (!in.enable || defined) {
			continue
		}
		list, valid := raw.([]any)
		if present && !valid {
			return fmt.Errorf("%s 钩子格式不兼容，未修改", ev)
		}
		next := in.without(list)
		if in.enable {
			next = append(next, in.entry(ev))
		}
		if len(next) == 0 && !defined {
			delete(events, ev)
		} else {
			events[ev] = next
		}
	}
	if in.enable && !defined {
		if _, found := cfg["version"]; in.version != nil && !found {
			cfg["version"] = in.version
		}
		if in.statusHooks.enable {
			cfg[at[0]].(map[string]any)["enabled"] = true
		}
	}
	if after, _ := json.Marshal(cfg); bytes.Equal(before, after) && f.old != nil {
		f.next = f.old
		return nil
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	f.next = append(b, '\n')
	return err
}

// ownFile writes or removes a JSON file that is Alcove's alone. One that
// holds anything else is left as it is.
func (in *installer) ownFile(f *hookFile) error {
	if f.old != nil && !in.allOurs(f.old) {
		return errNotOurs
	}
	if !in.enable {
		return nil
	}
	cfg := map[string]any{}
	if in.version != nil {
		cfg["version"] = in.version
	}
	if in.shape == listed {
		var list []any
		for _, ev := range in.events {
			list = append(list, in.entry(ev))
		}
		cfg["hooks"] = list
	} else {
		events := map[string]any{}
		for _, ev := range in.events {
			events[ev] = []any{in.entry(ev)}
		}
		cfg["hooks"] = events
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	f.next = append(b, '\n')
	return err
}

func (in *installer) allOurs(b []byte) bool {
	var cfg map[string]any
	if json.Unmarshal(b, &cfg) != nil {
		return false
	}
	for key := range cfg {
		if key != "version" && key != "hooks" {
			return false
		}
	}
	found, ours := false, true
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case []any:
			for _, x := range v {
				walk(x)
			}
		case map[string]any:
			for k, x := range v {
				if _, text := x.(string); text && (k == "command" || k == "bash" || k == "powershell") {
					found = true
					ours = ours && in.ours(x)
					continue
				}
				walk(x)
			}
		}
	}
	walk(cfg["hooks"])
	return found && ours
}

const (
	tomlStart = "# >>> Alcove 状态钩子（由 Alcove 管理，请勿手改）>>>"
	tomlEnd   = "# <<< Alcove 状态钩子 <<<"
)

var inlineHooks = regexp.MustCompile(`^\s*["']?hooks["']?\s*[=.]`)

// toml changes the [[hooks]] tables between Alcove's marks, at the end of
// the user's file; the rest of it stays byte for byte.
func (in *installer) toml(f *hookFile) error {
	text, eol := string(f.old), "\n"
	if strings.Contains(text, "\r\n") {
		eol = "\r\n"
	}
	if i := strings.Index(text, tomlStart); i >= 0 {
		n := strings.Index(text[i:], tomlEnd)
		if n < 0 {
			return errors.New("Alcove 的钩子标记不完整，未修改")
		}
		rest := strings.TrimLeft(text[i+n+len(tomlEnd):], "\r\n")
		for _, line := range strings.Split(rest, "\n") {
			if line = strings.TrimSpace(line); line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if !strings.HasPrefix(line, "[") {
				return errors.New("Alcove 的钩子后面接着别的设置，未修改")
			}
			break
		}
		text = text[:i]
		if rest == "" {
			if text = strings.TrimRight(text, "\r\n"); text != "" {
				text += eol
			}
		} else {
			text += rest
		}
	}
	if strings.Contains(text, tomlStart) || strings.Contains(text, tomlEnd) {
		return errors.New("Alcove 的钩子标记不完整，未修改")
	}
	if !in.enable {
		f.next = []byte(text)
		return nil
	}
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "[") {
			break
		}
		if inlineHooks.MatchString(line) {
			return errors.New("配置里已有写成一行的 hooks，和 Alcove 的写法不能并存，未修改")
		}
	}
	lines := []string{tomlStart}
	for _, ev := range in.events {
		lines = append(lines, "[[hooks]]", "event = "+strconv.Quote(ev))
		if ev == "SessionStart" {
			// A new session would wait for it before its first message.
			lines = append(lines, `matcher = "^resume$"`)
		}
		command, err := json.Marshal(in.command(ev)) // a JSON string is a TOML basic string
		if err != nil {
			return err
		}
		lines = append(lines, "command = "+string(command), fmt.Sprintf("timeout = %d", in.timeout))
	}
	lines = append(lines, tomlEnd, "")
	if text != "" {
		text = strings.TrimRight(text, "\r\n") + eol + eol
	}
	f.next = []byte(text + strings.Join(lines, eol))
	return nil
}

const ampMark = "// Alcove 状态插件，由 Alcove 管理，请勿手改。"

// ampPlugin only watches: it allows every tool call, as Amp does without
// it, and an Amp started outside Alcove has no socket to tell.
const ampPlugin = ampMark + `
import { connect } from 'node:net'

const socket = process.env.ALCOVE_TERMINAL_SOCKET
const session = process.env.ALCOVE_TERMINAL_SESSION || ''
let last: Promise<void> = Promise.resolve()

function send(event: string): Promise<void> {
  return new Promise((resolve) => {
    try {
      const c = connect(socket as string)
      const timer = setTimeout(() => c.destroy(), 1000)
      c.on('connect', () => c.write(JSON.stringify({ event: 'status-' + event, session, payload: {} }) + '\n'))
      c.on('data', () => {})
      c.on('error', () => {})
      c.on('close', () => { clearTimeout(timer); resolve() })
    } catch {
      resolve()
    }
  })
}

// One after another, so that an end never overtakes the step before it.
function report(event: string): void {
  if (socket) last = last.then(() => send(event))
}

export default function (amp: any) {
  amp.on('agent.start', () => { report('AgentStart') })
  amp.on('tool.call', () => { report('ToolCall'); return { action: 'allow' } })
  amp.on('tool.result', () => { report('ToolResult') })
  amp.on('agent.end', () => { report('AgentEnd') })
}
`

func (in *installer) plugin(f *hookFile) error {
	if f.old != nil && !bytes.HasPrefix(f.old, []byte(ampMark)) {
		return errNotOurs
	}
	if in.enable {
		f.next = []byte(ampPlugin)
	}
	return nil
}
