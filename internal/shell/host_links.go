package shell

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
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
	// The forward being added.
	toRemote     bool
	listen, dest string
	scanning     bool
	sessions     map[hostlink.Target]*linkedHost
}
type linkedHost struct {
	cancel context.CancelFunc
	client *mesh.RemoteClient
	status string
	prompt *sshQuestion
	// managed: this desktop deployed the host, which runs version.
	managed bool
	version string
	// ports are the forwards this connection was made with.
	ports string
	// wake has the link try again at once; stuck: it waits for that, or runs
	// with a forward missing.
	wake  chan struct{}
	stuck bool
}

func (s *Shell) forwardStore() hostlink.Store {
	return hostlink.Store(filepath.Join(s.App.Layout.HostState(), "forwards.json"))
}
func (s *Shell) chooseHost(target hostlink.Target) {
	h := &s.links
	h.selected = target
	h.archive, h.ports, h.message, h.listen, h.dest = "", "", "", "", ""
	if target.Kind == "ssh" {
		var err error
		h.ports, err = s.forwardStore().Load(target)
		if err != nil {
			h.message = tx(err.Error())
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
			distros, e := hostlink.WSL(ctx, false)
			if e != nil {
				err = errors.Join(err, fmt.Errorf("%s%w", tx("读取 WSL 失败："), e))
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
				h.message = linkText(err.Error())
			} else if len(list) == 0 {
				h.message = tx("没有找到可连接的主机。")
			}
		})
	}()
}

func (s *Shell) linkedSettings(c *ui.Context, pal *palette) {
	h := &s.links
	title := tx("SSH 主机")
	hint := tx("从 ~/.ssh/config 导入，登录、跳板和硬件密钥都由系统的 ssh 处理。")
	if runtime.GOOS == "windows" {
		title += tx(" 与 WSL")
		hint += tx("同时列出 WSL 发行版。")
	}
	settingsGroup(c, pal, title, func() {
		prefRow(c, pal, tx("可用主机"), hint, func() {
			if h.scanning {
				ui.Spinner(c)
			} else if smallButton(c, btnSecondary, tx("读取主机列表")).Clicked() {
				s.scanHosts()
			}
		})
		if len(h.targets) == 0 && len(h.sessions) == 0 && h.message == "" {
			return // nothing read yet: no empty strip under the row
		}
		ui.Column(c).Padding(12, 16).Gap(8).Children(func() {
			if len(h.targets) > 0 {
				smallButton(c, btnSecondary, h.selected.Label()).Label(tx("选择运行主机")).AlignSelf(ui.Start).PopoverMenuButton(func(m *ui.Menu) {
					for _, target := range h.targets {
						if m.Item(target.Label()).Radio(h.selected == target).Chosen() {
							s.chooseHost(target)
						}
					}
				})
				if h.selected.Kind == "ssh" {
					s.forwardRows(c, pal)
				}
				if h.sessions[h.selected] == nil {
					ui.Text(c, tx("远端没有安装 Alcove 时，会下载同版本的 Linux 宿主包，部署到远端的 ~/.alcove-host 并启动。断开后任务继续运行。")).FontSize(12).TextColor(pal.subtle)
					textField(c, pal, &h.archive, btnS, true).Label(tx("本机宿主包")).Placeholder(tx("改用本机的宿主包（.tar.gz 路径，可留空）"))
					if smallButton(c, btnPrimary, tx("连接并新建任务")).AlignSelf(ui.Start).Clicked() {
						s.connectLinked(hostlink.Link{Target: h.selected, Forwards: h.ports, Package: strings.TrimSpace(h.archive)}, true)
					}
				}
			}
			for _, target := range s.linkTargets() {
				s.linkedRow(c, pal, target)
			}
			if h.message != "" {
				ui.Text(c, linkText(h.message)).FontSize(12).TextColor(c.Theme().TextMuted).Selectable()
			}
		})
	})
}

