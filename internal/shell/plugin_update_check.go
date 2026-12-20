package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

// The market acknowledges refresh before fetching and verifying its index.
// Only the next completed market page update finishes the check. Its bytes
// can be identical to the old page (the timestamp has minute precision).
type pluginUpdateCheck struct {
	timer *time.Timer
	err   string
}

func (p *pluginUpdateCheck) running() bool { return p != nil && p.timer != nil }

func (p *pluginUpdateCheck) finish(err string) {
	if p.running() {
		p.timer.Stop()
		p.timer, p.err = nil, err
	}
}

func marketReading(page settingsPage) bool {
	for _, sec := range page.Sections {
		for _, fd := range sec.Fields {
			if fd.ID == "index" && strings.Contains(fd.Help, "正在读取") {
				return true
			}
		}
	}
	return false
}

func (s *Shell) checkPluginUpdates() {
	if s.pluginCheck.running() {
		return
	}
	check := &pluginUpdateCheck{}
	s.pluginCheck = check
	check.timer = time.AfterFunc(time.Minute, func() {
		s.post(func() { check.finish(tx("检查更新超时，请重试")) })
	})
	calls := s.calls()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
		defer cancel()
		// Do not submit the form: refresh with values.index would save an
		// unfinished edit and silently change the trusted market source.
		if err := calls.UIAction(ctx, marketPlugin, "market", "refresh", json.RawMessage("{}")); err != nil {
			s.post(func() { check.finish(fmt.Sprintf(tx("无法检查插件更新，%s"), describe(err))) })
		}
	}()
}

func (s *Shell) pluginCheckButton(c *ui.Context, f *settingsForm) {
	checking := s.pluginCheck.running() || (f != nil && marketReading(f.page) && (s.pluginCheck == nil || s.pluginCheck.err == ""))
	enabled := f != nil && !checking && !f.busy && !s.planBusy && s.plan == nil
	label := tx("检查更新")
	if checking {
		label = tx("正在检查…")
	}
	b := usableButton(c, btnSecondary, label, enabled)
	if f == nil {
		b.Tooltip(tx("插件市场启动后即可检查更新"))
	}
	if b.Clicked() && enabled {
		if s.page == PagePlugins && s.pluginFilter == 2 {
			s.pluginFilter = 0
		}
		f.err = ""
		s.checkPluginUpdates()
	}
}

// Prefer the market's failure over a cached update or an all-clear.
func (s *Shell) pluginCheckMessage(f *settingsForm, name string) (message, action string, failed bool) {
	check := s.pluginCheck
	if f == nil || check.running() || (name == "" && check == nil) {
		return
	}
	if check != nil && check.err != "" {
		return check.err, "", true
	}
	if marketReading(f.page) {
		return
	}
	if marketIndexError(f.page) || indexReadFailed(f.err) {
		if name == "" {
			return
		} // The list already has a dedicated notice.
		return tx("请先更新 Alcove，再检查插件更新"), "", true
	}
	if f.err != "" {
		return f.err, "", true
	}
	for _, sec := range f.page.Sections {
		if sec.Display != "card" && (strings.HasPrefix(sec.Description, "读取失败") || strings.HasPrefix(sec.Description, "还没有设置索引地址")) {
			return sec.Description, "", true
		}
	}
	if reason := marketReadError(f.page); reason != "" {
		return reason, "", true
	}
	if name != "" {
		message, action = pluginUpdateOffer(f.page, name, check != nil)
		return
	}
	groups := marketGroups(marketPlugin, "market", f.page.Sections, marketCards(f.page))
	if n := len(groups[0].cards); n > 0 {
		return txn("检查完成，%d 个插件可更新", n), "", false
	}
	return tx("检查完成，未发现可用更新"), "", false
}

// withAction keeps the 更新 button in the row; a page that already shows
// it beside the version (a plugin's own page) takes the message alone.
func (s *Shell) pluginCheckResult(c *ui.Context, f *settingsForm, name string, withAction bool) {
	message, action, failed := s.pluginCheckMessage(f, name)
	if !withAction {
		action = ""
	}
	if message == "" {
		return
	}
	color := c.Theme().TextMuted
	if failed {
		color = c.Theme().Danger
	}
	row := ui.Row(c).Key("plugin-check-result").Gap(8).AlignItems(ui.Center)
	if name != "" {
		row.Padding(0, 16, 12)
	}
	row.Children(func() {
		ui.Text(c, message).FontSize(12.5).TextColor(color).Grow(1).MinWidth(0).Selectable()
		if action != "" {
			enabled := !f.busy && !s.planBusy && s.plan == nil && !s.busy[name]
			if usableButton(c, btnPrimary, tx("更新"), enabled).Clicked() && enabled {
				s.submit(marketPlugin, "market", f, action)
			}
		}
	})
}

// latestVersion is the build a market card's facts say is the newest
// (最新 0.1.1 · 已安装 0.1.0).
var latestVersion = regexp.MustCompile(`最新\s*v?([0-9][0-9A-Za-z.+-]*)`)

// Reuse the market's own update action and the existing install confirmation.
// A plugin installed from a file may have no matching market entry.
func pluginUpdateOffer(page settingsPage, name string, checked bool) (string, string) {
	for _, sec := range page.Sections {
		if sec.Display != "card" || marketCardPackage(marketPlugin, "market", sec.Caption) != name {
			continue
		}
		_, facts, _ := strings.Cut(sec.Caption, "\n")
		for _, fd := range sec.Fields {
			if fd.Type == "button" && fd.Label == "更新" && (fd.ID == "install:"+name || fd.ID == "update:"+name) {
				if facts == "" {
					facts = tx("有新版本可用")
				}
				return facts, fd.ID
			}
		}
		if checked || strings.Contains(facts, "正在下载") {
			if strings.Contains(facts, "需要更新 Alcove") || strings.Contains(facts, "\n") {
				return facts, ""
			}
			if strings.Contains(facts, "已安装") {
				return tx("未发现可用更新"), ""
			}
		}
		break
	}
	if checked {
		return tx("当前插件市场未收录此插件"), ""
	}
	return "", ""
}
