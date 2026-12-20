package termsess

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// Env names Alcove gives the program (ADR 0014「拉起」).
const (
	EnvSession = "ALCOVE_TERMINAL_SESSION"
	EnvSocket  = "ALCOVE_TERMINAL_SOCKET"
)

// ClaudeHooks are the hooks a claude session gets, in its --settings file;
// CodexHooks the same set for codex, given with -c.
var (
	ClaudeHooks = []string{"SessionStart", "UserPromptSubmit", "PermissionRequest", "Notification", "Stop", "PreToolUse", "PostToolUse"}
	CodexHooks  = []string{"SessionStart", "UserPromptSubmit", "PermissionRequest", "Stop"}
)

// TerminalTools are the tools claude asks the user about in its own
// dialogs (a choice, a plan to approve): PreToolUse and PostToolUse run for
// them alone. A choice (AskUserQuestion) is answered in the conversation
// view through PreToolUse (QuestionAnswer); a plan is left to the terminal.
const TerminalTools = "AskUserQuestion|ExitPlanMode"

// permissionWait is how long the agent lets a permission hook wait for the
// user, in seconds: as long as the user takes, within a day.
const permissionWait = 86400

// Launch is how a terminal session's program starts.
type Launch struct {
	PluginLaunch
	Executable string
	// ExtraArgs replace the agent's own arguments; ExtraEnv are variables
	// added for this session (the agent's own and the workspace's project
	// secrets), kept by the login-shell environment cleanup.
	ExtraArgs, ExtraEnv []string
	Options             Options
	Program             string // Claude, Codex or Shell
	Dir                 string // its working directory
	// ID is Alcove's id of the session; Socket its hook socket.
	ID, Socket string
	// Node and HookFile run the hook script; "" leaves the hooks out.
	Node, HookFile string
	// SettingsFile is where claude's hook settings are written.
	SettingsFile string
	// LogFile is where agy writes its per-session CLI log (--log-file),
	// used to discover its conversation id and transcript path.
	LogFile string
	// AgentSession is the agent's session id: the new one claude is to
	// take (--session-id), or the one to resume.
	AgentSession string
	Resume       bool
	// LoginShell is the user's shell ($SHELL when empty).
	LoginShell string
	// Argv is the command line of another agent than Claude Code and
	// Codex (the agent page's), its first message on it when it takes one.
	Argv []string
	// CLI are the variables that tell the program of the alcove command.
	CLI []string
	// ArgvHead is how many words of Argv ExtraArgs go after (the command
	// and its subcommand); 0 is the command alone.
	ArgvHead    int
	BrowserArgs []string // host-provided MCP flags for this launch only
}

// EnvCLI names the alcove command (cli.EnvCommand).
const EnvCLI = "ALCOVE_CLI_COMMAND"

// LoginShell is the user's login shell: $SHELL, else the platform's.
func LoginShell() string {
	if s := os.Getenv("SHELL"); s != "" && runtime.GOOS != "windows" {
		return s
	}
	switch runtime.GOOS {
	case "windows":
		return "powershell.exe"
	case "darwin":
		return "/bin/zsh"
	}
	return "/bin/sh"
}

// hookCommand is the command line that runs the hook for event.
func (l Launch) hookCommand(event string) string {
	if runtime.GOOS == "windows" {
		return fmt.Sprintf(`"%s" "%s" %s`, l.Node, l.HookFile, event)
	}
	return shQuote(l.Node) + " " + shQuote(l.HookFile) + " " + event
}

// ClaudeSettings is the --settings file of a claude session: its hooks
// alone, so that the user's own settings stay as they are.
func (l Launch) ClaudeSettings() []byte {
	hooks := map[string]any{}
	for _, ev := range ClaudeHooks {
		h := map[string]any{"type": "command", "command": l.hookCommand(ev)}
		if ev == "PermissionRequest" || ev == "PreToolUse" {
			// PreToolUse runs for TerminalTools alone, and waits for the
			// user's answer to a choice (QuestionAnswer).
			h["timeout"] = permissionWait
		} else {
			h["timeout"] = 15
		}
		matcher := ""
		if (ev == "PreToolUse" || ev == "PostToolUse") && !l.AllTools {
			matcher = TerminalTools
		}
		hooks[ev] = []any{map[string]any{"matcher": matcher, "hooks": []any{h}}}
	}
	b, _ := json.MarshalIndent(map[string]any{"hooks": hooks}, "", "  ")
	return b
}

