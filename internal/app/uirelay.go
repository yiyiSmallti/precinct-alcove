package app

import (
	"encoding/json"
	"sync"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// UIRelay is the resident host's UI for its plugins (ADR 0017 第 2 期): it
// keeps what they register (settings pages, sidebar items, cards) and pushes
// each change to the windows attached to it, which show it as their own;
// a window that attaches reads the whole set (remote.ui.list).
type UIRelay struct {
	App *App
	mu  sync.Mutex
	set map[string]map[string]mesh.UIContribution // plugin → id
}

// NewUIRelay is set as Config.SidecarUI on a host without a window; App is
// filled in once the App exists.
func NewUIRelay() *UIRelay { return &UIRelay{set: map[string]map[string]mesh.UIContribution{}} }

func (r *UIRelay) push(p mesh.UIPush) {
	if r.App != nil && r.App.Mesh != nil {
		r.App.Mesh.BroadcastNotification(mesh.NotifyUI, p)
	}
}

// Register implements sidecar.UISink.
func (r *UIRelay) Register(plugin string, c sidecar.Contribution) error {
	uc := mesh.UIContribution{ID: c.ID, Type: c.Type, Raw: c.Raw}
	r.mu.Lock()
	if r.set[plugin] == nil {
		r.set[plugin] = map[string]mesh.UIContribution{}
	}
	r.set[plugin][c.ID] = uc
	r.mu.Unlock()
	r.push(mesh.UIPush{Op: "register", Plugin: plugin, Contribution: &uc})
	return nil
}

// Update implements sidecar.UISink.
func (r *UIRelay) Update(plugin, id string, data json.RawMessage) error {
	r.mu.Lock()
	if uc, ok := r.set[plugin][id]; ok {
		uc.Raw = data // as the window keeps it: the update replaces the contribution's object
		r.set[plugin][id] = uc
	}
	r.mu.Unlock()
	r.push(mesh.UIPush{Op: "update", Plugin: plugin, ID: id, Data: data})
	return nil
}

// Unregister implements sidecar.UISink.
func (r *UIRelay) Unregister(plugin, id string) {
	r.mu.Lock()
	delete(r.set[plugin], id)
	r.mu.Unlock()
	r.push(mesh.UIPush{Op: "unregister", Plugin: plugin, ID: id})
}

// list is every plugin's contributions, for a window that attaches.
func (r *UIRelay) list() []mesh.UIPush {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []mesh.UIPush
	for plugin, m := range r.set {
		for _, uc := range m {
			uc := uc
			out = append(out, mesh.UIPush{Op: "register", Plugin: plugin, Contribution: &uc})
		}
	}
	return out
}
