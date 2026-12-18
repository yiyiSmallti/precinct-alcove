package shell

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/cliusage"
)

func (s *Shell) scanLogs() {
	u := &s.cli
	if u.scanning {
		return
	}
	u.scanning = true
	go func() {
		report, prices, err := s.App.CLIReport()
		s.post(func() {
			u.scanned, u.scanning = true, false
			if err != nil {
				s.notice = tx("读取价格表失败：") + describe(err)
				return
			}
			u.report, u.prices = report, prices
		})
	}()
}

func estimate(row cliusage.Row) string {
	if row.Tokens > 0 && row.Unpriced == row.Tokens {
		return tx("未计价")
	}
	text := fmt.Sprintf("$%.4f", row.USD)
	if row.Unpriced > 0 {
		text += tx(" · 部分未计价")
	}
	return text
}
func (s *Shell) costPage(c *ui.Context, pal *palette) {
	u := &s.cli
	if !u.scanned && !u.scanning {
		s.scanLogs()
	}
	if u.scanning {
		ui.Text(c, tx("正在统计本机日志…")).FontSize(13)
		return
	}
	rep := u.report
	settingsGroup(c, pal, tx("全部 CLI 用量"), func() {
		ui.Column(c).Padding(12, 4).Gap(8).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(12).Wrap().Children(func() {
				ui.Text(c, fmt.Sprintf("%d tokens", rep.Total.Tokens)).FontSize(17).FontWeight(600)
				ui.Text(c, tx("估算 ")+estimate(rep.Total)).FontSize(15).FontFeatures("tnum").
					Tooltip(tx("读取本机 Claude Code 和 Codex 日志，包含归档会话。按当前单价估算美元费用，与任务用量可能重叠，实际账单以服务商为准。"))
				if smallButton(c, btnSecondary, tx("重新读取")).Clicked() {
					s.scanLogs()
				}
			})
			ui.Text(c, tokenBreakdown(rep.Total)).FontSize(12).TextColor(pal.subtle)
			if rep.Total.Unpriced > 0 {
				ui.Text(c, txn("缺少单价的 %d 个 token 未计入费用", int(rep.Total.Unpriced))).FontSize(12)
			}
			if rep.Skipped > 0 {
				ui.Text(c, txn("跳过 %d 处无法读取的日志或记录", rep.Skipped)).FontSize(12)
			}
		})
	})
	s.collapsibleGroup(c, pal, "cli-prices", tx("更新单价"), tx("美元 / 百万 token"), false, func() {
		prefRow(c, pal, tx("模型 ID"), "", func() {
			textField(c, pal, &u.priceModel, btnM, true).Grow(1).Label(tx("计价模型"))
			if smallUsableButton(c, btnGhost, tx("读取单价"), strings.TrimSpace(u.priceModel) != "").Clicked() {
				s.fillPrice(u.priceModel)
			}
		})
		for i, label := range []string{"输入", "输出", "缓存读取", "缓存写入", "一小时写入"} {
			label := tx(label)
			prefRow(c, pal, label, "", func() {
				textField(c, pal, &u.priceFields[i], btnM, true).Grow(1).Label(fmt.Sprintf(tx("%s单价"), label)).Placeholder(tx("美元 / 百万 token"))
			})
		}
		ui.Row(c).Padding(12, 4).Gap(8).AlignItems(ui.Center).Children(func() {
			if smallButton(c, btnPrimary, tx("保存并重新估算")).Tooltip(tx("自定义单价覆盖该模型所有上下文长度")).Clicked() {
				s.savePrice()
			}
		})
	})
	if rep.Total.Tokens == 0 {
		ui.Text(c, tx("未找到可统计的 CLI 记录")).FontSize(13)
		return
	}
	ui.Row(c).Children(func() {
		if segmentPick(c, pal, "cli-breakdown", tx("统计维度"), &u.group, tx("按模型"), tx("按项目"), tx("按会话")) {
			u.limit = 0
		}
	})
	rows := [][]cliusage.Row{rep.Models, rep.Projects, rep.Sessions}[u.group]
	settingsGroup(c, pal, tx("用量与估算费用"), func() {
		end := min(len(rows), u.limit+30)
		for _, row := range rows[:end] {
			ui.Row(c).Key(row.Name).Padding(12, 4).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).AlignItems(ui.Center).Gap(12).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
					ui.Text(c, row.Name).FontSize(13).SingleLine().Ellipsis("…").Tooltip(row.Name).Selectable()
					ui.Text(c, tokenBreakdown(row)).FontSize(12).TextColor(pal.subtle)
				})
				ui.Column(c).AlignItems(ui.End).Gap(4).Children(func() {
					ui.Text(c, fmt.Sprintf("%d tokens", row.Tokens)).FontSize(13).FontWeight(600).FontFeatures("tnum")
					ui.Text(c, estimate(row)).FontSize(12).FontFeatures("tnum").TextColor(pal.subtle)
				})
				if u.group == 0 && smallButton(c, btnGhost, tx("单价")).Clicked() {
					s.fillPrice(row.Name)
					s.setSectionOpen("cli-prices", true)
				}
			})
		}
		if end < len(rows) && smallButton(c, btnGhost, tx("显示更多")).Clicked() {
			u.limit += 30
		}
	})
}

func tokenBreakdown(row cliusage.Row) string {
	return fmt.Sprintf(tx("输入 %d · 输出 %d · 缓存读 %d · 写 %d"), row.Input, row.Output, row.Read, row.Write)
}

func (s *Shell) fillPrice(model string) {
	u := &s.cli
	u.priceModel = model
	r, ok := u.prices.Lookup(model, 0)
	u.priceFields = [5]string{}
	if !ok {
		s.notice = tx("没有这个模型的单价，请自己填写")
		return
	}
	for i, val := range []float64{r.Input, r.Output, r.Read, r.Write, r.Hour} {
		u.priceFields[i] = strconv.FormatFloat(val, 'f', -1, 64)
	}
}
func (s *Shell) savePrice() {
	u := &s.cli
	var vals [5]float64
	for i, str := range u.priceFields {
		if strings.TrimSpace(str) == "" && i > 1 {
			continue
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(str), 64)
		if err != nil {
			s.notice = tx("请输入有效的单价")
			return
		}
		vals[i] = v
	}
	rates := cliusage.Rates{Input: vals[0], Output: vals[1], Read: vals[2], Write: vals[3], Hour: vals[4]}
	model := u.priceModel
	u.scanning = true
	go func() {
		err := cliusage.SetPrice(s.App.CLIPrices(), model, rates)
		s.post(func() {
			u.scanning = false
			if err != nil {
				s.notice = tx("无法更新价格表：") + describe(err)
				return
			}
			s.setSectionOpen("cli-prices", false)
			s.scanLogs()
		})
	}()
}
