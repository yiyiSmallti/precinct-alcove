package shell

import (
	"io"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/termdaemon"
)

type terminalConn interface {
	io.ReadWriteCloser
	Exited() <-chan struct{}
	ExitCode() int
}

type daemonState struct {
	manager       *termdaemon.Manager
	initial       map[string]termdaemon.Info
	status        termdaemon.Status
	err           string
	confirm       string
	busy, ticking bool
	notes         map[string]string // by task: see BackgroundNote
}

// BackgroundNote is App.OnBackgroundNote.
func (s *Shell) BackgroundNote(ws string, ids []string, note string) {
	s.post(func() {
		if s.daemon.notes == nil {
			s.daemon.notes = map[string]string{}
		}
		for _, id := range ids {
			if note == "" {
				delete(s.daemon.notes, ws+"/"+id)
			} else {
				s.daemon.notes[ws+"/"+id] = note
			}
		}
	})
}

// backgroundNote shows it above the task's composer until the task runs
// here again.
func (s *Shell) backgroundNote(c *ui.Context, v *wsView, tk *taskView) {
	note := s.daemon.notes[v.ws.ID+"/"+tk.meta.ID]
	if note == "" || tk.session.Running() || s.isRemote() {
		return
	}
	ui.Text(c, note).FontSize(12).TextColor(c.Theme().TextMuted).Selectable()
}

// EnableTerminalDaemon is called before Load for the ordinary desktop.
// An explicit --host already owns the terminals in its own process.
func (s *Shell) EnableTerminalDaemon(data string) {
	m := &termdaemon.Manager{Data: data, Version: s.Version}
	s.daemon = daemonState{manager: m}
}

// A window going away must neither close the session ledger nor return
// the task's agent session to a second executor.
func (s *Shell) detachTerminal(v *wsView, t *taskView) {
	ts := t.term
	ts.gen++
	ts.run = 0
	ts.link.Detach()
	ts.term.Close()
	if ts.ptyID != "" {
		s.portReleaseTerminal(v.ws.ID, t.meta.ID, ts.ptyID)
		ts.ptyID = ""
	}
	ts.term, ts.marks = nil, nil
	t.termTools = terminalTools{}
	if ts.hooks != nil {
		ts.hooks.Close()
		ts.hooks = nil
	}
	if ts.stop != nil {
		close(ts.stop)
		ts.stop = nil
	}
	s.saveTask(v, t)
	s.saveTerminalConversation(t)
	s.saveTerminalManifest(v, t)
}

func (s *Shell) DetachTerminals() { s.finishTerminals(true) }

// StopTerminalDaemon also ends detached PTYs that were not visible in
// this window, for example when the owning workspace was hidden.
func (s *Shell) StopTerminalDaemon() error {
	if s.daemon.manager == nil {
		return nil
	}
	return s.daemon.manager.Stop()
}

func (s *Shell) daemonSettings(c *ui.Context, pal *palette) {
	d := &s.daemon
	if d.manager == nil || s.isRemote() {
		return
	}
	if !d.ticking {
		d.ticking = true
		if !d.busy {
			s.daemonAction("")
		}
		time.AfterFunc(5*time.Second, func() { s.post(func() { d.ticking = false }) })
	}
	running := d.status.PID != 0
	summary := tx("未运行 · 打开终端时自动启动")
	n := 0
	for _, info := range d.status.Sessions {
		if !info.Exited {
			n++
		}
	}
	if running {
		summary = txn("%d 个终端 · 进程 %d · 版本 %s", n, d.status.PID, d.status.Version)
	}
	if d.err != "" {
		summary = tx("无法操作终端守护进程")
	}
	s.collapsibleGroup(c, pal, "agents:terminal-daemon", tx("终端守护进程"), summary, false, func() {
		ui.Column(c).Padding(12, 16).Gap(8).Children(func() {
			ui.Text(c, summary).FontSize(13).FontWeight(600)
			ui.Text(c, tx("退出后可让终端和其中的任务继续运行，下次打开会自动接回。")).FontSize(13).TextColor(c.Theme().TextMuted)
			if d.err != "" {
				ui.Text(c, d.err).FontSize(12).TextColor(c.Theme().Danger).Selectable()
			}
			ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
				if d.confirm != "" {
					ui.Text(c, tx("将结束全部后台终端及其中的任务。")).FontSize(13).TextColor(c.Theme().Danger)
					if smallButton(c, btnDanger, tx(map[string]string{"重启": "确认重启", "结束": "确认结束"}[d.confirm])).Disabled(d.busy).Clicked() {
						s.daemonAction(d.confirm)
						d.confirm = ""
					}
					if smallButton(c, btnGhost, tx("取消")).Clicked() {
						d.confirm = ""
					}
				} else if running {
					for _, label := range []string{"重启", "结束"} {
						if smallButton(c, btnSecondary, tx(label)).Disabled(d.busy).Clicked() {
							d.confirm = label
						}
					}
				} else if smallButton(c, btnSecondary, tx("启动")).Disabled(d.busy).Clicked() {
					s.daemonAction("启动")
				}
			})
		})
	})
}

func (s *Shell) daemonAction(action string) {
	d := &s.daemon
	if d.busy {
		return
	}
	d.busy = true
	go func() {
		var err error
		var status termdaemon.Status
		if action == "重启" || action == "结束" {
			err = s.StopTerminalDaemon()
		}
		if err == nil && (action == "重启" || action == "启动") {
			status, err = d.manager.Ensure()
		} else if err == nil {
			status, err = d.manager.Status()
		}
		s.post(func() {
			d.busy = false
			d.err = ""
			if err != nil {
				d.err = describe(err)
				return
			}
			if d.status.PID != status.PID {
				d.confirm = ""
			}
			d.status = status
		})
	}()
}

// A turn that has not reached its owner, one of a local-only runtime and an
// agent connected over ACP must keep their window process alive.
func (s *Shell) WindowBoundTasks() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	s.withLocalState(func() {
		for _, v := range s.views {
			for _, tk := range v.tasks {
				if tk.term != nil && tk.term.acp != nil {
					n++ // an ACP agent is this process's child
					continue
				}
				if tk.term != nil || (!tk.starting && !tk.session.Running()) {
					continue
				}
				p := s.App.Runtimes.ByID(tk.runtimeID)
				if tk.starting || p == nil || p.NeedsWindow() {
					n++
				}
			}
		}
	})
	return n
}
