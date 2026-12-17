package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/pkg"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// Plugin hooks: before Alcove does certain things it asks the sidecars whose
// manifest lists the event, in name order. Each sees what the last one left,
// and may change the event's mutable fields or refuse. A plugin that fails
// or is late counts as having let it through, unless it declared onError
// "deny": then a broken guard refuses.

const (
	hookStartWait = 10 * time.Second
	hookWait      = 2 * time.Second
	maxHookReason = 500
	maxHookText   = 4 << 20
)

// HookPayload is an event's fields.
type HookPayload map[string]json.RawMessage

func (p HookPayload) set(key string, v any) HookPayload {
	p[key], _ = json.Marshal(v)
	return p
}

// Text is a string field, or "".
func (p HookPayload) Text(key string) string {
	var s string
	json.Unmarshal(p[key], &s)
	return s
}

// HookDenied says which plugin refused an action and why.
type HookDenied struct{ Event, Plugin, Reason string }

func (e *HookDenied) Error() string {
	return fmt.Sprintf("插件 %s 拒绝了这次操作：%s", e.Plugin, e.Reason)
}

func (a *App) hookPlugins(event, owner string) []host.Installed {
	recs, err := a.Plugins.List()
	if err != nil {
		a.pluginLog("host", "warn", "reading plugins for "+event+": "+err.Error())
		return nil
	}
	return slices.DeleteFunc(recs, func(r host.Installed) bool {
		_, listed := r.Contributes.SidecarHook(event)
		return !listed || r.Sidecar == "" || !r.EnabledFor(owner) || r.SignedBy < 0 && !a.Plugins.AllowUnsigned
	})
}

// PluginHookWanted reports whether a plugin takes part in event for
// workspaces of owner.
func (a *App) PluginHookWanted(event, owner string) bool {
	return len(a.hookPlugins(event, owner)) > 0
}

// RunPluginHook asks the plugins about event and returns the payload Alcove
// is to act on, or a *HookDenied.
func (a *App) RunPluginHook(ctx context.Context, event, owner string, payload HookPayload) (HookPayload, error) {
	for _, r := range a.hookPlugins(event, owner) {
		decl, _ := r.Contributes.SidecarHook(event)
		dec, err := a.Sidecars.Hook(ctx, r.Name, event, payload, hookStartWait, hookWait)
		// One removed, replaced or no longer for this workspace while it
		// decided does not speak for the user any more.
		if !slices.ContainsFunc(a.hookPlugins(event, owner), func(now host.Installed) bool { return now.Name == r.Name && now.SHA256 == r.SHA256 }) {
			a.pluginLog(r.Name, "warn", "hook "+event+" skipped: the plugin changed while it ran")
			continue
		}
		if err == nil && dec.Decision == "deny" {
			reason := strings.TrimSpace(dec.Reason)
			if reason != "" && len(reason) <= maxHookReason {
				return nil, &HookDenied{event, r.Name, reason}
			}
			err = errors.New("拒绝时没有给出 500 字节以内的原因")
		}
		if err != nil {
			a.pluginLog(r.Name, "warn", "hook "+event+": "+err.Error())
			if decl.OnError == "deny" {
				return nil, &HookDenied{event, r.Name, "插件没有正常应答，它要求此时拒绝（" + err.Error() + "）"}
			}
			continue
		}
		changed := maps.Clone(payload)
		for _, key := range pkg.HookPoints[event].Mutable {
			if v, ok := dec.Payload[key]; ok {
				changed[key] = v
			}
		}
		if err := checkHookChange(payload, changed); err != nil {
			a.pluginLog(r.Name, "warn", "hook "+event+": change ignored: "+err.Error())
			continue
		}
		payload = changed
	}
	return payload, nil
}

// NotifyPluginHook tells the plugins about event without waiting.
func (a *App) NotifyPluginHook(event, owner string, payload HookPayload) {
	for _, r := range a.hookPlugins(event, owner) {
		a.Sidecars.Notify(r.Name, "onHook", map[string]any{"event": event, "payload": payload})
	}
}

// checkHookChange keeps a plugin to the shape of each field it may change.
func checkHookChange(before, after HookPayload) error {
	for key, v := range after {
		if string(v) == string(before[key]) {
			continue
		}
		var err error
		switch key {
		case "enter":
			var b *bool
			if err = json.Unmarshal(v, &b); err == nil && b == nil {
				err = errors.New("not a boolean")
			}
		case "input":
			var m map[string]json.RawMessage
			if err = json.Unmarshal(v, &m); err == nil && m == nil {
				err = errors.New("not an object")
			}
		case "env":
			var m map[string]string
			if err = json.Unmarshal(v, &m); err == nil {
				_, err = hookEnv(m)
			}
		default:
			var s *string
			if err = json.Unmarshal(v, &s); err == nil {
				switch {
				case s == nil || len(*s) > maxHookText || !utf8.ValidString(*s):
					err = errors.New("not a text of acceptable length")
				case key != "text" && strings.TrimSpace(*s) == "":
					err = errors.New("is empty")
				case key != "text" && strings.ContainsRune(*s, 0):
					err = errors.New("holds a NUL")
				}
			}
		}
		if err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
	}
	return nil
}

