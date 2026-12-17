package shell

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/hostlink"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

type hostLinks struct {
	targets                 []hostlink.Target
	selected                hostlink.Target
	ports, archive, message string
	scanning                bool
	sessions                map[hostlink.Target]*linkedHost
}
type linkedHost struct {
	cancel context.CancelFunc
	client *mesh.RemoteClient
	status string
	prompt *sshQuestion
}

func (s *Shell) forwardStore() hostlink.Store {
	return hostlink.Store(filepath.Join(s.App.Layout.HostState(), "forwards.json"))
}
func (s *Shell) chooseHost(target hostlink.Target) {
	h := &s.links
	h.selected = target
	h.archive, h.ports, h.message = "", "", ""
	if target.Kind == "ssh" {
		var err error
		h.ports, err = s.forwardStore().Load(target)
		if err != nil {
			h.message = err.Error()
		}
	}
}

func (s *Shell) scanHosts() {
	if s.links.scanning {
		return
	}
	s.links.scanning = true
	go func() {
		home, err := os.UserHomeDir()
		var list []hostlink.Target
		if err == nil {
			list, err = hostlink.SSHConfig(home)
		}
		if errors.Is(err, os.ErrNotExist) {
			err = nil
		}
		if runtime.GOOS == "windows" {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			distros, e := hostlink.WSL(ctx)
			if e != nil {
				err = errors.Join(err, fmt.Errorf("读取 WSL 失败：%w", e))
			}
			list = append(list, distros...)
		}
		s.post(func() {
			h := &s.links
			h.scanning = false
			h.message = ""
			h.targets = list
			if !slices.Contains(list, h.selected) {
				h.selected = hostlink.Target{}
				if len(list) > 0 {
					s.chooseHost(list[0])
				}
			}
			if err != nil {
				h.message = err.Error()
			} else if len(list) == 0 {
				h.message = "没有找到可连接的主机。"
			}
		})
	}()
}

func (s *Shell) linkedSettings(c *ui.Context, pal *palette) {
	h := &s.links
	title := "SSH 主机"
	hint := "从 ~/.ssh/config 导入。请先在终端核对主机指纹并完成首次登录。"
	if runtime.GOOS == "windows" {
		title += " 与 WSL"
		hint += " 同时列出 WSL 发行版。"
	}
	settingsGroup(c, pal, title, func() {
		prefRow(c, pal, "可用主机", hint, func() {
			if h.scanning {
				ui.Spinner(c)
			} else if smallButton(c, btnSecondary, "读取主机列表").Clicked() {
				s.scanHosts()
			}
		})
		ui.Column(c).Padding(12, 16).Gap(8).Children(func() {
			if len(h.targets) > 0 {
				smallButton(c, btnSecondary, h.selected.Label()).Label("选择运行主机").PopoverMenuButton(func(m *ui.Menu) {
					for _, target := range h.targets {
						if m.Item(target.Label()).Radio(h.selected == target).Chosen() {
							s.chooseHost(target)
						}
					}
				})
				if h.sessions[h.selected] == nil {
					if h.selected.Kind == "ssh" {
						ui.Text(c, "端口转发（可选） · L 本地监听，R 远端监听，多条用逗号分隔").FontSize(12).TextColor(pal.subtle)
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							textField(c, pal, &h.ports, btnS, true).Placeholder("L:8080:localhost:80, R:9090:localhost:9000").Grow(1).MinWidth(0)
							if smallButton(c, btnSecondary, "保存转发").Clicked() {
								if err := s.forwardStore().Save(h.selected, h.ports); err != nil {
									h.message = err.Error()
								} else {
									h.message = "已保存，下次连接时自动恢复。"
								}
							}
						})
					}
					ui.Text(c, "远端未安装 Alcove 时，请指定可信的 Linux 宿主包。连接会在远端 ~/.alcove-host 部署并启动，断开后任务继续。").FontSize(12).TextColor(pal.subtle)
					textField(c, pal, &h.archive, btnS, true).Placeholder("本机宿主包路径（.tar.gz，已安装可留空）")
					if smallButton(c, btnPrimary, "连接并新建任务").Clicked() {
						s.connectLinked(hostlink.Link{Target: h.selected, Forwards: h.ports, Package: strings.TrimSpace(h.archive)})
					}
				}
			}
			for _, target := range s.linkTargets() {
				session := h.sessions[target]
				if session.prompt != nil {
					s.sshQuestion(c, pal, target, session)
				}
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, target.Label()+" · "+session.status).FontSize(12).Grow(1).MinWidth(0).Selectable()
					if clientAlive(session.client) && smallButton(c, btnSecondary, "新建任务").Key("new:"+target.ID()).Clicked() {
						s.openLinked(session.client)
					}
					if smallButton(c, btnSecondary, "断开").Key("disconnect:" + target.ID()).Clicked() {
						session.cancel()
						delete(h.sessions, target)
						if session.client != nil && s.remote.activeID == session.client.DeviceID {
							s.switchToDeviceLocked("")
						}
					}
				})
			}
			if h.message != "" {
				ui.Text(c, h.message).FontSize(12).TextColor(c.Theme().TextMuted).Selectable()
			}
		})
	})
}

