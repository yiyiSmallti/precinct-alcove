package shell

import (
	"strconv"

	"github.com/egoist/mygo/ui"
)

func limitLabel(n int) string {
	if n == 0 {
		return "不限"
	}
	return strconv.Itoa(n)
}

func (s *Shell) schedulerSettings(c *ui.Context, pal *palette) {
	db, err := s.App.Scheduler()
	if err != nil {
		settingsGroup(c, pal, "任务并发", func() { ui.Text(c, "无法读取调度日志："+describe(err)).TextColor(pal.subtle) })
		return
	}
	limits := db.Limits()
	backup := s.App.SchedulerSalvaged()
	s.collapsibleGroup(c, pal, "other:scheduler", "任务并发", "全局 · "+limitLabel(limits.Global), backup != "", func() {
		if backup != "" {
			ui.Text(c, "排队记录有损坏，坏掉之后的部分没有恢复。原文件保存在 "+backup).FontSize(12).TextColor(c.Theme().Danger).Padding(12, 16).Selectable()
		}
		for _, row := range []struct {
			label, hint string
			value       *int
		}{
			{"全局", "调低上限不会中断正在运行的任务", &limits.Global},
			{"每台设备", "", &limits.Device},
			{"每个工作区", "", &limits.Workspace},
			{"每种执行者", "", &limits.Executor},
			{"每个 Bot", "同时遵守 Bot 自己的并发限制", &limits.Bot},
		} {
			prefRow(c, pal, row.label, row.hint, func() {
				b := smallButton(c, btnSecondary, limitLabel(*row.value)).Label(row.label + "并发上限")
				b.PopoverMenuButton(func(m *ui.Menu) {
					for _, n := range []int{0, 1, 2, 3, 4, 5, 6, 8, 10, 12, 16, 24, 32, 64} {
						if m.Item(limitLabel(n)).Radio(n == *row.value).Chosen() && *row.value != n {
							*row.value = n
							if err := s.App.SetSchedulerLimits(limits); err != nil {
								s.notice = "保存并发上限失败：" + describe(err)
							}
						}
					}
				})
			})
		}
	})
}
