package shell

// 一个状态卡模板 (queue-r6-details 1)：任务停下来的时候，屏幕上只有这一张卡——
// 图标、标题、一句说明、唯一一个主操作（必要时一个次要操作）。出错、执行环境
// 不在了、用户自己停下，都用它，一屏不会同时有两张。

import (
	"github.com/egoist/mygo/ui"
)

// statusCardSpec is what one state of a task says: a mark and its ink, what
// happened, one sentence about it, the way out (one main action, and quieter
// ones beside it), and—behind 详情—the service's own words.
type statusCardSpec struct {
	Icon       *ui.SVG
	Ink        ui.Color // the mark's ink; zero for the page's muted one
	Tint       ui.Color // the accent down the card's edge; zero for none
	Title      string
	Note       string
	Main       string // the one main action's words ("" for none)
	MainOn     func()
	MainUsable bool // false: the action shows, and takes no press
	Second     string
	SecondOn   func()
	Third      string // a way round it, beside the second (换模型 by 重试)
	ThirdOn    func()
	Raw        string // the raw error, kept for 详情
}

// statusCard draws a state of a task: the one card every state that stops a
// task speaks through, so a screen never shows two of them at once.
func (s *Shell) statusCard(c *ui.Context, pal *palette, key string, sp statusCardSpec) {
	t := c.Theme()
	ink := sp.Ink
	if ink == (ui.Color{}) {
		ink = t.TextMuted
	}
	if s.errFolds == nil {
		s.errFolds = map[string]bool{}
	}
	fold := s.errFolds[key]
	// The card stays the sheet's own paper in both themes, its words on
	// it as legible as anywhere; the alarm is the mark and a rule of the
	// tone down its left edge.
	box := cardBox(c, pal, cardPlain).Key(key).Gap(8).Padding(12, 16)
	if sp.Tint.A > 0 {
		box.Clip()
	}
	box.Children(func() {
		if sp.Tint.A > 0 {
			ui.Box(c).Absolute().Left(0).Top(0).Bottom(0).Width(3).Background(sp.Tint)
		}
		ui.Row(c).Gap(8).AlignItems(ui.Start).Children(func() {
			slipMark(c, ink.Alpha(0.14), func() { ui.Icon(c, sp.Icon).Size(14, 14).TextColor(ink) })
			ui.Column(c).Gap(2).Grow(1).MinWidth(0).Children(func() {
				ui.Text(c, sp.Title).FontSize(13.5).Bold().Selectable()
				if sp.Note != "" {
					ui.Text(c, sp.Note).FontSize(12.5).LineHeight(1.55).TextColor(t.TextMuted).Selectable()
				}
				if fold && sp.Raw != "" {
					ui.Text(c, sp.Raw).FontSize(11.5).Font(pal.mono).TextColor(t.TextMuted).Selectable().
						Padding(4, 8).Background(pal.code)
				}
			})
		})
		ui.Row(c).Gap(8).Wrap().Children(func() {
			if sp.Main != "" {
				if usableButton(c, btnPrimary, sp.Main, sp.MainUsable).Key(key+":main").Clicked() && sp.MainUsable && sp.MainOn != nil {
					sp.MainOn()
				}
			}
			if sp.Second != "" {
				if button(c, btnSecondary, sp.Second).Key(key+":second").Clicked() && sp.SecondOn != nil {
					sp.SecondOn()
				}
			}
			if sp.Third != "" {
				if button(c, btnSecondary, sp.Third).Key(key+":third").Clicked() && sp.ThirdOn != nil {
					sp.ThirdOn()
				}
			}
			if sp.Raw != "" {
				label := tx("详情")
				if fold {
					label = tx("收起详情")
				}
				if detailsButton(c, label, fold).Key(key + ":fold").Clicked() {
					s.errFolds[key] = !fold
				}
			}
		})
	})
}
