package app

import (
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// What runs is kept on disk so that it outlives a restart of the resident
// host (ADR 0017 决定 2): the runtimes the user pinned, and the plugins'
// panel tasks as last pushed, which show, marked as waiting for their
// plugin, until the plugin's sidecar pushes again. The worktree queue is
// not kept: its prompts belong to plugin sessions that recover on their
// own after a restart, and replaying them could run a prompt twice.

func (a *App) pinsFile() string  { return filepath.Join(a.Layout.HostState(), "pins.json") }
func (a *App) panelFile() string { return filepath.Join(a.Layout.HostState(), "panel.json") }

// savePins writes the pinned runtimes.
func (a *App) savePins() {
	if err := writeHostState(a.pinsFile(), a.Runtimes.PinnedKeys()); err != nil {
		log.Printf("save pins: %v", err)
	}
}

// restorePins pins again what was pinned when Alcove last ran.
func (a *App) restorePins() {
	var keys []alrt.Key
	if err := fsutil.ReadJSON(a.pinsFile(), &keys); err != nil {
		log.Printf("read pins: %v", err)
	}
	for _, k := range keys {
		a.Runtimes.Pin(k, true)
	}
}

// savedPanel is panel.json: each plugin's tasks, by id.
type savedPanel map[string]map[string]savedPanelTask

// savedPanelTask is a task as last pushed, with when it last changed: a
// restart shows it as old as it is, not as just updated (upsertTask keeps
// the time of a task pushed again unchanged).
type savedPanelTask struct {
	sidecar.PanelTask
	UpdatedAt time.Time `json:"updatedAt"`
}

// savePanel writes the plugins' panel tasks; a.panel.mu is not held.
func (a *App) savePanel() {
	a.panel.mu.Lock()
	out := savedPanel{}
	for plugin, m := range a.panel.byPlug {
		out[plugin] = map[string]savedPanelTask{}
		for id, t := range m {
			out[plugin][id] = savedPanelTask{PanelTask: t.PanelTask, UpdatedAt: t.UpdatedAt}
		}
	}
	a.panel.mu.Unlock()
	if err := writeHostState(a.panelFile(), out); err != nil {
		log.Printf("save panel: %v", err)
	}
}

// restorePanel shows the panel tasks pushed before the restart by plugins
// still installed, until they push again (dropPluginTasks at the handshake
// replaces them).
func (a *App) restorePanel(installed map[string]bool) {
	var saved savedPanel
	if err := fsutil.ReadJSON(a.panelFile(), &saved); err != nil {
		log.Printf("read panel: %v", err)
		return
	}
	a.panel.mu.Lock()
	defer a.panel.mu.Unlock()
	for plugin, m := range saved {
		if a.panel.byPlug == nil {
			a.panel.byPlug = map[string]map[string]*PanelTask{}
		}
		if a.panel.byPlug[plugin] != nil || !installed[plugin] {
			continue // the plugin pushed already, or is gone
		}
		tasks := map[string]*PanelTask{}
		for id, t := range m {
			tasks[id] = &PanelTask{PanelTask: t.PanelTask, Plugin: plugin, Restored: true, UpdatedAt: t.UpdatedAt}
		}
		a.panel.byPlug[plugin] = tasks
	}
}

func writeHostState(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return fsutil.WriteJSON(path, v, 0o600)
}
