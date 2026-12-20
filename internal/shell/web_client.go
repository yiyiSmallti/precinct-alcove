package shell

import (
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

func (s *Shell) webClientSettings(c *ui.Context, pal *palette) {
	settingsGroup(c, pal, tx("网页客户端"), func() {
		info, on := s.App.WebClientInfo()
		prefRow(c, pal, tx("在本机和局域网提供网页"), "", func() {
			enabled := on
			if toggle(c, &enabled).Label(tx("在本机和局域网提供网页")).Changed() {
				s.remote.webError = ""
				if enabled {
					if err := s.App.StartWebClient(mesh.RoleReadOnly); err != nil {
						s.remote.webError = describe(err)
					}
				} else if info.Connected {
					s.ask = &askBox{
						title: tx("关闭网页访问？"),
						body:  tx("已登录的网页会立即断开，再用时要重新配对。"),
						ok:    tx("断开并关闭"),
						run:   s.App.StopWebClient,
					}
				} else {
					s.App.StopWebClient()
				}
			}
		}).Tooltip(tx("仅本次运行有效。"))
		if s.remote.webError != "" {
			errorNote(c, s.remote.webError)
		}
		if !on {
			return
		}
		role := tx("只读")
		if info.Role == mesh.RoleFull {
			role = tx("完全控制")
		}
		prefRow(c, pal, tx("网页权限 · ")+role, "", func() {
			for _, opt := range []struct{ role, label string }{{mesh.RoleReadOnly, tx("生成只读码")}, {mesh.RoleFull, tx("生成完全控制码")}} {
				if smallButton(c, btnSecondary, opt.label).Clicked() {
					s.askWebCode(opt.role, info.Connected)
				}
			}
		})
		for _, address := range info.Addresses {
			prefRow(c, pal, address, "", func() {
				if smallButton(c, btnGhost, tx("复制地址")).Key(address).Clicked() {
					s.copyText(address)
				}
			})
		}
		prefRow(c, pal, tx("临时 HTTPS 证书"), "", func() {
			if smallButton(c, btnGhost, tx("复制指纹")).Tooltip(tx("登录前请在浏览器中核对证书的 SHA-256 指纹。")).Clicked() {
				s.copyText(info.Fingerprint)
			}
		})
		ui.Text(c, info.Fingerprint).FontSize(12).TextColor(c.Theme().TextMuted).Selectable().Padding(4, 0)
		switch {
		case info.Connected:
			prefRow(c, pal, tx("网页已登录"), tx("登录有效至 ")+info.Until.Local().Format(time.DateTime), func() {
				if smallButton(c, btnSecondary, tx("断开并关闭")).Clicked() {
					s.App.StopWebClient()
				}
			})
		case info.Code != "":
			prefRow(c, pal, tx("一次性配对码 · ")+info.Code, tx("有效至 ")+info.Until.Local().Format("15:04:05")+tx("，请勿转发。"), func() {
				if smallButton(c, btnSecondary, tx("复制配对码")).Clicked() {
					s.copyText(info.Code)
				}
			})
		default:
			ui.Text(c, tx("配对码已失效，请重新生成。")).FontSize(13).TextColor(c.Theme().TextMuted).Padding(8, 0)
		}
	})
}

// askWebCode makes a new pairing code for role. It asks first where the code
// gives a page full control, or where making it drops the page now signed in.
func (s *Shell) askWebCode(role string, connected bool) {
	run := func() {
		s.remote.webError = ""
		if err := s.App.StartWebClient(role); err != nil {
			s.remote.webError = describe(err)
		}
	}
	title, body := tx("重新生成配对码？"), ""
	if role == mesh.RoleFull {
		title, body = tx("生成完全控制的配对码？"), tx("用它登录的网页可以执行命令、发送消息和审批。")
	}
	if connected {
		body += tx("现在已登录的网页会立即断开。")
	}
	if body == "" {
		run()
		return
	}
	s.ask = &askBox{title: title, body: body, ok: tx("生成"), run: run}
}