func hookEnv(m map[string]string) ([]string, error) {
	if len(m) > 64 {
		return nil, errors.New("more than 64 variables")
	}
	var out []string
	for _, k := range slices.Sorted(maps.Keys(m)) {
		up := strings.ToUpper(k)
		if !termsess.ValidEnvName(k) || strings.HasPrefix(up, "ALCOVE_") || up == "DSH_HOME" || len(m[k]) > 32<<10 || strings.ContainsRune(m[k], 0) {
			return nil, fmt.Errorf("variable %q is not allowed", k)
		}
		out = append(out, k+"="+m[k])
	}
	return out, nil
}

// hookNewWorkspace asks about a folder about to become a workspace and
// returns the name to give it.
func (a *App) hookNewWorkspace(ctx context.Context, name, dir string) (string, error) {
	if !a.PluginHookWanted("workspace.create.before", workspace.Personal) {
		return name, nil
	}
	shown := name
	if shown == "" {
		shown = filepath.Base(dir)
	}
	out, err := a.RunPluginHook(ctx, "workspace.create.before", workspace.Personal,
		HookPayload{}.set("kind", "folder").set("path", dir).set("name", shown))
	if err != nil {
		return "", err
	}
	if got := out.Text("name"); got != shown {
		return got, nil
	}
	return name, nil
}

// hookPrompt asks about a prompt Alcove or a plugin, not a person, is about
// to give the agent of a task.
func (a *App) hookPrompt(ctx context.Context, wsID, sessionID, agent, kind, text string) (string, error) {
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		return text, err
	}
	if !a.PluginHookWanted("agent.prompt.before", w.OwnerName()) {
		return text, nil
	}
	out, err := a.RunPluginHook(ctx, "agent.prompt.before", w.OwnerName(), HookPayload{}.set("agent", agent).
		set("workspaceId", wsID).set("terminalId", sessionID).set("prompt", text).set("inputKind", kind))
	if err != nil {
		return "", err
	}
	return out.Text("prompt"), nil
}

// HookLaunchPrompt is hookPrompt for what a terminal's agent starts with.
func (a *App) HookLaunchPrompt(ctx context.Context, wsID, sessionID, agent, text string) (string, error) {
	return a.hookPrompt(ctx, wsID, sessionID, agent, "launch", text)
}

// hookTerminalSend asks about text another device hands to a terminal
// session as a whole (its keys are never asked about). enter is whether
// Enter follows it.
func (a *App) hookTerminalSend(ctx context.Context, w *workspace.Workspace, t tasks.Task, req mesh.TaskSendRequest) (text string, enter bool, err error) {
	launch := req.InputKind == "launch"
	if t.Terminal == nil {
		return req.Text, true, nil
	}
	if t.Terminal.Program != termsess.Shell {
		if launch {
			text, err = a.hookPrompt(ctx, w.ID, t.ID, t.Terminal.Program, "launch", req.Text)
			return text, true, err
		}
		return req.Text, true, nil // a person's message to their agent
	}
	if !a.PluginHookWanted("terminal.send", w.OwnerName()) {
		return req.Text, true, nil
	}
	kind := "driving"
	if launch {
		kind = "launch"
	}
	out, err := a.RunPluginHook(ctx, "terminal.send", w.OwnerName(), HookPayload{}.set("workspaceId", w.ID).
		set("terminalId", t.ID).set("text", req.Text).set("enter", true).set("inputKind", kind))
	if err != nil {
		return "", false, err
	}
	json.Unmarshal(out["enter"], &enter)
	return out.Text("text"), enter, nil
}

// HookLaunch asks about the agent terminal l is about to start in w, and
// puts what the plugins made of it into l. A saved session coming back is
// not asked about, but its tool calls still are.
func (a *App) HookLaunch(ctx context.Context, w *workspace.Workspace, l *termsess.Launch) error {
	owner := w.OwnerName()
	l.AllTools = l.Program == termsess.Claude && (a.PluginHookWanted("agent.tool.before", owner) || a.PluginHookWanted("agent.tool.after", owner))
	if l.Resume || l.Program == termsess.Shell || !a.PluginHookWanted("agent.launch.before", owner) {
		return nil
	}
	var err error
	l.Raw, l.PluginEnv, err = a.hookCommand(ctx, w, l.Program, l.ID, l.CommandLine())
	return err
}

// hookCommand asks about an agent's command line: raw is another one to run
// in its place, "" keeps it.
func (a *App) hookCommand(ctx context.Context, w *workspace.Workspace, program, id, command string) (raw string, env []string, err error) {
	out, err := a.RunPluginHook(ctx, "agent.launch.before", w.OwnerName(), HookPayload{}.set("agent", program).
		set("workspaceId", w.ID).set("workspaceKind", "folder").set("terminalId", id).
		set("command", command).set("env", map[string]string{}))
	if err != nil {
		return "", nil, err
	}
	if got := out.Text("command"); got != command {
		raw = got
	}
	var vars map[string]string
	json.Unmarshal(out["env"], &vars)
	env, err = hookEnv(vars)
	return raw, env, err
}