// codexConfig is the -c overrides that give codex the hooks.
func (l Launch) codexConfig() []string {
	var out []string
	for _, ev := range CodexHooks {
		timeout := 15
		if ev == "PermissionRequest" {
			timeout = permissionWait
		}
		out = append(out, "-c", fmt.Sprintf(`hooks.%s=[{hooks=[{type="command",command=%s,timeout=%d}]}]`, ev, tomlString(l.hookCommand(ev)), timeout))
	}
	return out
}

// Args is the program's own command line.
func (l Launch) Args() []string {
	args := l.baseArgs()
	if len(l.BrowserArgs) > 0 && (l.Program == Claude || l.Program == Codex) {
		args = append(append([]string{args[0]}, l.BrowserArgs...), args[1:]...)
	}
	if len(args) > 0 && l.Executable != "" {
		head := 1
		if len(l.Argv) > 0 && !Rich(l.Program) {
			head = min(max(l.ArgvHead, 1), len(args))
		}
		own := append([]string{l.Executable}, args[1:head]...)
		args = append(append(own, l.ExtraArgs...), args[head:]...)
	}
	if !l.Resume && len(args) > 0 {
		if flags := l.Options.flags(l.Program); len(flags) > 0 {
			return append(append([]string{args[0]}, flags...), args[1:]...)
		}
	}
	return args
}

func (l Launch) baseArgs() []string {
	hooks := l.Node != "" && l.HookFile != ""
	switch l.Program {
	case Claude:
		args := []string{"claude"}
		if l.Resume {
			args = append(args, "--resume", l.AgentSession)
		} else if l.AgentSession != "" {
			args = append(args, "--session-id", l.AgentSession)
		}
		if hooks && l.SettingsFile != "" {
			args = append(args, "--settings", l.SettingsFile)
		}
		return args
	case Codex:
		args := []string{"codex"}
		if hooks {
			args = append(args, l.codexConfig()...)
		}
		if l.Resume && l.AgentSession != "" {
			args = append(args, "resume", l.AgentSession)
		}
		return args
	case Agy:
		args := []string{"agy"}
		if l.LogFile != "" {
			args = append(args, "--log-file", l.LogFile)
		}
		if l.Resume && l.AgentSession != "" {
			args = append(args, "--resume", l.AgentSession)
		}
		return args
	}
	return l.Argv
}

// Command is what the pseudo-terminal runs: the program through the
// user's login shell, so that their profile's PATH holds, with Alcove's
// own variables and API keys taken out of its environment.
func (l Launch) Command() []string {
	sh := l.LoginShell
	if sh == "" {
		sh = LoginShell()
	}
	drop := l.kept(Dropped(os.Environ()))
	args := l.Args()
	if runtime.GOOS == "windows" {
		var b strings.Builder
		for _, k := range drop {
			fmt.Fprintf(&b, "Remove-Item Env:%s -ErrorAction SilentlyContinue; ", k)
		}
		if args == nil {
			return []string{sh, "-NoLogo", "-NoExit", "-Command", b.String()}
		}
		if l.Raw != "" {
			return []string{sh, "-NoLogo", "-Command", b.String() + l.Raw}
		}
		b.WriteString("& ")
		for i, a := range args {
			if i > 0 {
				b.WriteByte(' ')
			}
			b.WriteString("'" + strings.ReplaceAll(a, "'", "''") + "'")
		}
		return []string{sh, "-NoLogo", "-Command", b.String()}
	}
	// env -u, not the shell's unset: the login shell may be fish or
	// another that has no unset, and exec plus quoted words is common to
	// them all.
	var b strings.Builder
	b.WriteString("exec")
	if len(drop) > 0 {
		b.WriteString(" env")
		for _, k := range drop {
			b.WriteString(" -u " + k)
		}
	}
	if args == nil {
		// The login shell itself, as a terminal app starts it.
		b.WriteString(" " + shQuote(sh) + " -l")
	} else if l.Raw != "" {
		// A plugin's line may be more than one command: a shell of its own
		// runs it, whatever the login shell's language is.
		b.WriteString(" /bin/sh -c " + shQuote(l.Raw))
	} else {
		for _, a := range args {
			b.WriteString(" " + shQuote(a))
		}
	}
	return []string{sh, "-l", "-c", b.String()}
}

