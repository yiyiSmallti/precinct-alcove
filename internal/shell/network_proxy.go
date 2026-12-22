package shell

import (
	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/netproxy"
)

type appProxyDraft struct {
	loaded            bool
	mode              int
	url, noProxy, err string
}

func (s *Shell) networkProxySettings(c *ui.Context, pal *palette) {
	settingsGroup(c, pal, tx("网络代理"), func() {
		s.networkProxyRows(c, pal)
	})
}

func (s *Shell) networkProxyRows(c *ui.Context, pal *palette) {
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
	prefRow(c, pal, tx("网络代理"), "", func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			segmentPick(c, pal, "proxy-mode", tx("网络代理模式"), &d.mode, tx("跟随系统"), tx("手动"), tx("不用代理"))
			if button(c, btnSecondary, tx("保存网络代理")).Clicked() {
				no := d.noProxy
				p := netproxy.Settings{Mode: []string{"", "manual", "off"}[d.mode], URL: d.url, NoProxy: &no}
				if err := p.Validate(); err != nil {
					d.err = tx(err.Error())
				} else {
					d.err = ""
					s.settings.NetworkProxy = p
					s.saveSettings(s.settings)
				}
			}
		})
	})
	if d.mode == 1 {
		prefRow(c, pal, tx("HTTP 代理"), "", func() {
			textField(c, pal, &d.url, btnM, true).Label(tx("代理地址")).Placeholder("http://127.0.0.1:7897").Grow(1)
		})
		prefRow(c, pal, tx("不走代理"), "", func() {
			textField(c, pal, &d.noProxy, btnM, true).Label(tx("不走代理列表")).Grow(1)
		})
	}
	if !s.isRemote() && s.App != nil {
		settingToggle(c, pal, tx("只用 HTTP/1.1"), tx("只用 HTTP/1.1"), tx("公司网络或代理经常断开连接时可以试试，不影响执行者自己的联网。重启 Alcove 后生效。"), s.more().HTTP1, func(on bool) {
			s.updateMore(func(o *app.MoreOptions) { o.HTTP1 = on })
		})
	}
	if d.err != "" {
		ui.Text(c, d.err).TextColor(c.Theme().Danger).FontSize(12).Padding(8, 16, 8)
	}
}