// HookACPLaunch is HookLaunch for an agent Alcove talks to over ACP, without
// a terminal: a line a plugin changed runs in a shell of its own.
func (a *App) HookACPLaunch(ctx context.Context, w *workspace.Workspace, program, id string, resume bool, inv agents.Invocation) (agents.Invocation, error) {
	if resume || !a.PluginHookWanted("agent.launch.before", w.OwnerName()) {
		return inv, nil
	}
	raw, env, err := a.hookCommand(ctx, w, program, id, termsess.CommandLine(append([]string{inv.Command}, inv.Args...)))
	if err != nil {
		return inv, err
	}
	inv.Env = slices.Concat(inv.Env, env)
	if raw != "" {
		inv.Command, inv.Args = "/bin/sh", []string{"-c", raw}
		if runtime.GOOS == "windows" {
			if inv.Command, err = exec.LookPath("powershell.exe"); err != nil {
				return inv, err
			}
			inv.Args = []string{"-NoLogo", "-NoProfile", "-Command", raw}
		}
	}
	return inv, nil
}

// sendTerminal hands text another device sent as a whole to the terminal
// session t, once the plugins were asked about it.
func (a *App) sendTerminal(ctx context.Context, w *workspace.Workspace, t tasks.Task, req mesh.TaskSendRequest) error {
	text, enter, err := a.hookTerminalSend(ctx, w, t, req)
	if err != nil {
		return err
	}
	if enter {
		return a.Terminals.RemoteTerminalSend(ctx, w.ID, t.ID, text)
	}
	// Never with Enter instead: that would run the line.
	tc, ok := a.Terminals.(TerminalController)
	if !ok {
		return errors.New("插件要求只填入不回车，这个终端做不到，没有发送")
	}
	return tc.RemoteTerminalInput(w.ID, t.ID, []byte(text))
}

// AgentToolHook takes a terminal agent's tool calls to the plugins. True
// means hk is answered; the rest (and the agent's own dialogs, which the
// session answers) are the session's to handle.
func (a *App) AgentToolHook(wsID, sessionID, program string, hk *termsess.Hook) bool {
	if hk.Event != "PreToolUse" && hk.Event != "PostToolUse" {
		return false
	}
	tool := hk.Field("tool_name")
	dialog := slices.Contains(strings.Split(termsess.TerminalTools, "|"), tool)
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		if !dialog {
			hk.Abstain()
		}
		return !dialog
	}
	var in struct {
		Input  json.RawMessage `json:"tool_input"`
		Output json.RawMessage `json:"tool_response"`
	}
	json.Unmarshal(hk.Payload, &in)
	if len(in.Input) == 0 {
		in.Input = json.RawMessage("{}")
	}
	payload := HookPayload{"input": in.Input}.set("agent", program).set("workspaceId", wsID).
		set("terminalId", sessionID).set("tool", tool).set("callId", hk.Field("tool_use_id"))
	if hk.Event == "PostToolUse" {
		if len(in.Output) > 0 {
			payload["output"] = in.Output
		}
		a.NotifyPluginHook("agent.tool.after", w.OwnerName(), payload)
		if !dialog {
			hk.Abstain()
		}
		return !dialog
	}
	out, err := a.RunPluginHook(context.Background(), "agent.tool.before", w.OwnerName(), payload)
	var denied *HookDenied
	switch {
	case errors.As(err, &denied):
		hk.Answer(termsess.ToolDenied(denied.Plugin + "：" + denied.Reason))
		return true
	case dialog:
		return false
	case err == nil && !sameJSON(out["input"], in.Input):
		hk.Answer(termsess.ToolInput(out["input"]))
	default:
		hk.Abstain()
	}
	return true
}

func sameJSON(a, b json.RawMessage) bool {
	var x, y bytes.Buffer
	return json.Compact(&x, a) == nil && json.Compact(&y, b) == nil && bytes.Equal(x.Bytes(), y.Bytes())
}

// PluginEditorSave asks about text about to be saved from an editor over
// path, for the windows of this host too.
func (a *App) PluginEditorSave(ctx context.Context, req mesh.PluginSaveHookRequest) (mesh.PluginSaveHookResponse, error) {
	var res mesh.PluginSaveHookResponse
	w, err := a.Workspaces.Find(req.WorkspaceID)
	if err != nil {
		return res, err
	}
	out, err := a.RunPluginHook(ctx, "editor.save.before", w.OwnerName(),
		HookPayload{}.set("workspaceId", w.ID).set("path", req.Path).set("text", req.Text))
	var denied *HookDenied
	if errors.As(err, &denied) {
		res.Denied = denied.Error()
		return res, nil
	}
	if err != nil {
		return res, err
	}
	res.Text = out.Text("text")
	return res, nil
}