// Env is what Alcove adds to the program's environment.
func (l Launch) Env() []string {
	env := append([]string{EnvSession + "=" + l.ID, EnvSocket + "=" + l.Socket}, l.addedEnv()...)
	return append(env, l.CLI...)
}

// Dropped are the variables of env a terminal session does not inherit:
// Alcove's own (ALCOVE_*, but those it gives) and API keys (*_API_KEY).
func Dropped(env []string) []string {
	var out []string
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if k == EnvSession || k == EnvSocket || k == EnvCLI || !validName(k) {
			continue
		}
		if strings.HasPrefix(k, "ALCOVE_") || strings.HasSuffix(k, "_API_KEY") {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func validName(k string) bool {
	if k == "" {
		return false
	}
	for i, r := range k {
		if !(r == '_' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || i > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

func shQuote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./=:@,+", r))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func tomlString(s string) string {
	b, _ := json.Marshal(s) // a JSON string is a TOML basic string
	return string(b)
}

// Find looks program up as the user's login shell does, and returns its
// path, or "" when the shell does not find it (ADR 0014 待拍板 2).
func Find(ctx context.Context, program string) string {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "powershell.exe", "-NoLogo", "-NoProfile", "-Command", "(Get-Command "+program+" -ErrorAction SilentlyContinue).Source")
	} else {
		cmd = exec.CommandContext(ctx, LoginShell(), "-l", "-c", "command -v "+shQuote(program))
	}
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	sc := bufio.NewScanner(strings.NewReader(string(out)))
	path := ""
	for sc.Scan() {
		if l := strings.TrimSpace(sc.Text()); l != "" {
			path = l // the last line: profiles may print before it
		}
	}
	return path
}

// ClaudeHome is Claude Code's configuration directory.
func ClaudeHome() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude")
}

// CodexHome is Codex's.
func CodexHome() string {
	if d := os.Getenv("CODEX_HOME"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".codex")
}

// AgyHome is Antigravity CLI's data directory.
func AgyHome() string {
	if d := os.Getenv("ANTIGRAVITY_CLI_HOME"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".gemini", "antigravity-cli")
}

// AgyTranscript is where Antigravity CLI writes conversation id's transcript:
// brain/<id>/.system_generated/logs/transcript.jsonl, or the folder of the
// chunk series a version that writes no such file leaves instead (Tail).
func AgyTranscript(id string) string {
	if id == "" {
		return ""
	}
	logs := filepath.Join(AgyHome(), "brain", id, ".system_generated", "logs")
	whole := filepath.Join(logs, "transcript.jsonl")
	if _, err := os.Stat(whole); err != nil {
		for _, kind := range []string{"transcript_full", "transcript"} {
			dir := filepath.Join(logs, "chunks", kind)
			if n, err := TranscriptSize(dir); err == nil && n > 0 {
				return dir
			}
		}
	}
	return whole
}

// FindAgyConversation scans an agy CLI --log-file and returns the latest
// conversation id it created or started streaming, or "" when none is logged yet.
func FindAgyConversation(logPath string) string {
	if logPath == "" {
		return ""
	}
	f, err := os.Open(logPath)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 32<<10), 2<<20)
	latest := ""
	for sc.Scan() {
		line := sc.Text()
		for _, marker := range []string{"Streaming conversation ", "Created conversation "} {
			if _, rest, ok := strings.Cut(line, marker); ok {
				id := strings.TrimSpace(rest)
				if i := strings.IndexAny(id, " \t\r\n("); i >= 0 {
					id = id[:i]
				}
				if id != "" {
					latest = id
				}
				break
			}
		}
	}
	return latest
}

// ClaudeTranscript is where claude writes session id's transcript when it
// runs in dir: projects/<dir, every other character than letters and
// digits made '-'>/<id>.jsonl.
func ClaudeTranscript(dir, id string) string {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	enc := []rune(dir)
	for i, r := range enc {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			enc[i] = '-'
		}
	}
	return filepath.Join(ClaudeHome(), "projects", string(enc), id+".jsonl")
}

