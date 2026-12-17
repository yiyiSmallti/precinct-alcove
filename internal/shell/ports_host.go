package shell

import (
	"context"
	"fmt"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// portHostState is what the port panel knows of the resident host's
// terminals, when this window shows one (ADR 0017 第 2 期): the host has the
// terminals, the window scans the computer both run on.
type portHostState struct {
	epoch string
	hostP int                 // the host's own process
	pids  map[string]int      // task key → its program's process
	bound map[string]struct{} // terminals the URL watcher has from the host
	seen  int64               // the newest address taken
}

// portsAway reports whether the window shows a computer other than this one.
// Ports are scanned and processes ended here, so another computer's
// workspaces must not be matched against them, even with the same folders.
// The caller holds s.mu.
func (s *Shell) portsAway() bool {
	if s.hostID != "" {
		return !s.showsHost() // the window's own Alcove has no workspaces to show
	}
	return s.isRemote()
}

// portSyncHost reads the resident host's terminals: their processes, and the
// addresses printed since the last time. It does nothing without a host, and
// keeps what it knows when the host does not answer.
func (s *Shell) portSyncHost(ctx context.Context) {
	s.mu.Lock()
	var rc *mesh.RemoteClient
	if s.showsHost() {
		rc = s.remote.activeClient
	}
	s.mu.Unlock()
	if !clientAlive(rc) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var got mesh.TerminalPorts
	if rc.Call(ctx, mesh.MethodTerminalPorts, nil, &got) != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.remote.activeClient == rc {
		s.portApplyHostLocked(got)
	}
}

func (s *Shell) portApplyHostLocked(got mesh.TerminalPorts) {
	s.portEnsureWatcherLocked()
	h, w := &s.ports.host, s.ports.watcher
	if got.Epoch != h.epoch {
		h.epoch, h.seen = got.Epoch, 0
	}
	pids, bound, seen := map[string]int{}, map[string]struct{}{}, h.seen
	for _, t := range got.Terminals {
		if t.PID > 0 {
			pids[portTaskKey(t.WorkspaceID, t.SessionID)] = t.PID
		}
		id := fmt.Sprintf("host:%s:%s:%d", got.Epoch, t.SessionID, t.Run)
		bound[id] = struct{}{}
		w.BindPTY(id, t.WorkspaceID)
		for _, u := range t.URLs {
			if u.Seq > h.seen {
				w.Ingest(id, u.URL+"\n")
				seen = max(seen, u.Seq)
			}
		}
	}
	for id := range h.bound {
		if _, runs := bound[id]; !runs {
			w.UnbindPTY(id)
		}
	}
	h.hostP, h.pids, h.bound, h.seen = got.HostPID, pids, bound, seen
}

// portTerminalPIDs are the processes of a task's terminal, this window's or
// the resident host's. The caller holds s.mu.
func (s *Shell) portTerminalPIDs(key string) []int {
	pids := append([]int(nil), s.ports.terminalPID[key]...)
	if pid := s.ports.host.pids[key]; pid > 0 {
		pids = append(pids, pid)
	}
	return pids
}
