package termsess

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/progstatus"
)

// statusHooks is how a program's hooks report its state to Alcove: the
// events, and the file it reads them from (status_install.go).
type statusHooks struct {
	// dir is the program's configuration folder under the home directory;
	// env, when set to an absolute path, names another one.
	dir, env, file string
	events         []string
	shape          hookShape
	timeout        int
	// tools is the matcher of the tool events, "" for a program that takes
	// none.
	tools string
	// at is the path of the events in the file.
	at []string
	// own marks a file of Alcove's alone, beside the user's own.
	own bool
	// quiet programs take what a hook prints for a decision or for the
	// model to read: the script prints nothing.
	quiet bool
	// set are fields the file has to have for its hooks to run; version is
	// added only when missing.
	version any
	enable  bool
}

type hookShape int

const (
	nested  hookShape = iota // {matcher, hooks: [{type, command, timeout}]}
	flat                     // {command, timeout}
	shells                   // {type, bash or powershell, timeoutSec}
	listed                   // a list of {name, trigger, matcher, action, timeout}
	toml                     // [[hooks]] tables
	plugged                  // a plugin file
)

var (
	claudeEvents = []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse", "PermissionRequest", "Notification", "Stop", "SessionEnd"}
	failEvents   = append(append([]string(nil), claudeEvents...), "StopFailure", "PostToolUseFailure")
	hooksKey     = []string{"hooks"}
)

