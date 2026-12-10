package shell

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// transportLabel names how a session is carried.
func transportLabel(t string) string {
	switch t {
	case mesh.TransportRelay:
		return "中继"
	case mesh.TransportPunched:
		return "直连（打洞）"
	default:
		return "直连"
	}
}

// pairReachNote says, under a pairing code, where the paired device can
// reach this computer from: pairing for outside access needs hole punching
// or a relay (the user's decision of 2026-12-10).
func pairReachNote(m *mesh.Manager) string {
	switch {
	case m.PunchEnabled() && m.RelayAddr() != "":
		return "在外面时，对方先通过 Cloudflare 打洞直连这台电脑，打不通再走你的中继。"
	case m.PunchEnabled():
		return "在外面时，对方通过 Cloudflare 打洞直连这台电脑。两边都在对称 NAT 后面（比如都用手机流量）时打不通，那时需要中继。"
	case m.RelayAddr() != "":
		return "在外面时，对方经你的中继连这台电脑（端到端加密）。"
	default:
		return "这个配对码只用于同一局域网：对方离开这个网络后一般连不上（这台电脑有公网 IPv6 且路由器放行时例外）。要在外面（比如 4G/5G）也能连，先打开上面的「通过 Cloudflare 打洞连接」或者设置中继，再生成配对码。"
	}
}

// punchStatusText is the switch's status line.
func punchStatusText(st mesh.PunchStatus) string {
	switch st.State {
	case "registered":
		return "已登记"
	case "connecting":
		return "连接中…"
	case "failing":
		return "没连上"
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
	settingsGroup(c, pal, "在外面连这台电脑", func() {
		on := st.Enabled || s.remote.punchConsent
		prefRow(c, pal, "通过 Cloudflare 打洞连接", punchStatusText(st), func() {
			ui.Column(c).Gap(6).Grow(1).MinWidth(0).Children(func() {
				if toggle(c, &on).Changed() {
					if on {
						// Turning it on first shows what the service sees.
						s.remote.punchConsent = true
					} else {
						s.remote.punchConsent = false
						s.savePunch(false)
					}
				}
				if !st.Enabled && !s.remote.punchConsent {
					ui.Text(c, "默认关闭。打开后，手机在外面也能直接连这台电脑：Cloudflare 只帮两边交换一次地址，内容直接传，不经过它，也不经过任何转发服务器。").FontSize(12).TextColor(t.TextMuted)
				}
				if st.Detail != "" {
					ui.Text(c, st.Detail).FontSize(12).TextColor(t.TextMuted).Selectable()
				}
				if st.Network != "" {
					ui.Text(c, st.Network).FontSize(12).TextColor(t.TextMuted).Selectable()
				}
			})
		})
		if s.remote.punchConsent && !st.Enabled {
			ui.Column(c).Gap(10).Padding(12, 14).Background(pal.code).Radius(radL).Children(func() {
				ui.Text(c, "打开前请看一下").FontSize(13).FontWeight(600)
				ui.Text(c, mesh.PunchConsentText).FontSize(12.5).Selectable()
				ui.Row(c).Gap(8).Children(func() {
					if button(c, btnPrimary, "同意并打开").Clicked() {
						s.remote.punchConsent = false
						s.savePunch(true)
					}
					if button(c, btnSecondary, "取消").Clicked() {
						s.remote.punchConsent = false
					}
				})
			})
		}
		if st.Enabled {
			prefRow(c, pal, "协调服务地址", "", func() {
				ui.Column(c).Gap(8).Grow(1).MinWidth(0).Children(func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						textField(c, pal, &s.remote.punchURLInput, btnS, true).Placeholder(mesh.DefaultSignalURL + "（留空用默认）").Grow(1)
						if smallButton(c, btnSecondary, "保存").Clicked() {
							u := strings.TrimSpace(s.remote.punchURLInput)
							if u != "" && !mesh.ValidSignalURL(u) {
								s.remote.punchMsg = "地址要以 wss:// 开头，比如 " + mesh.DefaultSignalURL
							} else {
								st := s.settings
								st.Remote.SignalURL = u
								s.settings = st
								s.saveSettings(st)
								s.remote.punchMsg = "已保存"
							}
						}
					})
					if s.remote.punchMsg != "" {
						ui.Text(c, s.remote.punchMsg).FontSize(12).TextColor(t.TextMuted)
					}
				})
			})
		}
	})
}

func (s *Shell) savePunch(on bool) {
	st := s.settings
	st.Remote.Punch = on
	s.settings = st
	s.remote.punchMsg = ""
	s.saveSettings(st)
}