// FindCodexTranscript returns the sole recent rollout in dir, or the
// rollout of the agent session confirmed by a hook when its ID is known.
func FindCodexTranscript(dir string, since time.Time, confirmedID ...string) (path, id string) {
	want := dir
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		want = real
	}
	root := filepath.Join(CodexHome(), "sessions")
	var confirmed string
	if len(confirmedID) != 0 {
		confirmed = confirmedID[0]
	}
	cutoff := since.Add(-2 * time.Second)
	match := func(p string) string {
		cwd, sid, created := codexMeta(p)
		if sid == "" || confirmed != "" && sid != confirmed || confirmed == "" && created.Before(cutoff) {
			return ""
		}
		if real, err := filepath.EvalSymlinks(cwd); err == nil {
			cwd = real
		}
		if cwd == want {
			return sid
		}
		return ""
	}
	seen := map[string]bool{}
	now := time.Now()
	for _, day := range []time.Time{since.Local(), since.UTC(), now, now.UTC()} {
		d := filepath.Join(root, day.Format("2006"), day.Format("01"), day.Format("02"))
		if seen[d] {
			continue
		}
		seen[d] = true
		es, _ := os.ReadDir(d)
		for _, e := range es {
			if !strings.HasPrefix(e.Name(), "rollout-") || !strings.HasSuffix(e.Name(), ".jsonl") {
				continue
			}
			fi, err := e.Info()
			if err != nil || confirmed == "" && fi.ModTime().Before(cutoff) {
				continue
			}
			p := filepath.Join(d, e.Name())
			if sid := match(p); sid != "" {
				if confirmed != "" {
					return p, sid
				}
				if path != "" {
					return "", "" // two rollouts in the same launch window
				}
				path, id = p, sid
			}
		}
	}
	if confirmed != "" {
		// A resumed session may have started in an older date partition.
		files, _ := filepath.Glob(filepath.Join(root, "*", "*", "*", "rollout-*.jsonl"))
		for _, p := range files {
			if !seen[filepath.Dir(p)] && strings.HasSuffix(p, "-"+confirmed+".jsonl") && match(p) != "" {
				return p, confirmed
			}
		}
	}
	return path, id
}

// codexMeta reads a rollout's session_meta: the session's folder, id and
// when it was created (zero when it does not say).
func codexMeta(path string) (cwd, id string, created time.Time) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", time.Time{}
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 8<<20)
	for i := 0; i < 5 && sc.Scan(); i++ {
		var l struct {
			Type    string `json:"type"`
			Payload struct {
				ID        string          `json:"id"`
				Cwd       string          `json:"cwd"`
				Timestamp string          `json:"timestamp"`
				Parent    string          `json:"parent_thread_id"`
				Source    json.RawMessage `json:"source"`
				Thread    string          `json:"thread_source"`
			} `json:"payload"`
		}
		if json.Unmarshal(sc.Bytes(), &l) == nil && l.Type == "session_meta" {
			var source struct {
				Subagent json.RawMessage `json:"subagent"`
			}
			_ = json.Unmarshal(l.Payload.Source, &source)
			if l.Payload.Parent != "" || len(source.Subagent) > 0 || l.Payload.Thread == "guardian_review" {
				return "", "", time.Time{}
			}
			created, _ = time.Parse(time.RFC3339Nano, l.Payload.Timestamp)
			return l.Payload.Cwd, l.Payload.ID, created
		}
	}
	return "", "", time.Time{}
}

// PermissionAnswer is a permission hook's output: allow, or deny with why.
func PermissionAnswer(allow bool, message string) []byte {
	d := map[string]any{"behavior": "deny"}
	if allow {
		d = map[string]any{"behavior": "allow"}
	} else if message != "" {
		d["message"] = message
	}
	b, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": "PermissionRequest", "decision": d}})
	return b
}

// QuestionAnswer is a PreToolUse hook's output that answers claude's
// AskUserQuestion with the user's picks, so the TUI asks nothing: the call
// is allowed with its input plus answers, question text → the chosen
// labels (several joined by ", "), as Claude Code's own dialog fills them.
func QuestionAnswer(input json.RawMessage, answers map[string]string) []byte {
	in := map[string]any{}
	json.Unmarshal(input, &in)
	in["answers"] = answers
	b, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName": "PreToolUse", "permissionDecision": "allow",
		"permissionDecisionReason": "用户在 Alcove 里回答了", "updatedInput": in}})
	return b
}

// CodexTranscriptByID is the rollout of codex session id under sessions/,
// or "": the file codex resumes ("rollout-<time>-<id>.jsonl").
func CodexTranscriptByID(id string) string {
	if id == "" {
		return ""
	}
	found := ""
	filepath.WalkDir(filepath.Join(CodexHome(), "sessions"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasPrefix(d.Name(), "rollout-") && strings.HasSuffix(d.Name(), "-"+id+".jsonl") {
			found = p
		}
		return nil
	})
	return found
}