var statusPrograms = map[string]statusHooks{
	"gemini":     {dir: ".gemini", file: "settings.json", events: []string{"BeforeAgent", "AfterAgent", "BeforeTool", "AfterTool", "Notification"}, timeout: 5000, at: hooksKey},
	"openclaude": {dir: ".openclaude", file: "settings.json", events: claudeEvents, timeout: 5, at: hooksKey},
	"qwen":       {dir: ".qwen", env: "QWEN_HOME", file: "settings.json", events: failEvents, timeout: 5, at: hooksKey},
	"codebuddy":  {dir: ".codebuddy", file: "settings.json", events: failEvents, timeout: 5, at: hooksKey},
	"qoder":      {dir: ".qoder", file: "settings.json", events: failEvents, timeout: 5, at: hooksKey},
	"qoder-cn":   {dir: ".qoder-cn", file: "settings.json", events: failEvents, timeout: 5, at: hooksKey},
	"cursor-agent": {dir: ".cursor", file: "hooks.json", shape: flat, timeout: 5, at: hooksKey, version: 1,
		events: []string{"beforeSubmitPrompt", "stop", "preToolUse", "postToolUse", "postToolUseFailure", "beforeShellExecution", "beforeMCPExecution"}},
	"copilot": {dir: ".copilot", env: "COPILOT_HOME", file: "hooks/alcove.json", shape: shells, timeout: 5, at: hooksKey, version: 1, own: true,
		events: []string{"SessionStart", "SessionEnd", "UserPromptSubmit", "PreToolUse", "PostToolUse", "PostToolUseFailure", "Stop", "ErrorOccurred", "PermissionRequest", "Notification"}},
	"droid": {dir: ".factory", file: "settings.json", timeout: 5, at: hooksKey, tools: "*", quiet: true,
		events: []string{"SessionStart", "UserPromptSubmit", "Stop", "PreToolUse", "PostToolUse", "Notification"}},
	"kimi": {dir: ".kimi-code", env: "KIMI_CODE_HOME", file: "config.toml", shape: toml, timeout: 5, quiet: true,
		events: []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse", "PostToolUseFailure", "PermissionRequest", "Stop", "StopFailure", "Interrupt"}},
	"grok": {dir: ".grok", env: "GROK_HOME", file: "hooks/alcove-status.json", timeout: 5, at: hooksKey, tools: ".*", own: true, quiet: true,
		events: []string{"SessionStart", "UserPromptSubmit", "Stop", "StopCancelled", "StopFailure", "SessionEnd", "PreToolUse", "PostToolUse", "PostToolUseFailure", "Notification"}},
	"devin": {dir: ".config/devin", file: "config.json", timeout: 5, at: hooksKey,
		events: []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse", "PermissionRequest", "PostCompaction", "Stop", "SessionEnd"}},
	"command-code": {dir: ".commandcode", file: "settings.json", timeout: 5, at: hooksKey, tools: ".*",
		events: []string{"PreToolUse", "PostToolUse", "Stop"}},
	"zcode": {dir: ".zcode", file: "cli/config.json", timeout: 5, at: []string{"hooks", "events"}, enable: true,
		events: []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PermissionRequest", "PostToolUse", "PostToolUseFailure", "Stop"}},
	"kiro": {dir: ".kiro", env: "KIRO_HOME", file: "hooks/alcove-agent-status.json", shape: listed, timeout: 10, tools: "*", version: "v1", own: true,
		events: []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse", "Stop", "SessionEnd"}},
	"amp": {dir: ".config/amp", file: "plugins/alcove-agent-status.ts", shape: plugged, own: true,
		events: []string{"AgentStart", "ToolCall", "ToolResult", "AgentEnd"}},
}

// statusDir is the folder the program reads its configuration from.
func statusDir(program string) string {
	p, ok := statusPrograms[program]
	if !ok {
		return ""
	}
	if p.env != "" && filepath.IsAbs(os.Getenv(p.env)) {
		return os.Getenv(p.env)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	switch {
	case program == "droid" && filepath.IsAbs(os.Getenv("FACTORY_HOME_OVERRIDE")):
		home = os.Getenv("FACTORY_HOME_OVERRIDE")
	case program == "amp" && filepath.IsAbs(os.Getenv("XDG_CONFIG_HOME")):
		return filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "amp")
	case program == "devin" && runtime.GOOS == "windows" && os.Getenv("APPDATA") != "":
		return filepath.Join(os.Getenv("APPDATA"), "devin")
	}
	return filepath.Join(home, filepath.FromSlash(p.dir))
}

// StatusPath is the file ChangeStatusHooks changes for program, "" for a
// program whose hooks Alcove does not know.
func StatusPath(program string) string {
	dir := statusDir(program)
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, filepath.FromSlash(statusPrograms[program].file))
}

// StatusReport is the state event alone tells.
func StatusReport(program, event string) (progstatus.Report, bool) {
	event, ok := strings.CutPrefix(event, "status-")
	if _, known := statusPrograms[program]; !ok || !known {
		return progstatus.Report{}, false
	}
	r := progstatus.Report{App: program}
	switch event {
	case "SessionStart":
		r.State = progstatus.Idle
	case "UserPromptSubmit", "BeforeAgent", "BeforeTool", "AfterTool", "PreToolUse", "PostToolUse", "PostToolUseFailure", "PostCompaction",
		"beforeSubmitPrompt", "preToolUse", "postToolUse", "postToolUseFailure", "beforeShellExecution", "beforeMCPExecution",
		"AgentStart", "ToolCall", "ToolResult":
		r.State = progstatus.Working
	case "AfterAgent", "Stop", "SessionEnd", "stop", "StopCancelled", "Interrupt", "AgentEnd":
		r.State = progstatus.Done
	case "StopFailure", "ErrorOccurred":
		r.State = progstatus.Error
	case "PermissionRequest":
		r.State, r.Kind, r.Message = progstatus.Blocked, "permission", "请在终端确认权限"
	case "Notification":
		r.State, r.Kind, r.Message = progstatus.Blocked, "question", "请查看终端提示"
	default:
		return r, false
	}
	return r, true
}

// HookReport is the state a call of program's status hooks tells, with what
// its payload adds; nil when it tells none. ours is false for a hook that
// is not a status hook.
func HookReport(program string, h *Hook) (r *progstatus.Report, ours bool) {
	event, ok := strings.CutPrefix(h.Event, "status-")
	if _, known := statusPrograms[program]; !ok || !known {
		return nil, false
	}
	got, ok := StatusReport(program, h.Event)
	if !ok {
		return nil, true
	}
	var p struct {
		Type      string `json:"notification_type"`
		Message   string `json:"message"`
		Tool      string `json:"tool_name"`
		Risk      string `json:"riskLevel"`
		Recovers  bool   `json:"recoverable"`
		Subagents string `json:"subagentType"`
	}
	_ = json.Unmarshal(h.Payload, &p)
	if p.Subagents != "" {
		return nil, true // the turn is the main agent's
	}
	asks := false
	switch strings.ToLower(strings.NewReplacer("_", "", "-", "").Replace(p.Tool)) {
	case "askuserquestion", "askuser", "askfollowupquestion":
		asks = true
	}
	block := func(kind, message string) { got.State, got.Kind, got.Message = progstatus.Blocked, kind, message }
	switch event {
	case "PreToolUse", "preToolUse":
		switch {
		case asks:
			block("question", "请在终端里回答它的提问")
		case program == "droid" && strings.EqualFold(p.Risk, "high"):
			block("permission", "请在终端确认权限")
		}
	case "PermissionRequest":
		switch {
		case asks:
			block("question", "请在终端里回答它的提问")
		case program == "copilot":
			// It fires before Copilot's own rules decide; its notification
			// says when the user is asked.
			got = progstatus.Report{App: program, State: progstatus.Working}
		}
	case "ErrorOccurred":
		if p.Recovers {
			got.State = progstatus.Working
		}
	case "Notification":
		msg := strings.ToLower(p.Message)
		approval := strings.Contains(strings.ToLower(p.Type), "permission") || strings.Contains(msg, "permission") || strings.Contains(msg, "approve") || strings.Contains(msg, "approval")
		switch {
		case p.Type == "idle_prompt":
			return nil, true // it waits for the next message
		case approval:
			block("permission", "请在终端确认权限")
		case program == "droid" && (strings.Contains(msg, "waiting for input") || strings.Contains(msg, "waiting for your input")):
			got = progstatus.Report{App: program, State: progstatus.Done}
		case (program == "copilot" || program == "droid" || program == "grok") && p.Type != "elicitation_dialog":
			return nil, true // only news
		}
	}
	return &got, true
}
