package shell

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// Where the window itself waits for plugins' hooks: an agent about to start
// in a terminal, and a file about to be saved. The rest is in internal/app.

// hookTerminal asks plugins about a terminal's start, off the UI thread:
// its first message, then its command line. kept says why the message was
// refused; an error refuses the start.
func (s *Shell) hookTerminal(ctx context.Context, w workspace.Workspace, id string, meta tasks.Terminal, ts *termState, gen int, resume bool, first string) (hooked termsess.PluginLaunch, msg, kept string, err error) {
	msg = first
	if first != "" && meta.Program != termsess.Shell {
		msg, err = s.App.HookLaunchPrompt(ctx, w.ID, id, meta.Program, first)
		if err != nil {
			msg, kept, err = "", "第一句话没有发出，留在输入框里："+describe(err), nil
		}
	}
	var opts termsess.Options
	s.mu.Lock()
	stale := ts.gen != gen
	opts = ts.options
	s.mu.Unlock()
	if stale {
		return hooked, msg, kept, errors.New("这次启动已取消")
	}
	// The command line startProgram builds, for the plugins to see.
	node, hookFile, herr := s.App.TerminalHook()
	if herr != nil {
		node, hookFile = "", ""
	}
	data := s.App.TerminalDir(id)
	l := termsess.Launch{Options: opts, Program: meta.Program, ID: id, Node: node, HookFile: hookFile,
		SettingsFile: filepath.Join(data, termsess.SettingsName), LogFile: filepath.Join(data, termsess.AgyLogName),
		AgentSession: meta.AgentSession, Resume: resume}
	if a, ok := agents.Get(meta.Program); ok && !termsess.Rich(meta.Program) {
		l.Argv = a.Argv("")
		if a.TakesPrompt() && msg != "" {
			l.Argv = a.Argv(msg)
		}
	}
	err = s.App.HookLaunch(ctx, &w, &l)
	return l.PluginLaunch, msg, kept, err
}

// saveHook is the plugins' say in saving path: which take part is known
// from the manifests, so that a save none asked for stays as it was.
type saveHook struct {
	ws, rel string
	closed  bool // one of them refuses when it cannot be asked
}

// saveHookFor is nil when no plugin takes part in v's saves.
func (s *Shell) saveHookFor(v *wsView, path string) *saveHook {
	var h *saveHook
	for _, r := range s.extensionsFor(v.ws.OwnerName()) {
		if decl, ok := r.Contributes.SidecarHook("editor.save.before"); ok && r.Sidecar != "" && r.EnabledFor(v.ws.OwnerName()) {
			if h == nil {
				h = &saveHook{ws: v.ws.ID, rel: path}
				if rel, err := filepath.Rel(v.ws.Dir, path); err == nil && filepath.IsLocal(rel) {
					h.rel = filepath.ToSlash(rel)
				}
			}
			h.closed = h.closed || decl.OnError == "deny"
		}
	}
	return h
}

// ask runs the hook off the UI thread and returns the text to save.
func (h *saveHook) ask(s *Shell, text string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	req := mesh.PluginSaveHookRequest{WorkspaceID: h.ws, Path: h.rel, Text: text}
	var res mesh.PluginSaveHookResponse
	var err error
	if s.ext.saveHookCall != nil {
		res, err = s.ext.saveHookCall(ctx, req)
	} else if id := s.HostID(); id == "" {
		res, err = s.App.PluginEditorSave(ctx, req)
	} else {
		var rc *mesh.RemoteClient
		if rc, err = s.App.Mesh.Connect(ctx, id); err == nil {
			err = rc.Call(ctx, mesh.MethodPluginSaveHook, req, &res)
		}
	}
	switch {
	case err != nil && h.closed:
		return "", errors.New("插件要求保存前检查，但现在问不到它：" + strings.TrimSpace(describe(err)))
	case err != nil:
		s.post(func() { s.extensionLog("保存前检查已跳过 · " + describe(err)) })
		return text, nil
	case res.Denied != "":
		return "", errors.New(res.Denied)
	}
	return res.Text, nil
}
