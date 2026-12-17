package app

import (
	"log"
	"sync"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// A headless host has no Shell to save transcripts. Fold events here even
// when the last controller disconnected and release views on runtime exit.
type hostHistory struct {
	mu    sync.Mutex
	views map[[2]string]*hostView
	stop  func() // ends the host process
}
type hostView struct {
	session *events.Session
	runtime string
}

type HostTranscript struct {
	mesh.TranscriptResponse
	Running bool `json:"running,omitempty"`
}

// EnableHostHistory is for a host without a window; stop ends its process, for
// `alcove --host stop`. Call it before ServeWindows.
func (a *App) EnableHostHistory(stop func()) {
	h := &hostHistory{views: make(map[[2]string]*hostView), stop: stop}
	a.hostHistory = h
	a.OnEvent = func(id string, e alrt.Event) {
		ws := a.RuntimeWorkspace(id)
		if ws != "" {
			a.recordHostEvent(ws, id, e)
		}
	}
	a.OnRuntimeExit = func(_ alrt.Key, id string, _ error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		for k, v := range h.views {
			if v.runtime == id {
				v.session.Interrupt("运行时已退出")
				v.session.Exited()
				a.saveHostView(k, v)
				delete(h.views, k)
			}
		}
	}
}
func (a *App) saveHostView(k [2]string, v *hostView) {
	if _, ok := a.Tasks.Get(k[0], k[1]); !ok {
		return
	}
	if err := a.Tasks.SaveTranscript(k[0], k[1], v.session.Snapshot()); err != nil {
		log.Printf("保存宿主会话失败: %v", err)
	}
}
func (a *App) recordHostEvent(ws, id string, e alrt.Event) {
	h := a.hostHistory
	h.mu.Lock()
	defer h.mu.Unlock()
	sid := events.SessionOf(e.Params)
	if !exportable(sid) {
		for _, v := range h.views {
			if v.runtime == id {
				v.session.Apply(e.Method, e.Params)
			}
		}
		return
	}
	key := [2]string{ws, sid}
	v := h.views[key]
	if v == nil || v.runtime != id {
		if e.Method == "session.live" {
			return
		}
		task, ok := a.Tasks.Get(ws, sid)
		if !ok || task.IsTerminal() {
			return
		}
		v = &hostView{session: events.NewSession(sid), runtime: id}
		var old events.Snapshot
		if a.Tasks.LoadTranscript(ws, sid, &old) == nil {
			v.session.Restore(old)
		}
		switch task.RuntimeKind() {
		case "codex", "codex-native", "claude-code", "claude-code-native", "pi":
			v.session.BindProcess(id)
			v.session.CodexStepOffset = task.RuntimeKind() == "codex" || task.RuntimeKind() == "codex-native"
		}
		h.views[key] = v
	}
	running := v.session.Running()
	v.session.Apply(e.Method, e.Params)
	if running && !v.session.Running() {
		a.saveHostView(key, v)
	}
}
func (h *hostHistory) transcript(ws, id string) (HostTranscript, bool) {
	if h == nil {
		return HostTranscript{}, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	v := h.views[[2]string{ws, id}]
	if v == nil {
		return HostTranscript{}, false
	}
	return HostTranscript{TranscriptResponse: mesh.TranscriptResponse{Snapshot: v.session.Snapshot(), Found: true}, Running: v.session.Running()}, true
}