func (s *Shell) linkTargets() []hostlink.Target {
	var targets []hostlink.Target
	for t := range s.links.sessions {
		targets = append(targets, t)
	}
	slices.SortFunc(targets, func(a, b hostlink.Target) int { return strings.Compare(a.ID(), b.ID()) })
	return targets
}

func (s *Shell) connectLinked(l hostlink.Link) {
	h := &s.links
	if h.sessions == nil {
		h.sessions = map[hostlink.Target]*linkedHost{}
	}
	if h.sessions[l.Target] != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	session := &linkedHost{cancel: cancel, status: "正在连接…"}
	h.sessions[l.Target] = session
	h.message = ""
	s.remote.switchGen++
	gen := s.remote.switchGen
	first := true
	l.Ask = s.hostAskpass(l.Target, session)
	go app.FollowHost(ctx, l, func(n mesh.RemoteNotification) {
		if ctx.Err() == nil {
			s.OnMeshNotification(n)
		}
	}, func(u app.LinkUpdate) {
		s.post(func() {
			if h.sessions[l.Target] != session || s.quitting.Load() {
				return
			}
			if u.Err != nil {
				session.status = u.Err.Error()
				if u.Retry > 0 {
					session.status = fmt.Sprintf("%s，%d 秒后重连", session.status, int(u.Retry.Seconds()))
				} else {
					cancel()
					delete(h.sessions, l.Target)
					h.message = l.Target.Label() + " · " + session.status
				}
				if session.client != nil && s.remote.activeID == session.client.DeviceID {
					s.remote.activeClient = nil
					s.notice = session.status
				}
				return
			}
			session.client, session.status = u.Client, "已连接"
			if !clientAlive(u.Client) {
				return
			}
			if first && gen == s.remote.switchGen {
				s.showLinked(u.Client, u.Snapshot, true)
			} else if s.remote.activeID == u.Client.DeviceID && !s.remote.switching {
				s.showLinked(u.Client, u.Snapshot, false)
			}
			first = false
		})
	})
}

func (s *Shell) openLinked(rc *mesh.RemoteClient) {
	s.remote.switchGen++
	gen := s.remote.switchGen
	s.remote.switcherOpen = false
	go func() {
		snap, err := app.LinkSnapshot(context.Background(), rc)
		s.post(func() {
			if gen != s.remote.switchGen {
				return
			}
			if err != nil || !clientAlive(rc) {
				s.notice = "主机已断开，请在设备设置中重新连接。"
				return
			}
			s.showLinked(rc, snap, true)
		})
	}()
}

