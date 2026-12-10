package shell

import (
	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/netproxy"
)

type appProxyDraft struct {
	loaded            bool
	mode              int
	url, noProxy, err string
}

func (s *Shell) networkProxySettings(c *ui.Context, pal *palette) {
	d := &s.prefs.proxyDraft
	if !d.loaded {
		p := s.settings.NetworkProxy
		d.loaded, d.url, d.noProxy = true, p.URL, netproxy.DefaultNoProxy
		if p.NoProxy != nil {
			d.noProxy = *p.NoProxy
		}
		switch p.Mode {
		case "manual":
			d.mode = 1
		case "off":
			d.mode = 2
		}
	}
	settingsGroup(c, pal, "网络代理", func() {
		prefRow(c, pal, "代理模式", "用于之后启动的托管运行时，个人与组织工作区相同。本机模式沿用自己的环境。", func() {
			ui.Segmented(c, &d.mode, "跟随系统", "手动", "不用代理").Label("网络代理模式")
		})
		if d.mode == 1 {
			prefRow(c, pal, "HTTP 代理", "仅支持 http://host:port；可包含用户名和密码。", func() {
				textField(c, pal, &d.url, btnM, true).Label("代理地址").Placeholder("http://127.0.0.1:7897").Grow(1)
			})
			prefRow(c, pal, "不走代理", "用逗号分隔主机或域名；留空表示没有例外。", func() {
				textField(c, pal, &d.noProxy, btnM, true).Label("不走代理列表").Grow(1)
			})
		}
		prefRow(c, pal, "保存", "跟随系统不执行 PAC；TUN 模式可手动填写代理监听地址。", func() {
			ui.Column(c).Gap(6).Children(func() {
				if button(c, btnSecondary, "保存网络代理").Clicked() {
					no := d.noProxy
					p := netproxy.Settings{Mode: []string{"", "manual", "off"}[d.mode], URL: d.url, NoProxy: &no}
					if err := p.Validate(); err != nil {
						d.err = err.Error()
					} else {
						d.err = ""
						s.settings.NetworkProxy = p
						s.saveSettings(s.settings)
					}
				}
				if d.err != "" {
					ui.Text(c, d.err).TextColor(c.Theme().Danger).FontSize(12)
				}
			})
		})
	})
}
