package shell

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

const screenRelayCooldown = 15 * time.Second

// Local only. Drawing or editing this form must never contact a server.
type screenRelayForm struct {
	loaded, invalid, busy bool
	input, saved, message string
	tested                string
	testedAt              time.Time
}

func (f *screenRelayForm) load(m *mesh.Manager) {
	if f.loaded {
		return
	}
	addr, err := m.ScreenRelayAddress()
	f.input, f.saved, f.invalid, f.loaded = addr, addr, err != nil, true
}

func (f *screenRelayForm) save(m *mesh.Manager) {
	addr := strings.TrimSpace(f.input)
	if addr != "" && !mesh.ValidScreenRelayAddress(addr) {
		f.message = tx("请填写公网 IPv4 和端口")
		return
	}
	if err := m.SetScreenRelayAddress(addr); err != nil {
		f.message = tx("未能保存高速中继设置")
		return
	}
	f.input, f.saved, f.invalid = addr, addr, false
	if addr == "" {
		f.message = tx("高速中继已停用")
	} else {
		f.message = tx("已保存，下次连接桌面时生效")
	}
}

func (s *Shell) screenRelaySettings(c *ui.Context, pal *palette, m *mesh.Manager) {
	f := &s.remote.screenRelay
	f.load(m)
	summary := tx("未启用")
	if f.invalid {
		summary = tx("请检查地址")
	} else if f.saved != "" {
		summary = tx("已配置")
	}
	s.collapsibleGroup(c, pal, "devices:screen-relay", tx("远程桌面高速中继"), summary, false, func() {
		prefBlock(c, pal, "devices:screen-relay-address", tx("专用中继地址"), tx("优先直连和打洞。需自行部署并授权这台 Mac。测试会向服务器发送本机公钥，不会投屏。清空后保存可停用。"), func() {
			ui.Column(c).Gap(8).MinWidth(0).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					before := f.input
					textField(c, pal, &f.input, btnS, true).Placeholder(tx("公网 IPv4:端口")).Grow(1).MinWidth(0).Shrink(1)
					if before != f.input {
						f.message = ""
					}
					addr := strings.TrimSpace(f.input)
					recent := addr == f.tested && time.Since(f.testedAt) < screenRelayCooldown
					if smallButton(c, btnSecondary, tx("测试连接")).Key("screen-relay:test").Disabled(f.busy || addr == "" || recent).Clicked() {
						s.testScreenRelay(m, addr)
					}
					if smallButton(c, btnPrimary, tx("保存")).Key("screen-relay:save").Disabled(f.busy || !f.invalid && addr == f.saved).Clicked() {
						f.save(m)
					}
				})
				message := f.message
				if f.busy {
					message = tx("正在检查高速中继…")
				} else if message == "" && f.invalid {
					message = tx("请检查地址")
				}
				if message != "" {
					ui.Text(c, message).FontSize(12).TextColor(c.Theme().TextMuted)
				}
			})
		})
	})
}

func (s *Shell) testScreenRelay(m *mesh.Manager, addr string) {
	f := &s.remote.screenRelay
	if !mesh.ValidScreenRelayAddress(addr) {
		f.message = tx("请填写公网 IPv4 和端口")
		return
	}
	f.busy = true
	go func() {
		err := m.TestScreenRelay(context.Background(), addr)
		s.post(func() {
			f.busy = false
			if strings.TrimSpace(f.input) != addr {
				return
			}
			if err != nil {
				f.message = tx("登记失败，请检查网络、端口、服务器公钥配置或是否已有连接")
				return
			}
			// Older relays keep a reservation for up to 15 seconds. Leave
			// room for a phone to connect right after a successful check.
			f.tested, f.testedAt = addr, time.Now()
			time.AfterFunc(screenRelayCooldown, func() { s.post(func() {}) })
			f.message = tx("本机登记成功，手机端连接仍需实测")
			if addr != f.saved {
				f.message = tx("本机登记成功，保存后生效")
			}
		})
	}()
}
