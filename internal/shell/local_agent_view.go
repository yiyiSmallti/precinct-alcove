package shell

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

type localAgentSession struct {
	v       *wsView
	tk      *taskView
	running bool
	mark    mark
	word    string
}

// localAgentView is the page of a detected local CLI agent (SourceLocalAgent):
// instead of an Index-backed LLM chat, it lets the user choose a directory and
// launches the real CLI process in the background, rendering it directly in
// Alcove's GUI.
func (s *Shell) localAgentView(c *ui.Context, pal *palette, ct app.Contact) {
	t := c.Theme()
	remoteBlocked := !s.canControlDesktop()
	disabled := false
	if !s.isRemote() && s.agents.report != nil {
		if st, ok := s.agents.report.Find(ct.ID); ok {
			disabled = st.Pref.Disabled
		}
	}
	pageHeader(c, pal, head{mark: func() { s.botFace(c, ct, headFace) }, title: ct.Name, status: func() {
		if remoteBlocked {
			status(c, pal, markRest, tx("无法启动"))
		} else {
			status(c, pal, markDone, tx("本机 CLI"))
		}
	}})

	var dirs []workspace.Workspace
	for _, w := range s.workspaces {
		if w.ID == s.scratchID {
			continue
		}
		dirs = append(dirs, w)
	}
	sessions := s.localAgentSessions(ct.ID)

	ui.Scroll(c).Grow(1).Children(func() {
		ui.Column(c).Padding(28, 32, 36).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Width(colW).MaxWidthPercent(100).Gap(20).Children(func() {
				// Header
				ui.Column(c).Key("local-agent-intro").Padding(12, 0, 4).Gap(8).Children(func() {
					s.botFace(c, ct, 44)
					openingTitle(c, ct.Name)
					if ct.Signature != "" {
						openingBody(c, ct.Signature)
					}
					ui.Text(c, fmt.Sprintf(tx("选择工作目录，后台启动本机 %s CLI 并直接渲染到 Alcove 页面中。"), ct.ID)).
						FontSize(13).TextColor(pal.subtle).LineHeight(1.5)
				})

				if remoteBlocked {
					errorNote(c, tx("打开终端需要完全控制权限和有效连接"))
				} else if disabled {
					errorNote(c, tx("此 Agent 已停用，可在「设置 › Agent › 启动设置」重新启用。"))
				} else if s.bots.localErr != "" {
					errorNote(c, s.bots.localErr)
				}

				// Directory picker section
				ui.Column(c).Key("local-agent-dirs").Gap(8).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Text(c, tx("选择目录启动")).FontSize(13).FontWeight(600).Grow(1)
						if s.PickFolder != nil && (!s.isRemote() || s.showsHost()) {
							label := tx("选择文件夹…")
							if s.bots.localLaunching {
								label = tx("启动中…")
							}
							b := button(c, btnPrimary, label).Disabled(disabled || remoteBlocked || s.bots.localLaunching)
							if b.Clicked() {
								s.pickAndLaunchLocalAgent(ct.ID)
							}
						}
					})
					if len(dirs) > 0 {
						cardBox(c, pal, cardPlain).Clip().Children(func() {
							ui.Column(c).Children(func() {
								for i, w := range dirs {
									if i > 0 {
										ui.Box(c).Height(1).Background(pal.hairline)
									}
									s.localAgentDirRow(c, pal, ct.ID, w, disabled || remoteBlocked)
								}
							})
						})
					} else {
						cardBox(c, pal, cardPlain).Padding(16, 16).Children(func() {
							ui.Text(c, tx("还没有添加文件夹。点击右上角「选择文件夹…」选一个即可启动。")).
								FontSize(13).TextColor(t.TextMuted).LineHeight(1.5)
						})
					}
				})

				// Active & recent sessions of this CLI
				if len(sessions) > 0 {
					ui.Column(c).Key("local-agent-sessions").Gap(8).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(4).Children(func() {
							ui.Text(c, tx("已有会话")).FontSize(13).FontWeight(600)
							ui.Text(c, fmt.Sprint(len(sessions))).FontSize(12).FontFeatures("tnum").TextColor(t.TextMuted)
						})
						cardBox(c, pal, cardPlain).Clip().Children(func() {
							ui.Column(c).Children(func() {
								for i, sess := range sessions {
									if i > 0 {
										ui.Box(c).Height(1).Background(pal.hairline)
									}
									s.localAgentSessionRow(c, pal, sess)
								}
							})
						})
					})
				}
			})
		})
	})
}

func (s *Shell) localAgentDirRow(c *ui.Context, pal *palette, program string, w workspace.Workspace, disabled bool) {
	t := c.Theme()
	row := ui.Row(c).Key("dir:"+w.ID).Padding(12, 16).Gap(12).AlignItems(ui.Center).
		Focusable().Label(fmt.Sprintf(tx("在 %s 中启动"), s.wsName(w)))
	if !disabled && !s.bots.localLaunching {
		row.Cursor(ui.CursorPointer)
		if row.Hovered() {
			row.Background(pal.hover)
		}
	}
	row.Children(func() {
		ui.Icon(c, s.wsIcon(w)).Size(16, 16).TextColor(t.TextMuted).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, s.wsName(w)).FontSize(13.5).FontWeight(550).SingleLine().Ellipsis("…")
			ui.Text(c, shortDir(w.Dir)).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…")
		})
		ui.Text(c, tx("启动")).FontSize(12).FontWeight(550).TextColor(t.Accent).Shrink(0)
	})
	if !disabled && !s.bots.localLaunching && row.Clicked() {
		s.launchLocalAgentInWorkspace(program, w.ID)
	}
}