func (s *Shell) showLinked(rc *mesh.RemoteClient, snap *mesh.Snapshot, newTask bool) {
	s.commitUndo()
	s.remote.switching = false
	s.notice = ""
	s.applyRemoteSnapshotLocked(rc, snap)
	if newTask {
		if s.sidebarTarget() == nil {
			s.scope = scopeAll
		}
		s.newTaskHere()
		return
	}
	// The old view can have missed a whole turn while disconnected.
	s.remote.transcriptSeen = map[string]bool{}
	if v := s.views[s.curWS]; v != nil && v.current != "" {
		s.fetchRemoteTranscript(v.ws.ID, v.current)
	}
}

func linkedTransport(t string) bool { return t == "ssh" || t == "wsl" }

func (s *Shell) hostChoices(m *ui.Menu) {
	if s.App == nil || s.App.Mesh == nil {
		return
	}
	m.Submenu("运行主机 · "+s.activeDeviceLabel(), func(m *ui.Menu) {
		if m.Item("本机").Radio(!s.isRemote() || s.showsHost()).Chosen() {
			s.switchToDeviceLocked("")
			if s.hostID == "" {
				s.newTaskHere()
			}
		}
		for _, target := range s.linkTargets() {
			rc := s.links.sessions[target].client
			if clientAlive(rc) && m.Item(target.Label()).Radio(s.remote.activeID == rc.DeviceID).Chosen() {
				s.openLinked(rc)
			}
		}
		if m.Item("连接运行主机…").Chosen() {
			if s.isRemote() && !s.showsHost() {
				s.switchToDeviceLocked("")
			}
			s.page, s.prefs.tab = PageSettings, tabDevices
			s.scanHosts()
		}
	})
	m.Separator()
}

func (s *Shell) reconnectLinked() {
	for t, session := range s.links.sessions {
		if strings.HasPrefix(s.remote.activeID, t.ID()+"/") {
			if clientAlive(session.client) {
				s.openLinked(session.client)
			} else {
				s.notice = session.status
			}
			return
		}
	}
	s.switchToDeviceLocked("")
	s.page, s.prefs.tab = PageSettings, tabDevices
}

func (s *Shell) restoreLinkedTranscript(tk *taskView, resp app.HostTranscript) {
	current := tk.session.Snapshot()
	if current.SeqSource == resp.Snapshot.SeqSource && current.Seq > resp.Snapshot.Seq {
		return
	}
	tk.starting = false
	if resp.Running {
		tk.session.RestoreLive(resp.Snapshot)
		tk.session.Status = "running"
	} else {
		tk.session.Restore(resp.Snapshot)
		tk.session.Status = "idle"
	}
}

type sshQuestion struct {
	hostlink.Prompt
	value string
	reply chan string
}

func (s *Shell) hostAskpass(t hostlink.Target, session *linkedHost) hostlink.Ask {
	return func(ctx context.Context, prompt hostlink.Prompt) (string, bool) {
		q := &sshQuestion{Prompt: prompt, reply: make(chan string, 1)}
		s.post(func() {
			if s.links.sessions[t] != session || ctx.Err() != nil {
				return
			}
			if prompt.Mode == "none" {
				session.status = prompt.Text
				s.notice = t.Label() + " · " + prompt.Text
				return
			}
			session.prompt = q
			s.notice = t.Label() + " 需要验证，请在「设置 → 设备」中完成。"
		})
		if prompt.Mode == "none" {
			return "", true
		}
		defer s.post(func() {
			if session.prompt == q {
				session.prompt = nil
			}
		})
		select {
		case <-ctx.Done():
			return "", false
		case value := <-q.reply:
			return value, true
		}
	}
}

func (s *Shell) sshQuestion(c *ui.Context, pal *palette, target hostlink.Target, session *linkedHost) {
	q := session.prompt
	ui.Text(c, target.Label()+" · "+q.Text).FontSize(13).Selectable()
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		if q.Mode != "confirm" {
			textField(c, pal, &q.value, btnS, true).Password().Placeholder("验证信息，仅本次使用").Grow(1)
		}
		if smallButton(c, btnPrimary, "确认验证").Key("ssh-auth:" + target.ID()).Clicked() {
			session.prompt = nil
			if q.Mode == "confirm" {
				q.value = "yes"
			}
			q.reply <- q.value
			q.value = ""
		}
	})
}
