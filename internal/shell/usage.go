package shell

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

// The settings' 用量 page: what the sessions recorded as they ran — tokens
// by day, this month's and all-time totals, and where the tokens went, by
// workspace. It counts only what a reply carried (events.Usage, kept in each
// task's transcript), so a block with nothing recorded is not drawn and no
// number is made up. Alcove keeps no price, so no cost is shown.

// usageState is the usage page's own state: the report last read, when, and
// whether a read is under way.
type usageState struct {
	report  app.UsageReport
	loaded  bool
	loading bool
	at      time.Time
}

// usageEvery is how old the report may be before the page reads it again.
const usageEvery = 30 * time.Second

// usageSettings is the 用量 tab.
func (s *Shell) usageSettings(c *ui.Context, pal *palette) {
	if s.usageTabs(c, pal) {
		return
	}
	s.refreshUsage()
	t := c.Theme()
	if !s.usage.loaded {
		ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Spinner(c).Size(14, 14).TextColor(t.TextMuted)
				ui.Text(c, tx("正在统计用量…")).FontSize(12.5).TextColor(t.TextMuted)
			})
		})
		return
	}
	rep := s.usage.report
	if rep.Total.Total == 0 {
		emptyState(c, icChart, pal.done, tx("还没有用量记录"), tx("任务跑过、模型回复之后，这里按天记下用掉的 token，按工作区排行。"), nil)
		return
	}
	s.usageHead(c, pal, rep)
	if len(rep.Days) > 0 {
		settingsGroup(c, pal, tx("按天的 token"), func() {
			usageTrend(c, pal, rep.Days)
		})
	}
	if len(rep.Workspaces) > 0 {
		settingsGroup(c, pal, tx("按工作区排行"), func() {
			usageRanking(c, pal, rep)
		})
	}
	ui.Row(c).Padding(4, 2).Children(func() {
		if smallButton(c, btnGhost, tx("重新统计")).Clicked() {
			s.usage.loaded = false
			s.refreshUsage()
		}
	})
}

// usageHead is the month's total and the all-time total beside it.
func (s *Shell) usageHead(c *ui.Context, pal *palette, rep app.UsageReport) {
	t := c.Theme()
	num := func(label, value, sub string) {
		ui.Column(c).Gap(2).Children(func() {
			ui.Text(c, label).FontSize(12.5).TextColor(t.TextMuted)
			ui.Text(c, value).FontSize(22).FontWeight(600).FontFeatures("tnum")
			ui.Text(c, sub).FontSize(12).TextColor(t.TextMuted).FontFeatures("tnum")
		})
	}
	settingsGroup(c, pal, tx("本月合计"), func() {
		ui.Row(c).Padding(12, 4).Gap(32).Wrap().AlignItems(ui.Start).Children(func() {
			num(tx("这个月"), tokens(rep.Month.Total)+" tokens", txn("%d 次回复", rep.Month.Replies))
			ui.Box(c).Width(1).Height(54).Background(pal.hairline).Shrink(0)
			num(tx("全部"), tokens(rep.Total.Total)+" tokens", txn("%d 次回复", rep.Total.Replies))
		})
	})
}

// usageTrend is the daily bars: each day's tokens against the busiest day,
// with the day under each bar.
func usageTrend(c *ui.Context, pal *palette, days []app.UsageDay) {
	t := c.Theme()
	const plotH float32 = 120
	maxT := 1
	for _, d := range days {
		if d.Total > maxT {
			maxT = d.Total
		}
	}
	shown := days
	if len(shown) > 30 {
		shown = shown[len(shown)-30:]
	}
	ui.Column(c).Padding(12, 4, 8).Children(func() {
		ui.Row(c).AlignItems(ui.End).Gap(4).Height(plotH).Children(func() {
			for _, d := range shown {
				d := d
				frac := float32(d.Total) / float32(maxT)
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Height(plotH).Justify(ui.End).Children(func() {
					ui.Box(c).Grow(1).Height(plotH).Tooltip(fmt.Sprintf("%s · %s tokens", d.Day, tokens(d.Total))).
						Draw(func(p *ui.Painter, r ui.Rect) {
							bh := r.H * frac
							if bh < 2 {
								bh = 2
							}
							w := min(r.W-2, 18)
							if w < 3 {
								w = r.W
							}
							x := r.X + (r.W-w)/2
							p.Fill(ui.Rect{X: x, Y: r.Y + r.H - bh, W: w, H: bh}, t.Accent, 3)
						})
				})
			}
		})
		ui.Row(c).AlignItems(ui.Center).Gap(4).Padding(4, 0, 0).Children(func() {
			// A month of bars leaves no room for a date under each: a label
			// then stands at the first of a few days.
			step := (len(shown) + 7) / 8
			for i := 0; i < len(shown); i += step {
				n := min(step, len(shown)-i)
				cell := ui.Column(c).Grow(float32(n)).Basis(0).MinWidth(0)
				if step == 1 {
					cell.AlignItems(ui.Center)
				}
				cell.Children(func() {
					if 2*n >= step {
						ui.Text(c, shown[i].Day[5:]).FontSize(10.5).TextColor(pal.subtle).FontFeatures("tnum").SingleLine()
					}
				})
			}
		})
	})
}

// usageRanking is the tokens by workspace, busiest first, each against the
// busiest.
func usageRanking(c *ui.Context, pal *palette, rep app.UsageReport) {
	t := c.Theme()
	maxT := rep.Workspaces[0].Total
	if maxT <= 0 {
		maxT = 1
	}
	for i, w := range rep.Workspaces {
		w := w
		frac := float32(w.Total) / float32(maxT)
		ui.Row(c).Padding(12, 4).Gap(12).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			ui.Text(c, fmt.Sprint(i+1)).FontSize(12).TextColor(pal.subtle).FontFeatures("tnum").Width(18).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				ui.Text(c, w.Name).FontSize(13).FontWeight(500).SingleLine().Ellipsis("…")
				shareBar(c, pal, frac, t.Accent)
			})
			ui.Column(c).Width(88).Shrink(0).AlignItems(ui.End).Children(func() {
				ui.Text(c, tokens(w.Total)).FontSize(13).FontWeight(600).FontFeatures("tnum")
				ui.Text(c, txn("%d 次回复", w.Replies)).FontSize(11).TextColor(t.TextMuted).FontFeatures("tnum")
			})
		})
	}
}

// refreshUsage reads the usage report again when the page has none yet or its
// last is old, off the UI thread.
func (s *Shell) refreshUsage() {
	if s.App == nil || s.usage.loading {
		return
	}
	if s.usage.loaded && s.usage.at.Add(usageEvery).After(time.Now()) {
		return
	}
	s.usage.loading = true
	go func() {
		rep := s.App.UsageReport()
		s.post(func() {
			s.usage.report, s.usage.loaded, s.usage.loading, s.usage.at = rep, true, false, time.Now()
		})
	}()
}
