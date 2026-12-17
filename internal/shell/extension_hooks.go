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

// hookedStart is a terminal session's start as the plugins left it.
type hookedStart struct {
	inv     agents.Invocation
	plugin  termsess.PluginLaunch
	first   string
	refused string // why first is not to be sent
}

// hookTerminal asks plugins about a session's start, off the UI thread: its
// first message, then its command line, over ACP or in a terminal. An error
// refuses the start.
func (s *Shell) hookTerminal(v *wsView, tk *taskView, w workspace.Workspace, meta tasks.Terminal, gen int, resume bool, first string, inv agents.Invocation) (hookedStart, error) {
	// A context of its own: the start's ended with the making of the task's
	// own copy (finishCopy). Each plugin's answer has its own time limit.
	ctx := context.Background()
	h := hookedStart{inv: inv, first: first}
	id, ts := tk.meta.ID, tk.term
	var err error
	if first != "" && meta.Program != termsess.Shell {
		if h.first, err = s.App.HookLaunchPrompt(ctx, w.ID, id, meta.Program, first); err != nil {
			h.first, h.refused = "", tx("第一句话没有发出，留在输入框里：")+describe(err)
		}
	}
	if meta.View == viewACP {
		h.inv, err = s.App.HookACPLaunch(ctx, &w, meta.Program, id, resume, inv)
		return h, err
	}
	s.mu.Lock()
	stale, opts, dir := ts.gen != gen, ts.options, terminalDir(v, tk)
	s.mu.Unlock()
	if stale {
		return h, errors.New("这次启动已取消")
	}
	l, _, err := s.programLaunch(w.ID, id, dir, meta, inv, opts, resume, h.first)
	if err != nil {
		return h, err
	}
	err = s.App.HookLaunch(ctx, &w, &l)
	h.plugin = l.PluginLaunch
	return h, err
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
