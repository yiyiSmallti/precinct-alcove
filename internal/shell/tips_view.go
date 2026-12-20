package shell

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

type tipsUI struct {
	active  bool
	lastID  string
	stepIdx int
}

func (s *Shell) currentTipScope() string {
	switch {
	case s.page == PageTasks:
		return "tasks"
	case s.page == PagePlugins:
		return "plugins"
	case s.page == PageSettings && s.prefs.tab == tabOther:
		return "settings-other"
	case strings.HasPrefix(s.page, pageWS):
		v := s.view(strings.TrimPrefix(s.page, pageWS))
		if v == nil {
			return ""
		}
		if v.current == "" {
			return "workspace-home"
		}
		return "conversation"
	default:
		return ""
	}
}

// tipKeys writes the shortcuts in a tip's words as this platform does.
var tipKeys = strings.NewReplacer("{K}", keyHint("K", false), "{J}", keyHint("J", false),
	"{⇧D}", keyHint("D", true), "{⇧B}", keyHint("B", true))

// contextualTipBanner is the tip of the page, over it, until the user has
// seen it.
func (s *Shell) contextualTipBanner(c *ui.Context, pal *palette) {
	if !s.tips.active || s.guidanceDialogOpen() || s.palette.open || s.diff != nil {
		return
	}
	scope := s.currentTipScope()
	tip := app.MatchContextualTip(scope, s.deviceSettings().Tips)
	if tip == nil || len(tip.Steps) == 0 {
		return
	}
	if s.tips.lastID != tip.ID {
		s.tips.lastID = tip.ID
		s.tips.stepIdx = 0
	}
	idx := min(max(s.tips.stepIdx, 0), len(tip.Steps)-1)
	step := tip.Steps[idx]
	t := c.Theme()

	ui.Row(c).Key("contextual-tip:"+tip.ID).Padding(8, 12, 8, 16).Gap(8).AlignItems(ui.Center).
		Background(t.Accent.Alpha(0.08).Over(pal.content)).
		BorderWidth(0, 0, 1, 0).BorderColor(t.Accent.Alpha(0.18)).Children(func() {
		ui.Icon(c, icBulb).Size(15, 15).TextColor(t.Accent).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx(step.Title)).FontSize(12.5).FontWeight(600).TextColor(t.Text)
				if len(tip.Steps) > 1 {
					ui.Text(c, fmt.Sprintf("%d/%d", idx+1, len(tip.Steps))).FontSize(11.5).FontFeatures("tnum").TextColor(t.TextMuted)
				}
			})
			ui.Text(c, tipKeys.Replace(tx(step.Body))).FontSize(12).TextColor(t.TextMuted)
		})
		if idx+1 < len(tip.Steps) {
			if smallButton(c, btnSecondary, tx("下一条")).Clicked() {
				s.tips.stepIdx = idx + 1
			}
		} else {
			if smallButton(c, btnSecondary, tx("知道了")).Clicked() {
				s.dismissTip(tip.ID)
			}
		}
		if smallButton(c, btnGhost, tx("不再提示")).Tooltip(tx("关掉所有情境提示，可以在 设置 › 通用 里再打开")).Clicked() {
			s.setTipsDisabled(true)
		}
	})
}
