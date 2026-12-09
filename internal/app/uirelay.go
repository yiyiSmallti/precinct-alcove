package app

import (
	"crypto/rand"
	"encoding/hex"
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
	App   *App
	mu    sync.Mutex
	set   map[string]map[string]mesh.UIPush // plugin → id → its last register
	seq   int64
	epoch string
}

// NewUIRelay is set as Config.SidecarUI on a host without a window; App is
// filled in once the App exists.
func NewUIRelay() *UIRelay {
	return &UIRelay{set: map[string]map[string]mesh.UIPush{}, epoch: randomEpoch()}
}

func randomEpoch() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func (r *UIRelay) push(p mesh.UIPush) {
	p.Epoch = r.epoch
	if r.App != nil && r.App.Mesh != nil {
		r.App.Mesh.BroadcastNotification(mesh.NotifyUI, p)
	}
}

// Register implements sidecar.UISink.
func (r *UIRelay) Register(plugin string, c sidecar.Contribution) error {
	uc := mesh.UIContribution{ID: c.ID, Type: c.Type, Raw: c.Raw}
	r.mu.Lock()
	if r.set[plugin] == nil {
		r.set[plugin] = map[string]mesh.UIPush{}
	}
	r.seq++
	p := mesh.UIPush{Op: "register", Plugin: plugin, Contribution: &uc, Seq: r.seq}
	r.set[plugin][c.ID] = p
	r.mu.Unlock()
	r.push(p)
	return nil
}

// Update implements sidecar.UISink.
func (r *UIRelay) Update(plugin, id string, data json.RawMessage) error {
	r.mu.Lock()
	r.seq++
	seq := r.seq
	if p, ok := r.set[plugin][id]; ok {
		uc := *p.Contribution
		uc.Raw = data // as the window keeps it: the update replaces the contribution's object
		p.Contribution, p.Seq = &uc, seq
		r.set[plugin][id] = p
	}
	r.mu.Unlock()
	r.push(mesh.UIPush{Op: "update", Plugin: plugin, ID: id, Data: data, Seq: seq})
	return nil
}

// Unregister implements sidecar.UISink.
func (r *UIRelay) Unregister(plugin, id string) {
	r.mu.Lock()
	delete(r.set[plugin], id)
	r.seq++
	seq := r.seq
	r.mu.Unlock()
	r.push(mesh.UIPush{Op: "unregister", Plugin: plugin, ID: id, Seq: seq})
}

// list is every plugin's contributions, for a window that attaches.
func (r *UIRelay) list() mesh.UIList {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := mesh.UIList{Epoch: r.epoch, Seq: r.seq, Items: []mesh.UIPush{}}
	for _, m := range r.set {
		for _, p := range m {
			p.Epoch = r.epoch
			out.Items = append(out.Items, p)
		}
	}
	return out
}
