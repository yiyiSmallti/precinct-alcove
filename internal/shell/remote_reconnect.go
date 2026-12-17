package shell

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// One dial at a time. A device switch invalidates every earlier result.
func (s *Shell) retryDesktop() {
	r := &s.remote
	if r.activeID == "" || s.showsHost() || r.activeClient != nil || r.reconnecting || s.App == nil || s.App.Mesh == nil || s.quitting.Load() {
		return
	}
	r.reconnecting = true
	id := r.activeID
	delay := time.Second << min(r.retry, 5)
	r.retry++
	time.AfterFunc(delay+rand.N(delay/5), func() {
		s.post(func() {
			r.reconnecting = false
			if s.quitting.Load() || r.activeID != id || r.activeClient != nil {
				return
			}
			if r.switching {
				s.retryDesktop()
				return
			}
			s.switchToDeviceLocked(id)
		})
	})
}

// Remove tasks that belonged to the last authoritative index, without
// removing views created by a live event whose metadata is still being saved.
func (s *Shell) pruneDesktop(snap *mesh.Snapshot) {
	if snap.Tasks == nil {
		return
	}
	for ws, list := range s.index {
		v := s.views[ws]
		if v == nil {
			continue
		}
		current := make(map[string]bool, len(snap.Tasks[ws]))
		for _, meta := range snap.Tasks[ws] {
			current[meta.ID] = true
		}
		for _, meta := range list {
			if current[meta.ID] {
				continue
			}
			if tk := v.tasks[meta.ID]; tk != nil && !tk.starting {
				delete(v.tasks, meta.ID)
				if v.current == meta.ID {
					v.current = ""
				}
				if len(tk.queued) > 0 {
					s.notice = "远端任务已删除，未补发排队消息"
				}
			}
		}
	}
}

// Existing tasks can accumulate queued input while the mirror is offline.
// Refresh any previously opened transcript before dispatching the next
// prompt, including when the end of a running turn was missed.
func (s *Shell) resumeDesktop(snap *mesh.Snapshot, seen map[string]bool) {
	running := map[string]bool{}
	for _, p := range snap.RunningRuntimes {
		for _, id := range p.Running {
			running[id] = true
		}
	}
	for _, p := range snap.TerminalSessions {
		running[p.SessionID] = p.Status == "running" || p.Status == "waiting"
	}
	for ws, v := range s.views {
		if pending, ok := s.remote.offlineDraft[v]; ok {
			delete(s.remote.offlineDraft, v)
			if s.canControlDesktop() && v.draft == pending.text && v.draftBot == "" && v.draftRuntime == pending.kind && s.taskPermission(v, nil) == pending.permission {
				s.remoteSend(v, nil, pending.text, "", false)
			}
		}
		for id, tk := range v.tasks {
			if running[id] {
				tk.session.Status = "running"
			} else {
				tk.session.Status = "idle"
			}
			if v.current == id || seen[ws+"\x00"+id] || len(tk.queued) > 0 || tk.pendingImmediate != "" {
				s.fetchRemoteTranscript(ws, id)
			}
		}
	}
}

func (s *Shell) callDesktopPrompt(ctx context.Context, rc *mesh.RemoteClient, epoch string, req mesh.TaskSendRequest, out *mesh.TaskSendResponse) error {
	if epoch == "" {
		return rc.Call(ctx, mesh.MethodTaskSend, req, out)
	}
	packet := mesh.DesktopSend{Epoch: epoch, ID: newID(), Prompt: req}
	for {
		err := rc.Call(ctx, mesh.MethodDesktopSend, packet, out)
		if err == nil {
			return nil
		}
		// RPC errors from an intact connection are final. A transport failure
		// can race Done by the time it takes Serve to leave the read loop.
		select {
		case <-rc.Done():
		case <-time.After(150 * time.Millisecond):
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(200 * time.Millisecond):
			}
			s.mu.Lock()
			next := s.remote.activeClient
			same := !s.quitting.Load() && s.remote.activeID == rc.DeviceID && s.remote.activeSnap != nil && s.remote.activeSnap.DesktopEpoch == epoch && s.remote.activeRole == mesh.RoleFull
			s.mu.Unlock()
			if !same {
				return errors.New("远端状态变化，请检查消息是否已送达")
			}
			if next != rc && clientAlive(next) {
				rc = next
				break
			}
		}
	}
}

func (s *Shell) restoreRemoteTranscript(v *wsView, tk *taskView, key string, resp mesh.TranscriptResponse) {
	current := tk.session.Snapshot()
	if resp.Found && (len(tk.session.Entries) == 0 || resp.Snapshot.Seq > current.Seq || !tk.session.Running() && resp.Snapshot.SeqSource != current.SeqSource) {
		if tk.session.Running() {
			tk.session.RestoreLive(resp.Snapshot)
			tk.session.Status = "running"
		} else {
			tk.session.Restore(resp.Snapshot)
		}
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

type offlinePrompt struct{ text, kind, permission string }

func (s *Shell) queueOffline(v *wsView, t *taskView, text, mode string, restore bool) {
	if t == nil {
		if s.remote.offlineDraft == nil {
			s.remote.offlineDraft = map[*wsView]offlinePrompt{}
		}
		setDraft(&v.draft, text)
		s.remote.offlineDraft[v] = offlinePrompt{text, v.draftRuntime, s.taskPermission(v, nil)}
		s.notice = "重新连接后发送，编辑草稿可取消补发"
	} else {
		if mode == "steer" {
			t.dropSteering(text)
		}
		t.err = ""
		if restore {
			t.prependQueued(text)
		} else {
			t.queued = append(t.queued, queuedMsg{id: newID()[:8], text: text})
		}
		s.notice = "已排队，重新连接后自动发送"
	}
	s.retryDesktop()
}
