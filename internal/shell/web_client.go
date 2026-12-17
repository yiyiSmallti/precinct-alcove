package shell

import (
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

func (s *Shell) webClientSettings(c *ui.Context, pal *palette) {
	settingsGroup(c, pal, "网页客户端", func() {
		info, on := s.App.WebClientInfo()
		prefRow(c, pal, "在本机和局域网提供网页", "仅本次运行有效。关闭后立即断开网页连接。", func() {
			enabled := on
			if toggle(c, &enabled).Changed() {
				s.remote.webError = ""
				if enabled {
					if err := s.App.StartWebClient(mesh.RoleReadOnly); err != nil {
						s.remote.webError = describe(err)
					}
				} else {
					s.App.StopWebClient()
				}
			}
		})
		if s.remote.webError != "" {
			errorNote(c, s.remote.webError)
		}
		if !on {
			return
		}
		role := "只读"
		if info.Role == mesh.RoleFull {
			role = "完全控制"
		}
		prefRow(c, pal, "网页权限 · "+role, "重新配对会断开旧连接。完全控制可执行命令、发送消息和审批。", func() {
			for _, opt := range []struct{ role, label string }{{mesh.RoleReadOnly, "生成只读码"}, {mesh.RoleFull, "生成完全控制码"}} {
				if smallButton(c, btnSecondary, opt.label).Clicked() {
					s.remote.webError = ""
					if err := s.App.StartWebClient(opt.role); err != nil {
						s.remote.webError = describe(err)
					}
				}
			}
		})
		for _, address := range info.Addresses {
			prefRow(c, pal, address, "", func() {
				if smallButton(c, btnGhost, "复制地址").Key(address).Clicked() {
					s.copyText(address)
				}
			})
		}
		prefRow(c, pal, "临时 HTTPS 证书", "登录前请在浏览器中核对证书的 SHA-256 指纹。", func() {
			if smallButton(c, btnGhost, "复制指纹").Clicked() {
				s.copyText(info.Fingerprint)
			}
		})
		ui.Text(c, info.Fingerprint).FontSize(12).TextColor(c.Theme().TextMuted).Selectable().Padding(4, 16)
		switch {
		case info.Connected:
			prefRow(c, pal, "网页已登录", "登录有效至 "+info.Until.Local().Format(time.DateTime), func() {
				if smallButton(c, btnSecondary, "断开并关闭").Clicked() {
					s.App.StopWebClient()
				}
			})
		case info.Code != "":
			prefRow(c, pal, "一次性配对码 · "+info.Code, "有效至 "+info.Until.Local().Format("15:04:05")+"，请勿转发。", func() {
				if smallButton(c, btnSecondary, "复制配对码").Clicked() {
					s.copyText(info.Code)
				}
			})
		default:
			ui.Text(c, "配对码已失效，请重新生成。").FontSize(13).TextColor(c.Theme().TextMuted).Padding(8, 16)
		}
	})
}
