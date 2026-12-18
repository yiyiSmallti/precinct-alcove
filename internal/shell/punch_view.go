package shell

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// transportLabel names how a session is carried.
func transportLabel(t string) string {
	switch t {
	case "ssh":
		return "SSH"
	case "wsl":
		return "WSL"
	case mesh.TransportRelay:
		return tx("中继")
	case mesh.TransportPunched:
		return tx("直连（打洞）")
	case mesh.TransportAlcoveRelay:
		return tx("经 Alcove 中继（端到端加密）")
	default:
		return tx("直连")
	}
}

// pairReachNote says, under a pairing code, where the paired device can
// reach this computer from: pairing for outside access needs hole punching
// or a relay (the user's decision of 2026-12-10).
func pairReachNote(m *mesh.Manager) string {
	switch {
	case m.PunchEnabled() && m.RelayAddr() != "":
		return tx("在外面时，对方先打洞直连这台电脑，打不通再经 Alcove 服务或你的中继转发（都是端到端加密）。")
	case m.PunchEnabled():
		return tx("在外面时，对方先打洞直连这台电脑，打不通（比如都用手机流量）再经 Alcove 服务转发（端到端加密）。")
	case m.RelayAddr() != "":
		return tx("在外面时，对方经你的中继连这台电脑（端到端加密）。")
	default:
		return tx("这个配对码只用于同一局域网：对方离开这个网络后一般连不上（这台电脑有公网 IPv6 且路由器放行时例外）。要在外面（比如 4G/5G）也能连，先打开上面的「通过 Alcove 服务从外网连接」或者设置中继，再生成配对码。")
	}
}

// punchStatusText is the switch's status line.
func punchStatusText(st mesh.PunchStatus) string {
	switch st.State {
	case "registered":
		return tx("已登记")
	case "connecting":
		return tx("连接中…")
	case "failing":
		return tx("没连上")
	}
	return ""
}

// punchSettings renders 设置 › 设备 › 在外面连这台电脑: the opt-in switch,
// the consent shown before it turns on, and the service address.
func (s *Shell) punchSettings(c *ui.Context, pal *palette, m *mesh.Manager) {
	t := c.Theme()
	st := m.PunchStatus()
	if !s.remote.punchURLLoaded {
		s.remote.punchURLInput = s.settings.Remote.SignalURL
		s.remote.punchURLLoaded = true
	}
	settingsGroup(c, pal, tx("在外面连这台电脑"), func() {
		on := st.Enabled || s.remote.punchConsent
		prefRow(c, pal, tx("通过 Alcove 服务从外网连接"), punchStatusText(st), func() {
			ui.Column(c).Gap(4).Grow(1).MinWidth(0).Children(func() {
				if toggle(c, &on).Label(tx("通过 Alcove 服务从外网连接")).Changed() {
					if on {
						// Turning it on first shows what the service sees.
						s.remote.punchConsent = true
					} else {
						s.remote.punchConsent = false
						s.savePunch(false)
					}
				}
				if !st.Enabled && !s.remote.punchConsent && m.AccountBinding() == nil {
					ui.Text(c, tx("默认关闭。打开后，手机在外面也能连这台电脑：先打洞直连，内容不经过任何服务器；打不通时经 Alcove 服务（在 Cloudflare 上）转发端到端加密的数据。")).FontSize(12).TextColor(t.TextMuted)
				}
				if st.Detail != "" {
					ui.Text(c, tx(st.Detail)).FontSize(12).TextColor(t.TextMuted).Selectable()
				}
				if st.Network != "" {
					ui.Text(c, tx(st.Network)).FontSize(12).TextColor(t.TextMuted).Selectable()
				}
				if st.Group != "" {
					ui.Text(c, tx(st.Group)).FontSize(12).TextColor(t.TextMuted).Selectable()
				}
			})
		})
		if s.remote.punchConsent && !st.Enabled {
			ui.Column(c).Gap(8).Padding(12, 12).Background(pal.code).Radius(radL).Children(func() {
				ui.Text(c, tx("打开前请看一下")).FontSize(13).FontWeight(600)
				ui.Text(c, tx(mesh.PunchConsentText)).FontSize(12.5).Selectable()
				ui.Row(c).Gap(8).Children(func() {
					if button(c, btnPrimary, tx("同意并打开")).Clicked() {
						s.remote.punchConsent = false
						s.savePunch(true)
					}
					if button(c, btnSecondary, tx("取消")).Clicked() {
						s.remote.punchConsent = false
					}
				})
			})
		}
	})
}

func (s *Shell) punchAdvancedRow(c *ui.Context, pal *palette, m *mesh.Manager) {
	t := c.Theme()
	st := m.PunchStatus()
	if !st.Enabled {
		return
	}
	if !s.remote.punchURLLoaded {
		s.remote.punchURLInput = s.settings.Remote.SignalURL
		s.remote.punchURLLoaded = true
	}
	prefRow(c, pal, tx("协调服务地址"), "", func() {
		ui.Column(c).Gap(8).Grow(1).MinWidth(0).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				textField(c, pal, &s.remote.punchURLInput, btnS, true).Placeholder(mesh.DefaultSignalURL + tx("（留空用默认）")).Grow(1)
				if smallButton(c, btnSecondary, tx("保存")).Clicked() {
					u := strings.TrimSpace(s.remote.punchURLInput)
					if u != "" && !mesh.ValidSignalURL(u) {
						s.remote.punchMsg = tx("地址要以 wss:// 开头，比如 ") + mesh.DefaultSignalURL
					} else {
						st := s.settings
						st.Remote.SignalURL = u
						s.settings = st
						s.saveSettings(st)
						s.remote.punchMsg = tx("已保存")
					}
				}
			})
			if s.remote.punchMsg != "" {
				ui.Text(c, s.remote.punchMsg).FontSize(12).TextColor(t.TextMuted)
			}
		})
	})
}

