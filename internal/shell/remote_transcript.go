package shell

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// remoteMirror joins the conversation read from the shown device with the
// events it pushes. The host numbers them (EventPush.N), and its answer
// says the last one it has in: those that came while it was on its way are
// folded again after it, the ones it has are not.
type remoteMirror struct {
	loading bool
	pending []mesh.RemoteNotification // event and runtime exit, while loading
	through uint64
	// behind is set on a task of an older host, read in the middle of a
	// turn: its transcript had the turns before only, and is read again when
	// this one ends.
	behind bool
	tries  int
}

// take reports whether a notification numbered n still goes into the view,
// and keeps it when a transcript is on its way.
func (m *remoteMirror) take(n uint64, note mesh.RemoteNotification) bool {
	if n != 0 && n <= m.through {
		return false
	}
	if m.loading {
		m.pending = append(m.pending, note)
	}
	return true
}

func (tk *taskView) foldAgain(n mesh.RemoteNotification) {
	switch n.Method {
	case mesh.NotifyEvent:
		var p mesh.EventPush
		if json.Unmarshal(n.Params, &p) == nil && (p.N == 0 || p.N > tk.mirror.through) {
			tk.applyRuntimeEvent(p.RuntimeID, p.Event)
		}
	case mesh.NotifyRuntimeExit:
		var p mesh.RuntimeExitPush
		if json.Unmarshal(n.Params, &p) == nil && (p.N == 0 || p.N > tk.mirror.through) && (tk.runtimeID == "" || tk.runtimeID == p.RuntimeID) {
			tk.runtimeExited(p.Error)
		}
	}
}

func (s *Shell) restoreRemoteTranscript(v *wsView, tk *taskView, key string, resp mesh.TranscriptResponse) {
	pending := tk.mirror.pending
	tk.mirror.loading, tk.mirror.pending = false, nil
	if resp.Status != "" {
		s.joinTranscript(tk, resp, pending)
	} else {
		s.joinSavedTranscript(v, tk, resp)
	}
	if !resp.Found {
		delete(s.remote.transcriptSeen, key)
	}
	if s.canControlDesktop() && !tk.session.Running() && !tk.starting {
		if next := tk.nextQueuedOnIdle(); next != "" {
			s.remoteSend(v, tk, next, "", true)
		}
	}
}

// joinTranscript shows the conversation as the host has it, whatever this
// window missed or made of it, and goes on with what came after.
func (s *Shell) joinTranscript(tk *taskView, resp mesh.TranscriptResponse, pending []mesh.RemoteNotification) {
	tk.mirror.through, tk.mirror.behind = resp.Through, false
	if !resp.Found {
		return // it has nothing: what the events told stays
	}
	before := len(tk.session.Entries)
	if resp.Status == "running" || resp.Snapshot.Live != nil {
		tk.session.RestoreLive(resp.Snapshot)
	} else {
		tk.session.Restore(resp.Snapshot)
	}
	tk.session.Status = resp.Status
	if resp.RuntimeID != "" {
		tk.runtimeID = resp.RuntimeID
	}
	for _, n := range pending {
		tk.foldAgain(n)
	}
	tk.clearSteeredEntries(before)
}

// joinSavedTranscript takes the saved transcript an older host answers
// with, or a terminal session's conversation. Either can be older than what
// the events already told, which then stays.
func (s *Shell) joinSavedTranscript(v *wsView, tk *taskView, resp mesh.TranscriptResponse) {
	m, running, terminal := &tk.mirror, tk.session.Running(), tk.meta.Terminal != nil
	have, got := tk.session.Snapshot(), resp.Snapshot
	caught := got.Seq > have.Seq ||
		got.Seq == have.Seq && (terminal || m.behind && !running) ||
		!running && got.SeqSource != have.SeqSource
	if resp.Found && (len(tk.session.Entries) == 0 || caught) {
		if running {
			tk.session.RestoreLive(got)
			tk.session.Status = "running"
		} else {
			tk.session.Restore(got)
		}
	}
	switch {
	case terminal:
	case running:
		m.behind, m.tries = true, 0
	case m.behind && resp.Found && caught:
		m.behind = false
	case m.behind && m.tries < 5:
		s.readBehind(v.ws.ID, tk)
	}
}

// transcriptFailed reads a transcript again that the device did not answer
// with: what the window missed of it would stay missing.
func (s *Shell) transcriptFailed(wsID string, tk *taskView) {
	m := &tk.mirror
	m.loading, m.pending, m.behind = false, nil, true
	if m.tries < 5 {
		s.readBehind(wsID, tk)
	}
}

// readBehind reads a task's transcript again in a moment: an older host
// saves it only after it sends the end of the turn.
func (s *Shell) readBehind(wsID string, tk *taskView) {
	rc := s.remote.activeClient
	tk.mirror.tries++
	time.AfterFunc(700*time.Millisecond, func() {
		s.post(func() {
			if rc == nil || s.remote.activeClient != rc || !tk.mirror.behind || tk.mirror.loading {
				return
			}
			if v := s.views[wsID]; v != nil && v.tasks[tk.meta.ID] == tk {
				delete(s.remote.transcriptSeen, wsID+"\x00"+tk.meta.ID)
				s.fetchRemoteTranscript(wsID, tk.meta.ID)
			}
		})
	})
}

// desktopGone is the end of the connection the window shows a device
// through: reported by the mesh, or seen by watchDesktop.
func (s *Shell) desktopGone(rc *mesh.RemoteClient) {
	if s.remote.activeClient != rc {
		return
	}
	s.remote.activeClient = nil
	closeHostScreens(s.views)
	s.remote.goneNotice = fmt.Sprintf(tx("与远程设备「%s」的连接已断开，正在自动重连…"), s.remote.activeName)
	s.notice = s.remote.goneNotice
	// An ssh/WSL host reconnects through its own link, forwards included.
	if rc.Done() != nil && !linkedTransport(s.remote.activeTransport) {
		s.retryDesktop()
	}
}

// watchDesktop waits for the end of rc itself. The mesh reports none when
// another connection to the device took its place (the device was paired
// again): the window would go on with a closed one.
func (s *Shell) watchDesktop(rc *mesh.RemoteClient) {
	done := rc.Done()
	if done == nil {
		return
	}
	go func() {
		<-done
		s.post(func() {
			was := s.remote.activeClient == rc
			s.desktopGone(rc)
			if was && s.showsHost() && !s.quitting.Load() {
				// The host is attached to again by reattachHost, unless it is
				// still connected, through the other one.
				s.switchToDeviceLocked(s.remote.activeID, true)
			}
		})
	}()
}