// linkedRow is one connection: its state and what can be done with it.
func (s *Shell) linkedRow(c *ui.Context, pal *palette, target hostlink.Target) {
	session := s.links.sessions[target]
	if session.prompt != nil {
		s.sshQuestion(c, pal, target, session)
	}
	ui.Row(c).Key("link:" + target.ID()).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, target.Label()+" · "+linkText(session.status)).FontSize(12).Grow(1).MinWidth(0).Selectable()
		alive := clientAlive(session.client)
		if alive && smallButton(c, btnSecondary, tx("新建任务")).Clicked() {
			s.openLinked(session.client)
		}
		if alive && session.managed && session.version != s.App.Version() && smallButton(c, btnSecondary, tx("更新远端")).Clicked() {
			s.relink(target, hostlink.Link{Update: true, Package: strings.TrimSpace(s.links.archive)})
			return
		}
		if session.stuck && smallButton(c, btnSecondary, tx("立即重连")).Clicked() {
			s.relink(target, hostlink.Link{})
			return
		}
		if smallButton(c, btnSecondary, tx("断开")).Clicked() {
			s.dropLink(target)
			if err := s.forwardStore().SetConnected(target, false); err != nil {
				s.links.message = linkText(err.Error())
			}
			if session.client != nil && s.remote.activeID == session.client.DeviceID {
				s.switchToDeviceLocked("")
			}
		}
	})
}

// forwardRows edits the selected host's saved port forwards. Each change is
// saved at once; a connection takes it when made.
func (s *Shell) forwardRows(c *ui.Context, pal *palette) {
	h := &s.links
	list, err := hostlink.ParseForwards(h.ports)
	if err != nil {
		h.message = tx(err.Error())
		return
	}
	save := func(list []hostlink.Forward) bool {
		spec := hostlink.JoinForwards(list)
		if _, err := hostlink.ParseForwards(spec); err != nil {
			h.message = tx(err.Error())
			return false
		}
		if err := s.forwardStore().Save(h.selected, spec); err != nil {
			h.message = tx(err.Error())
			return false
		}
		h.ports, h.message = spec, ""
		return true
	}
	head := ui.Text(c, tx("端口转发 · 保存在本机，每次连接时恢复")).FontSize(12).TextColor(pal.subtle)
	revealSetting(c, pal, head, "端口转发")
	for i, f := range list {
		text := fmt.Sprintf(tx("本机 %s → 远端 %s"), f.Listen, f.Dest)
		if f.Remote {
			text = fmt.Sprintf(tx("远端 %s → 本机 %s"), f.Listen, f.Dest)
		}
		ui.Row(c).Key("forward:" + f.String()).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, text).FontSize(12).Grow(1).MinWidth(0).Selectable()
			if smallButton(c, btnSecondary, tx("移除")).Label(fmt.Sprintf(tx("移除转发 %s"), text)).Clicked() {
				save(slices.Delete(slices.Clone(list), i, i+1))
			}
		})
	}
	ui.Row(c).Key("forward-new").Gap(8).AlignItems(ui.Center).Children(func() {
		from, to := tx("本机端口"), tx("远端地址，如 localhost:80")
		if h.toRemote {
			from, to = tx("远端端口"), tx("本机地址，如 localhost:80")
		}
		direction := tx("本机 → 远端")
		if h.toRemote {
			direction = tx("远端 → 本机")
		}
		smallButton(c, btnSecondary, direction).Label(tx("转发方向")).PopoverMenuButton(func(m *ui.Menu) {
			if m.Item(tx("本机 → 远端")).Radio(!h.toRemote).Chosen() {
				h.toRemote = false
			}
			if m.Item(tx("远端 → 本机")).Radio(h.toRemote).Chosen() {
				h.toRemote = true
			}
		})
		textField(c, pal, &h.listen, btnS, true).Label(tx("监听端口")).Placeholder(from).Width(96)
		textField(c, pal, &h.dest, btnS, true).Label(tx("转发目标")).Placeholder(to).Grow(1).MinWidth(0)
		usable := strings.TrimSpace(h.listen) != "" && strings.TrimSpace(h.dest) != ""
		if smallUsableButton(c, btnSecondary, tx("添加转发"), usable).Clicked() && usable {
			f := hostlink.Forward{Remote: h.toRemote, Listen: strings.TrimSpace(h.listen), Dest: strings.TrimSpace(h.dest)}
			if save(append(slices.Clone(list), f)) {
				h.listen, h.dest = "", ""
			}
		}
	})
	if session := h.sessions[h.selected]; session != nil && session.ports != h.ports {
		ui.Row(c).Key("forward-apply").Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx("转发有改动，重新连接后生效，任务不受影响。")).FontSize(12).TextColor(pal.subtle).Grow(1).MinWidth(0)
			if smallButton(c, btnSecondary, tx("重新连接")).Clicked() {
				s.relink(h.selected, hostlink.Link{})
			}
		})
	}
}