func (s *Shell) savePunch(on bool) {
	st := s.settings
	st.Remote.Punch = on
	st.Remote.AccountLocalOnly = !on
	s.settings = st
	s.remote.punchMsg = ""
	s.saveSettings(st)
}

// groupDevicesView lists, under the bound account, the account's other
// desktops online through the Alcove service (the account group), to
// connect to without a pairing code; or says what it needs.
func (s *Shell) groupDevicesView(c *ui.Context, pal *palette, m *mesh.Manager) {
	t := c.Theme()
	ready, why := m.GroupReady()
	ui.Column(c).Gap(4).Padding(8, 12).Background(pal.code).Radius(8).Children(func() {
		ui.Text(c, tx("我的其他电脑")).FontSize(12.5).FontWeight(600)
		if b := m.AccountBinding(); b != nil {
			status := ""
			switch {
			case !m.AllowControl():
				status = tx("已暂停自动互连。打开「允许远程控制本机」后恢复。")
			case b.AutoTrustSameAccount && m.GroupSecretReady() && m.PunchEnabled():
				status = tx("自动互连已开启。同账号电脑即使不在同一局域网，也会自动出现在侧栏。")
			case b.AutoTrustSameAccount && m.GroupSecretReady():
				status = tx("自动互连已开启。当前使用局域网或自建中继。")
			case b.AutoTrustSameAccount && m.RelayAddr() != "":
				status = tx("已通过自建中继开启同账号自动互连。")
			case !b.AutoTrustSameAccount && m.GroupSecretReady():
				status = tx("请重新登录以开启同账号自动互连。")
			}
			if status != "" {
				ui.Text(c, status).FontSize(12).TextColor(t.TextMuted)
			}
		}
		if !ready {
			ui.Text(c, tx(why)).FontSize(12).TextColor(t.TextMuted).Selectable()
			// Only the outside switch missing: turn it on right here, after
			// the same notice as in「在外面连这台电脑」.
			if m.GroupSecretReady() && !m.PunchEnabled() {
				if !s.remote.groupConsent {
					if button(c, btnPrimary, tx("打开「通过 Alcove 服务从外网连接」")).Clicked() {
						s.remote.groupConsent = true
					}
					return
				}
				ui.Text(c, tx(mesh.PunchConsentText)).FontSize(12).Selectable()
				ui.Row(c).Gap(8).Children(func() {
					if button(c, btnPrimary, tx("同意并打开")).Key("group-consent").Clicked() {
						s.remote.groupConsent = false
						s.savePunch(true)
					}
					if button(c, btnSecondary, tx("取消")).Key("group-consent-cancel").Clicked() {
						s.remote.groupConsent = false
					}
				})
			}
			return
		}
		refresh := func() {
			s.remote.groupBusy = true
			s.remote.groupErr = ""
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				list, err := m.ListGroupDevices(ctx)
				s.post(func() {
					s.remote.groupBusy = false
					s.remote.groupLoaded = true
					if err != nil {
						s.remote.groupErr = describe(err)
						return
					}
					s.remote.groupDevices = list
				})
			}()
		}
		label := tx("查找我的其他电脑")
		if s.remote.groupBusy {
			label = tx("正在查找…")
		}
		if usableButton(c, btnPrimary, label, !s.remote.groupBusy).Clicked() && !s.remote.groupBusy {
			refresh()
		}
		if s.remote.groupLoaded && len(s.remote.groupDevices) == 0 && s.remote.groupErr == "" {
			ui.Text(c, tx("现在没有同一账号的其他电脑在线：对方要开着 Alcove、登录同一账号，并打开「通过 Alcove 服务从外网连接」")).FontSize(12).TextColor(t.TextMuted)
		}
		for _, d := range s.remote.groupDevices {
			d := d
			ui.Row(c).Padding(4, 8).Gap(8).AlignItems(ui.Center).Background(pal.code).Radius(8).Children(func() {
				ui.Text(c, d.Name).FontSize(12.5).Grow(1)
				label := tx("信任并连接")
				if d.Trusted {
					label = tx("连接")
				}
				if smallUsableButton(c, btnSecondary, label, !s.remote.groupBusy).Clicked() && !s.remote.groupBusy {
					s.remote.groupBusy = true
					s.remote.groupErr, s.remote.groupMsg = "", ""
					go func() {
						ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
						defer cancel()
						rc, err := m.ConnectGroupDevice(ctx, d)
						s.post(func() {
							s.remote.groupBusy = false
							if err != nil {
								s.remote.groupErr = describe(err)
								return
							}
							s.remote.groupMsg = tx("已连接：") + deviceTitle(rc.DeviceName) + "（" + transportLabel(rc.Transport) + "）"
						})
						s.refreshPeers()
						refresh()
					}()
				}
			})
		}
		if s.remote.groupErr != "" {
			ui.Text(c, s.remote.groupErr).FontSize(12).TextColor(t.Danger)
		}
		if s.remote.groupMsg != "" {
			ui.Text(c, s.remote.groupMsg).FontSize(12).TextColor(pal.running)
		}
	})
}
