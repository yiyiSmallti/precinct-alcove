package shell

import (
	"errors"
	"maps"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/termdaemon"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// Until the first successful inventory, every recorded owner is possible.
// In particular neither the order of tasks in the index nor a failed
// handshake may cause us to give an agent session back to a runtime.
func (s *Shell) daemonHolds(ws, id string) bool {
	d := &s.daemon
	if d.manager == nil {
		return false
	}
	if d.initial == nil {
		return true
	}
	info, ok := d.initial[id]
	return ok && info.Workspace == ws && !info.Exited
}

func (s *Shell) restoreTerminals() {
	d := &s.daemon
	if d.manager == nil {
		return
	}
	s.post(func() {
		s.withLocalState(func() {
			for ws, list := range s.index {
				for _, t := range list {
					if t.Terminal != nil && !t.Terminal.Exited || t.HeldBy != "" {
						s.view(ws)
						break
					}
				}
			}
		})
	})
	go s.inventoryTerminals()
}

func (s *Shell) inventoryTerminals() {
	d := &s.daemon
	if s.quitting.Load() {
		return
	}
	st, err := d.manager.Status()
	s.post(func() {
		if s.quitting.Load() {
			return
		}
		s.withLocalState(func() {
			if err != nil {
				d.err = describe(err)
				for _, v := range s.views {
					for _, tk := range v.tasks {
						if tk.term != nil && tk.term.rejoining {
							tk.term.err = tx("无法连接终端守护进程，正在重试：") + d.err
						}
					}
				}
				time.AfterFunc(2*time.Second, s.inventoryTerminals)
				return
			}
			d.err, d.status = "", st
			d.initial = maps.Clone(st.Sessions)
			if d.initial == nil {
				d.initial = make(map[string]termdaemon.Info)
			}
			for _, v := range s.views {
				for _, tk := range v.tasks {
					if tk.term != nil && tk.term.rejoining {
						s.resolveTerminal(v, tk, d.initial[tk.meta.ID])
					} else if tk.isTerminal() && tk.meta.Terminal.Exited && tk.term != nil && !tk.term.launching && s.daemonHolds(v.ws.ID, tk.meta.ID) {
						s.reattachTerminal(v, tk)
					}
					if id := tk.meta.HeldBy; id != "" && !s.daemonHolds(v.ws.ID, id) {
						s.dropStaleHold(v, tk)
					}
				}
			}
			for _, info := range d.initial {
				if !info.Exited {
					s.view(info.Workspace)
				}
			}
		})
	})
}

func (s *Shell) reattachTerminal(v *wsView, tk *taskView) bool {
	d := &s.daemon
	if d.manager == nil || tk.isACP() { // ACP agents run in the window's process
		return false
	}
	info := d.initial[tk.meta.ID]
	if tk.meta.Terminal.Exited && !s.daemonHolds(v.ws.ID, tk.meta.ID) {
		return false
	}
	if tk.meta.Terminal.Exited && d.initial == nil {
		s.reloadTranscript(v, tk)
		return true
	}
	ts := tk.term
	ts.gen++
	ts.rejoining, ts.launching = true, true
	if d.initial != nil {
		s.resolveTerminal(v, tk, info)
	}
	return true
}

func (s *Shell) resolveTerminal(v *wsView, tk *taskView, info termdaemon.Info) {
	ts, meta := tk.term, tk.meta.Terminal
	if info.Workspace != "" && (info.Workspace != v.ws.ID || info.Program != meta.Program) {
		ts.err = tx("后台终端与任务不匹配，请在设置中检查守护进程")
		return
	}
	if info.Workspace == "" || info.Exited {
		s.finishBackgroundTerminal(v, tk, info)
		return
	}
	meta.Exited = false
	s.openMirror(v, tk)
}

// All handshakes and opens run off the UI thread. If open fails, only a
// new inventory can tell a lost connection from a real exit.
func (s *Shell) openMirror(v *wsView, tk *taskView) {
	ts, m := tk.term, s.daemon.manager
	ws, id, gen := v.ws.ID, tk.meta.ID, ts.gen
	l := termsess.Launch{ID: id, Program: tk.meta.Terminal.Program}
	go func() {
		if s.quitting.Load() {
			return
		}
		link, err := m.Open(ws, l, true)
		var st termdaemon.Status
		var probe error
		if err != nil {
			st, probe = m.Status()
		}
		s.now(func() {
			s.withLocalState(func() {
				if s.quitting.Load() || s.views[ws] != v || v.tasks[id] != tk || ts.gen != gen || !ts.rejoining {
					if link != nil {
						link.Detach()
					}
					return
				}
				if err == nil {
					ts.link, ts.err = link, ""
					s.startProgram(v, tk, gen, true, "")
					if ts.term != nil {
						ts.rejoining = false
						return
					}
					link.Detach()
					ts.link = nil
					err = errors.New(ts.err)
				} else if probe == nil {
					info, ok := st.Sessions[id]
					if !ok || info.Exited {
						reason := ts.err
						s.finishBackgroundTerminal(v, tk, info)
						if !ok {
							ts.err = reason
						}
						return
					}
				}
				ts.launching = true
				ts.err = tx("接回终端失败，正在重试：") + describe(err)
				time.AfterFunc(2*time.Second, func() {
					s.post(func() {
						s.withLocalState(func() {
							if !s.quitting.Load() && ts.gen == gen && ts.rejoining && s.views[ws] == v && v.tasks[id] == tk {
								s.openMirror(v, tk)
							}
						})
					})
				})
			})
		})
	}()
}

// The program ended while no window was watching. Drain the same transcript
// follower (including its last unterminated line) before ending the ledger.
func (s *Shell) finishBackgroundTerminal(v *wsView, tk *taskView, info termdaemon.Info) {
	ts, meta := tk.term, tk.meta.Terminal
	delete(s.daemon.initial, tk.meta.ID)
	ts.launching, ts.rejoining, ts.err = false, false, ""
	meta.Exited, meta.ExitCode, meta.EndedAt = true, info.Code, info.Ended
	if meta.EndedAt.IsZero() {
		meta.EndedAt = tk.meta.UpdatedAt
	}
	tk.session.Status = "idle"
	ts.started, ts.run = info.Started, ts.gen
	s.restoreOrigin(v, tk, info)
	s.saveTask(v, tk)
	s.saveTerminalManifest(v, tk)
	s.releaseHold(v, tk)
	if termsess.Rich(meta.Program) {
		stop := make(chan struct{})
		close(stop)
		s.startFollower(v, tk, ts.gen, stop)
	} else {
		s.exportTerminalEnd(v, tk)
	}
}

func (s *Shell) restoreOrigin(v *wsView, tk *taskView, info termdaemon.Info) {
	ts := tk.term
	ts.ledgerFrom, ts.ledgerUntil, ts.ledgerReady = 0, 0, true
	if origin := info.Origin; origin != nil {
		ts.base = origin.Base
		if origin.Transcript == transcriptPath(tk, ts.dir) && origin.Until > 0 {
			ts.ledgerUntil, ts.ledgerReady = origin.Until, false
		}
	} else if s.exportsTerminal(v, tk) {
		// Older owners did not retain the launch boundary. Use committed
		// marks for this view only, never the size of the growing file.
		if r, ok := s.App.Export.Lookup(v.ws.ID, "", tk.meta.Terminal.RepoSession); ok {
			ts.ledgerFrom = len(r.Hashes)
			if r.Task != tk.meta.ID {
				ts.ledgerFrom = len(r.Views[tk.meta.ID].Hashes)
			}
		}
	}
}

func (s *Shell) startFollower(v *wsView, tk *taskView, gen int, stop chan struct{}) {
	s.followers.Add(1)
	done := make(chan struct{})
	tk.term.followDone = done
	go func() {
		defer s.followers.Done()
		defer close(done)
		s.followTranscript(v, tk, gen, stop)
	}()
}