// dropLink ends a connection; the host and its tasks go on.
func (s *Shell) dropLink(target hostlink.Target) {
	if session := s.links.sessions[target]; session != nil {
		session.cancel()
		delete(s.links.sessions, target)
	}
}

// relink connects again, with the saved forwards and whatever l asks for. A
// window showing the host stays on it.
func (s *Shell) relink(target hostlink.Target, l hostlink.Link) {
	l.Target = target
	if target.Kind == "ssh" {
		var err error
		if l.Forwards, err = s.forwardStore().Load(target); err != nil {
			s.links.message = tx(err.Error())
			return
		}
	}
	s.dropLink(target)
	s.connectLinked(l, false)
}

// WakeHostLinks has the links that lost their host try again at once: the
// network came back, or the computer woke up.
func (s *Shell) WakeHostLinks() {
	s.post(func() {
		for _, session := range s.links.sessions {
			select {
			case session.wake <- struct{}{}:
			default:
			}
		}
	})
}

// RestoreHostLinks connects, in the background, the hosts that were connected
// when Alcove last ended. Nothing is asked: a host that wants a password or a
// new fingerprint waits until the user connects it. A stopped WSL
// distribution is not woken.
func (s *Shell) RestoreHostLinks() {
	if s.App == nil || s.App.Mesh == nil {
		return
	}
	store := s.forwardStore()
	targets, err := store.Connected()
	if err != nil {
		log.Printf("restoring host connections: %v", err)
		return
	}
	var running []hostlink.Target
	if slices.ContainsFunc(targets, func(t hostlink.Target) bool { return t.Kind == "wsl" }) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		running, _ = hostlink.WSL(ctx, true)
		cancel()
	}
	s.post(func() {
		for _, t := range targets {
			if t.Kind == "wsl" && !slices.Contains(running, t) || s.links.sessions[t] != nil {
				continue
			}
			l := hostlink.Link{Target: t}
			if t.Kind == "ssh" {
				if l.Forwards, err = store.Load(t); err != nil {
					log.Printf("restoring %s: %v", t.ID(), err)
					continue
				}
			}
			s.startLink(l, false, true)
		}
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

// connectLinked connects a host the user asked for; open shows it with a new
// task once it is up.
func (s *Shell) connectLinked(l hostlink.Link, open bool) { s.startLink(l, open, false) }

// startLink is connectLinked; quiet answers no question until the host was
// connected once.
func (s *Shell) startLink(l hostlink.Link, open, quiet bool) {
	h := &s.links
	if h.sessions == nil {
		h.sessions = map[hostlink.Target]*linkedHost{}
	}
	if h.sessions[l.Target] != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	session := &linkedHost{cancel: cancel, status: tx("正在连接…"), ports: l.Forwards, wake: make(chan struct{}, 1)}
	l.Wake, l.Client = session.wake, s.App.Identity.ID
	h.sessions[l.Target] = session
	h.message = ""
	if open {
		s.remote.switchGen++
	}
	gen := s.remote.switchGen
	first := open
	var answering atomic.Bool
	answering.Store(!quiet)
	ask := s.hostAskpass(l.Target, session)
	l.Ask = func(ctx context.Context, p hostlink.Prompt) (string, bool) {
		if p.Mode != "none" && !answering.Load() {
			return "", false
		}
		return ask(ctx, p)
	}
	l.Fetch = s.App.HostPackage
	l.Progress = func(text string) {
		s.post(func() {
			if h.sessions[l.Target] == session {
				session.status, session.stuck = linkText(text), false
			}
		})
	}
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
				session.status = linkText(u.Err.Error())
				session.stuck = u.Retry == hostlink.UntilWake
				if session.stuck {
					session.status += tx("。网络恢复或电脑唤醒后会再试")
				} else if u.Retry > 0 {
					session.status = fmt.Sprintf(tx("%s，%d 秒后重连"), session.status, int(u.Retry.Seconds()))
				} else {
					cancel()
					delete(h.sessions, l.Target)
					h.message = l.Target.Label() + " · " + session.status
					if l.Update {
						// The host still runs as it was: back to it.
						message := h.message
						s.relink(l.Target, hostlink.Link{})
						h.message = message
						return
					}
				}
				if session.client != nil && s.remote.activeID == session.client.DeviceID {
					s.remote.activeClient = nil
					s.notice = session.status
				}
				return
			}
			answering.Store(true)
			session.client, session.status, session.stuck = u.Client, tx("已连接"), u.Info.Warning != ""
			session.managed, session.version = u.Info.Managed, u.Snapshot.Device.AlcoveVersion
			if u.Info.Warning != "" {
				session.status += " · " + linkText(u.Info.Warning)
			}
			if err := s.forwardStore().SetConnected(l.Target, true); err != nil {
				h.message = linkText(err.Error())
			}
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
				s.notice = tx("主机已断开，请在设备设置中重新连接。")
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

// linkText translates a host link's status or error when it is shown. Some
// messages come from the hostlink package with details filled in, so translate
// those around the detail.
func linkText(s string) string {
	if t := tx(s); t != s {
		return t
	}
	switch {
	case strings.HasPrefix(s, "正在下载 ") && strings.HasSuffix(s, " 宿主包…"):
		return fmt.Sprintf(tx("正在下载 %s 宿主包…"), strings.TrimSuffix(strings.TrimPrefix(s, "正在下载 "), " 宿主包…"))
	case strings.HasPrefix(s, "部分端口转发没有启动："):
		return tx("部分端口转发没有启动：") + strings.TrimPrefix(s, "部分端口转发没有启动：")
	case strings.HasPrefix(s, "下载宿主包失败：") && strings.HasSuffix(s, "。也可以自己下载后填写本机路径"):
		detail := strings.TrimSuffix(strings.TrimPrefix(s, "下载宿主包失败："), "。也可以自己下载后填写本机路径")
		return fmt.Sprintf(tx("下载宿主包失败：%s。也可以自己下载后填写本机路径"), linkText(detail))
	case strings.HasPrefix(s, "请填写本机的 ") && strings.HasSuffix(s, " 宿主 .tar.gz 包路径，或先在远端安装 alcove"):
		platform := strings.TrimSuffix(strings.TrimPrefix(s, "请填写本机的 "), " 宿主 .tar.gz 包路径，或先在远端安装 alcove")
		return fmt.Sprintf(tx("请填写本机的 %s 宿主 .tar.gz 包路径，或先在远端安装 alcove"), platform)
	case strings.HasPrefix(s, "远端需要 ") && strings.HasSuffix(s, " 包"):
		return fmt.Sprintf(tx("远端需要 %s 包"), strings.TrimSuffix(strings.TrimPrefix(s, "远端需要 "), " 包"))
	case strings.HasPrefix(s, "主机密钥和保存的不一致，已拒绝连接，可能有人冒充这台主机。确认是你重装了它之后，删掉 ") && strings.HasSuffix(s, " 这一行再连接"):
		where := strings.TrimSuffix(strings.TrimPrefix(s, "主机密钥和保存的不一致，已拒绝连接，可能有人冒充这台主机。确认是你重装了它之后，删掉 "), " 这一行再连接")
		return fmt.Sprintf(tx("主机密钥和保存的不一致，已拒绝连接，可能有人冒充这台主机。确认是你重装了它之后，删掉 %s 这一行再连接"), where)
	case strings.HasPrefix(s, "无效的转发规则 "):
		return tx("无效的转发规则 ") + strings.TrimPrefix(s, "无效的转发规则 ")
	case strings.HasPrefix(s, "无效的端口 "):
		return tx("无效的端口 ") + strings.TrimPrefix(s, "无效的端口 ")
	case strings.HasPrefix(s, "重复监听端口 "):
		return tx("重复监听端口 ") + strings.TrimPrefix(s, "重复监听端口 ")
	case strings.HasPrefix(s, "无法读取主机配置 "):
		return tx("无法读取主机配置 ") + strings.TrimPrefix(s, "无法读取主机配置 ")
	case strings.HasSuffix(s, " 的签名不对，已拒绝使用"):
		return fmt.Sprintf(tx("%s 的签名不对，已拒绝使用"), strings.TrimSuffix(s, " 的签名不对，已拒绝使用"))
	case strings.HasPrefix(s, "没有拿到宿主包的签名："):
		return tx("没有拿到宿主包的签名：") + linkText(strings.TrimPrefix(s, "没有拿到宿主包的签名："))
	case strings.HasPrefix(s, "这个版本没有 ") && strings.HasSuffix(s, " 宿主包"):
		return fmt.Sprintf(tx("这个版本没有 %s 宿主包"), strings.TrimSuffix(strings.TrimPrefix(s, "这个版本没有 "), " 宿主包"))
	}
	return s
}

func (s *Shell) hostChoices(m *ui.Menu) {
	if s.App == nil || s.App.Mesh == nil {
		return
	}
	m.Submenu(fmt.Sprintf(tx("运行主机 · %s"), s.activeDeviceLabel()), func(m *ui.Menu) {
		if m.Item(tx("本机")).Radio(!s.isRemote() || s.showsHost()).Chosen() {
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
		if m.Item(tx("连接运行主机…")).Chosen() {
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

type sshQuestion struct {
	hostlink.Prompt
	value string
	reply chan sshAnswer
}
type sshAnswer struct {
	value string
	ok    bool
}

func (s *Shell) hostAskpass(t hostlink.Target, session *linkedHost) hostlink.Ask {
	return func(ctx context.Context, prompt hostlink.Prompt) (string, bool) {
		q := &sshQuestion{Prompt: prompt, reply: make(chan sshAnswer, 1)}
		s.post(func() {
			if s.links.sessions[t] != session || ctx.Err() != nil {
				return
			}
			if prompt.Mode == "none" {
				session.status = linkText(prompt.Text)
				s.notice = t.Label() + " · " + linkText(prompt.Text)
				return
			}
			session.prompt = q
			s.notice = fmt.Sprintf(tx("%s 需要验证，请在「设置 → 设备」中完成。"), t.Label())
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
		case a := <-q.reply:
			return a.value, a.ok
		}
	}
}

// sshQuestion shows what ssh asks: the fingerprint of a host met for the
// first time, a secret, or a yes.
func (s *Shell) sshQuestion(c *ui.Context, pal *palette, target hostlink.Target, session *linkedHost) {
	q := session.prompt
	answer := func(a sshAnswer) {
		session.prompt = nil
		q.value = ""
		q.reply <- a
	}
	ui.Column(c).Key("ssh-auth:" + target.ID()).Gap(8).Children(func() {
		confirm := tx("确认验证")
		if q.Mode == hostlink.HostKey {
			ui.Text(c, fmt.Sprintf(tx("%s · 第一次连接这台主机，请核对指纹是否和主机上的一致："), target.Label())).FontSize(13)
			confirm = tx("信任并连接")
		}
		ui.Text(c, strings.TrimSpace(q.Text)).FontSize(13).Selectable()
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			yesNo := q.Mode == "confirm" || q.Mode == hostlink.HostKey
			if !yesNo {
				textField(c, pal, &q.value, btnS, true).Password().Label(tx("验证信息")).Placeholder(tx("验证信息，仅本次使用")).Grow(1)
			}
			if smallButton(c, btnPrimary, confirm).Clicked() {
				if yesNo {
					q.value = "yes"
				}
				answer(sshAnswer{q.value, true})
				return
			}
			if smallButton(c, btnSecondary, tx("取消验证")).Clicked() {
				if q.Mode == hostlink.HostKey {
					answer(sshAnswer{"no", true})
				} else {
					answer(sshAnswer{})
				}
			}
		})
	})
}