func (s *Shell) localAgentSessionRow(c *ui.Context, pal *palette, sess localAgentSession) {
	t := c.Theme()
	row := ui.Row(c).Key("sess:"+sess.v.ws.ID+":"+sess.tk.meta.ID).Padding(12, 16).Gap(8).AlignItems(ui.Center).
		Cursor(ui.CursorPointer).Focusable().Label(taskTitle(sess.tk))
	if row.Hovered() {
		row.Background(pal.hover)
	}
	row.Children(func() {
		stateMark(c, pal, sess.mark)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, taskTitle(sess.tk)).FontSize(13).FontWeight(500).SingleLine().Ellipsis("…")
			ui.Text(c, s.wsName(sess.v.ws)).FontSize(11.5).TextColor(pal.subtle).SingleLine().Ellipsis("…")
		})
		ui.Text(c, tx(sess.word)).FontSize(11.5).TextColor(t.TextMuted).Shrink(0)
	})
	if row.Clicked() {
		s.openTask(sess.v, sess.tk.meta.ID)
	}
}

func (s *Shell) localAgentSessions(program string) []localAgentSession {
	var out []localAgentSession
	for _, w := range s.workspaces {
		v := s.views[w.ID]
		if v == nil {
			continue
		}
		for _, tk := range v.tasks {
			if !tk.isTerminal() || tk.meta.Terminal == nil || tk.meta.Terminal.Program != program {
				continue
			}
			var m mark
			var word string
			var running bool
			if tk.term != nil {
				m, word = s.termStatus(v, tk)
				running = tk.term.alive() || tk.term.launching
			} else if tk.meta.Terminal.Exited {
				m, word = markStop, tx("已退出")
			} else {
				m, word = markRun, wordTermRun
				running = true
			}
			out = append(out, localAgentSession{v: v, tk: tk, running: running, mark: m, word: word})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].running != out[j].running {
			return out[i].running
		}
		return out[i].tk.meta.UpdatedAt.After(out[j].tk.meta.UpdatedAt)
	})
	if len(out) > 8 {
		out = out[:8]
	}
	return out
}

func (s *Shell) launchLocalAgentInWorkspace(program, wsID string) {
	if !s.canControlDesktop() {
		s.bots.localErr = tx(remoteTerminalErr)
		return
	}
	v := s.view(wsID)
	if v == nil {
		s.bots.localErr = tx("找不到该目录对应的工作区")
		return
	}
	s.bots.localErr = ""
	s.newTerminal(v, program, false, "")
}

func (s *Shell) pickAndLaunchLocalAgent(program string) {
	if s.isRemote() && !s.showsHost() {
		s.bots.localErr = tx(remoteTerminalErr)
		return
	}
	if s.PickFolder == nil {
		s.bots.localErr = tx("当前环境不支持选择文件夹")
		return
	}
	s.bots.localErr = ""
	s.bots.localLaunching = true
	showsHost := s.showsHost()
	hostID := s.hostID
	go func() {
		dir, err := s.PickFolder()
		if err != nil || strings.TrimSpace(dir) == "" {
			s.post(func() {
				s.bots.localLaunching = false
				if err != nil {
					s.bots.localErr = tx("选择目录失败：") + describe(err)
				}
			})
			return
		}
		cleanDir := filepath.Clean(dir)
		if resolved, rerr := filepath.EvalSymlinks(cleanDir); rerr == nil {
			cleanDir = filepath.Clean(resolved)
		}
		var existingWS string
		s.mu.Lock()
		for _, w := range s.workspaces {
			wDir := filepath.Clean(w.Dir)
			if resolved, rerr := filepath.EvalSymlinks(wDir); rerr == nil {
				wDir = filepath.Clean(resolved)
			}
			if wDir == cleanDir {
				existingWS = w.ID
				break
			}
		}
		s.mu.Unlock()
		if existingWS != "" {
			s.post(func() {
				s.bots.localLaunching = false
				s.launchLocalAgentInWorkspace(program, existingWS)
			})
			return
		}
		if showsHost {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			rc, err := s.App.Mesh.Connect(ctx, hostID)
			var w workspace.Workspace
			if err == nil {
				err = rc.Call(ctx, mesh.MethodWorkspaceCreate, mesh.WorkspaceCreateRequest{Name: "", Dir: cleanDir}, &w)
			}
			var started struct {
				SessionID string `json:"sessionId"`
			}
			if err == nil {
				err = rc.Call(ctx, mesh.MethodTerminalStart, mesh.TerminalStartRequest{WorkspaceID: w.ID, Program: program}, &started)
			}
			s.post(func() {
				s.bots.localLaunching = false
				if err != nil {
					s.bots.localErr = tx("启动失败：") + describe(err)
					return
				}
				s.remote.pendingFocusWS = w.ID
				s.remote.pendingFocusSession = started.SessionID
				s.refreshActiveRemote()
			})
			return
		}
		w, err := s.App.CreateWorkspace(context.Background(), "", cleanDir)
		if err != nil {
			s.post(func() {
				s.bots.localLaunching = false
				s.bots.localErr = tx("无法添加目录：") + describe(err)
			})
			return
		}
		s.reload()
		s.post(func() {
			s.bots.localLaunching = false
			s.launchLocalAgentInWorkspace(program, w.ID)
		})
	}()
}
