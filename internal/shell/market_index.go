package shell

import (
	"context"
	"strings"

	"github.com/egoist/mygo/ui"
)

// marketIndexError reports whether the market page says the index could not
// be read because the index is newer than the installed market plugin knows
// (its schemaVersion). Other signature failures are left to show as they are.
func marketIndexError(page settingsPage) bool {
	for _, sec := range page.Sections {
		if indexReadFailed(sec.Description) {
			return true
		}
		for _, fd := range sec.Fields {
			if indexReadFailed(fd.Help) {
				return true
			}
		}
	}
	return false
}

// indexReadFailed reports whether s is the market's own note that it could
// not read the index as too new for it. Only the schemaVersion refusal says
// that; any other signature error is a different problem and stays as is.
func indexReadFailed(s string) bool {
	return strings.Contains(strings.ToLower(s), "unsupported index schemaversion")
}

// marketReadError is the market's own note that reading the index failed for
// a reason of its own (a signature it does not trust, a host it cannot
// reach), written into its 索引地址 help; "" when the last read went through.
// The schemaVersion refusal is not this: it has the friendly notice.
func marketReadError(page settingsPage) string {
	for _, sec := range page.Sections {
		if s := readErrorText(sec.Description); s != "" {
			return s
		}
		for _, fd := range sec.Fields {
			if s := readErrorText(fd.Help); s != "" {
				return s
			}
		}
	}
	return ""
}

// readErrorText is s when it is the market saying the index could not be
// read: it writes those in its own words, starting 索引.
func readErrorText(s string) string {
	if indexReadFailed(s) || !strings.HasPrefix(strings.TrimSpace(s), "索引") {
		return ""
	}
	return s
}

// withoutIndexError is sec with the market's raw index error cleared, since
// the friendly notice stands in its place.
func withoutIndexError(sec settingsSection) settingsSection {
	if indexReadFailed(sec.Description) {
		sec.Description = ""
	}
	if len(sec.Fields) == 0 {
		return sec
	}
	fields := make([]settingsField, len(sec.Fields))
	copy(fields, sec.Fields)
	for i := range fields {
		if indexReadFailed(fields[i].Help) {
			fields[i].Help = ""
		}
	}
	sec.Fields = fields
	return sec
}

// marketIndexNotice explains that the installed market plugin is too old to
// read the index. The market plugin ships with Alcove, so the way forward is
// to update Alcove, or to install a newer market plugin from a file.
func (s *Shell) marketIndexNotice(c *ui.Context, pal *palette) {
	t := c.Theme()
	canUpdate := s.Updater != nil && s.Updater.Enabled()
	cardBox(c, pal, cardPlain).Gap(8).Padding(12, 16).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icReload).Size(15, 15).TextColor(t.Accent)
			ui.Text(c, tx("市场插件版本太旧，读不了新版市场索引")).FontSize(13).FontWeight(600)
		})
		ui.Text(c, tx("市场插件随 Alcove 一起更新，请先更新 Alcove，或从文件安装更新的插件包。")).FontSize(12.5).TextColor(t.TextMuted).LineHeight(1.5)
		ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
			if canUpdate {
				if usableButton(c, btnPrimary, tx("检查 Alcove 更新"), true).Clicked() {
					s.checkUpdatesFromMarket()
				}
			}
			if usableButton(c, btnSecondary, tx("从文件安装…"), !s.planBusy).Clicked() && !s.planBusy {
				s.pickPlugin()
			}
			if s.planBusy {
				ui.Spinner(c)
			}
		})
	})
}

// checkUpdatesFromMarket opens the page updates live on and checks for one.
func (s *Shell) checkUpdatesFromMarket() {
	s.page, s.prefs.tab = PageSettings, tabOther
	if s.Updater != nil && s.Updater.Enabled() {
		go s.checkUpdates(context.Background())
	}
}
