package shell

import (
	"fmt"
	"io"
	"maps"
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
}

// EnableTerminalDaemon is called before Load for the ordinary desktop.
// An explicit --host already owns the terminals in its own process.
func (s *Shell) EnableTerminalDaemon(data string) {
	m := &termdaemon.Manager{Data: data, Version: s.Version}
	st, err := m.Status()
	s.daemon = daemonState{manager: m, initial: maps.Clone(st.Sessions), status: st}
	if err != nil {
		s.daemon.err = describe(err)
	}
}

// Restore all running sessions, even in projects the user hasn't opened
// this time. Otherwise quitting or removing a project would miss them.
func (s *Shell) restoreTerminals() {
	if s.daemon.manager == nil {
		return
	}
	s.post(func() {
		for _, info := range s.daemon.initial {
			s.view(info.Workspace)
		}
	})
}

func (s *Shell) daemonHolds(ws, id string) bool {
	info, ok := s.daemon.initial[id]
	return ok && info.Workspace == ws && !info.Exited
}

func (s *Shell) reattachTerminal(v *wsView, t *taskView) bool {
	info, ok := s.daemon.initial[t.meta.ID]
	if !ok || info.Workspace != v.ws.ID || info.Program != t.meta.Terminal.Program {
		return false
	}
	delete(s.daemon.initial, t.meta.ID)
	if info.Exited {
		if !t.meta.Terminal.Exited {
			t.meta.Terminal.ExitCode = info.Code
			t.meta.Terminal.EndedAt = info.Ended
		}
		return false
	}
	ts := t.term
	ts.gen++
	ts.rejoining = true
	t.meta.Terminal.Exited = false
	s.startProgram(v, t, ts.gen, true, "")
	ts.rejoining = false
	return true
}

// A window going away must neither close the session ledger nor return
// the task's agent session to a second executor.
func (s *Shell) detachTerminal(v *wsView, t *taskView) {
	ts := t.term
	ts.gen++
	ts.run = 0
	ts.link.Detach()
	ts.term.Close()
	ts.term = nil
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
	summary := "未运行 · 打开终端时自动启动"
	n := 0
	for _, info := range d.status.Sessions {
		if !info.Exited {
			n++
		}
	}
	if running {
		summary = fmt.Sprintf("%d 个终端 · 进程 %d · 版本 %s", n, d.status.PID, d.status.Version)
	}
	if d.err != "" {
		summary = "无法操作终端守护进程"
	}
	s.collapsibleGroup(c, pal, "agents:terminal-daemon", "终端守护进程", summary, false, func() {
		ui.Column(c).Padding(12, 16).Gap(8).Children(func() {
			ui.Text(c, summary).FontSize(13).FontWeight(600)
			ui.Text(c, "退出后可让终端和其中的任务继续运行，下次打开会自动接回。").FontSize(13).TextColor(c.Theme().TextMuted)
			if d.err != "" {
				ui.Text(c, d.err).FontSize(12).TextColor(c.Theme().Danger).Selectable()
			}
			ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
				if d.confirm != "" {
					ui.Text(c, "将结束全部后台终端及其中的任务。").FontSize(13).TextColor(c.Theme().Danger)
					if smallButton(c, btnDanger, "确认"+d.confirm).Disabled(d.busy).Clicked() {
						s.daemonAction(d.confirm)
						d.confirm = ""
					}
					if smallButton(c, btnGhost, "取消").Clicked() {
						d.confirm = ""
					}
				} else if running {
					for _, label := range []string{"重启", "结束"} {
						if smallButton(c, btnSecondary, label).Disabled(d.busy).Clicked() {
							d.confirm = label
						}
					}
				} else if smallButton(c, btnSecondary, "启动").Disabled(d.busy).Clicked() {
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
