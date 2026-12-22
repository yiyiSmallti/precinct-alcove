package pkg

import (
	"path"
	"slices"
	"strings"
)

// A hook without a command goes to the plugin's sidecar (onHook) with its
// payload. Alcove waits for the deciding ones, which may change the Mutable
// fields or refuse the action. A hook with a command only runs that command.

// HookPoint is one place where a sidecar takes part in what Alcove does.
type HookPoint struct {
	Decides bool
	Mutable []string
}

// HookPoints are the events a sidecar hook may name.
var HookPoints = map[string]HookPoint{
	"terminal.send":           {Decides: true, Mutable: []string{"text", "enter"}},
	"workspace.create.before": {Decides: true, Mutable: []string{"name"}},
	"workspace.create.after":  {},
	"agent.launch.before":     {Decides: true, Mutable: []string{"command", "env"}},
	"agent.prompt.before":     {Decides: true, Mutable: []string{"prompt"}},
	"agent.tool.before":       {Decides: true, Mutable: []string{"input"}},
	"agent.tool.after":        {},
	"editor.save.before":      {Decides: true, Mutable: []string{"text"}},
}

// observedEvents are what a hook with a command may name.
var observedEvents = []string{"workspace.changed", "workspace.created", "workspace.removed", "workspace.create.after", "agent.status.changed", "editor.typography.changed", "editor.save.after", "editor.open"}

// SidecarHook returns the plugin's own hook for event.
func (c *Contributions) SidecarHook(event string) (Hook, bool) {
	if c != nil {
		for _, h := range c.Hooks {
			if h.Event == event && h.Command == "" {
				return h, true
			}
		}
	}
	return Hook{}, false
}

// readsContent reports whether the plugin is given text of the user's: such
// a plugin must say in alcove.profiles which workspaces it is for.
func (c *Contributions) readsContent() bool {
	if c == nil {
		return false
	}
	for _, h := range c.Hooks {
		if h.Command == "" {
			return true
		}
	}
	for _, e := range c.Editors {
		if e.Entry != "" {
			return true
		}
	}
	return false
}

// MissingFiles are the files the manifest names that the archive lacks:
// what would leave an installed plugin unable to start. Only a package
// read by Inspect knows its files. Other systems' entries count only when
// goos is "", as for an author's check.
func (p *Package) MissingFiles(goos string) []string {
	if p.Alcove == nil || p.files == nil {
		return nil
	}
	a := p.Alcove
	var out []string
	need := func(rel string) {
		if rel != "" && !p.files[path.Clean(strings.ReplaceAll(rel, `\`, "/"))] && !slices.Contains(out, rel) {
			out = append(out, rel)
		}
	}
	for _, key := range sortedKeys(a.Sidecar) {
		if goos == "" || key == goos || key == NodeCommand {
			need(a.Sidecar[key])
		}
	}
	for _, name := range sortedKeys(a.MCP) {
		srv := a.MCP[name]
		for _, key := range []string{"darwin", "windows", "linux"} {
			if cmd, ok := srv.CommandFor(key); ok && cmd != NodeCommand && (goos == "" || key == goos) {
				need(cmd)
			}
		}
		for _, arg := range srv.Args {
			if rel, ok := strings.CutPrefix(arg, PackagePlaceholder+"/"); ok && slices.Contains([]string{".js", ".mjs", ".cjs"}, path.Ext(rel)) {
				need(rel)
			}
		}
	}
	need(a.Avatar)
	return out
}
