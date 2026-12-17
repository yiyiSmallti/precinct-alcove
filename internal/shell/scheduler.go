package shell

import (
	"fmt"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
)

// schedulerUI is the limits chosen here that are not on disk yet; nil when
// there are none. Guarded by Shell.mu.
type schedulerUI struct {
	limitsWanted *sched.Limits
	limitsSaving bool
}

// setLimits shows limits at once and writes them in the background: the
// window must not wait for the disk. Choices made meanwhile go after it, the
// newest only.
func (s *Shell) setLimits(limits sched.Limits) {
	s.limitsWanted = &limits
	if s.limitsSaving {
		return
	}
	s.limitsSaving = true
	go s.saveLimits(limits)
}

func (s *Shell) saveLimits(limits sched.Limits) {
	err := s.App.SetSchedulerLimits(limits)
	s.post(func() {
		if next := s.limitsWanted; err == nil && next != nil && *next != limits {
			go s.saveLimits(*next)
			return
		}
		s.limitsWanted, s.limitsSaving = nil, false
		if err != nil {
			s.notice = tx("保存并发上限失败：") + describe(err)
		}
	})
}

func limitLabel(n int) string {
	if n == 0 {
		return tx("不限")
	}
	return strconv.Itoa(n)
}

func timeoutLabel(d time.Duration) string {
	switch {
	case d == 0:
		return tx("不限")
	case d%time.Hour == 0:
		return fmt.Sprintf(tx("%d 小时"), d/time.Hour)
	}
	return fmt.Sprintf(tx("%d 分钟"), d/time.Minute)
}

func (s *Shell) schedulerSettings(c *ui.Context, pal *palette) {
	warn := func(text string) {
		ui.Text(c, text).FontSize(12).TextColor(c.Theme().Danger).Padding(12, 16).Selectable()
	}
	db, err := s.App.Scheduler()
	if err != nil {
		settingsGroup(c, pal, tx("任务并发"), func() {
			warn(tx("打不开调度日志，派卡和插件任务先停着，每隔几秒会再试一次：") + describe(err))
		})
		return
	}
	limits := db.Limits()
	if s.limitsWanted != nil {
		limits = *s.limitsWanted
	}
	backup, fault := s.App.SchedulerSalvaged(), db.Fault()
	s.collapsibleGroup(c, pal, "other:scheduler", tx("任务并发"), fmt.Sprintf(tx("全局 · %s"), limitLabel(limits.Global)), backup != "" || fault != nil, func() {
		if fault != nil {
			warn(tx("排队记录写不进磁盘，新任务先不启动，恢复后自动继续：") + describe(fault))
		}
		if backup != "" {
			warn(tx("排队记录有损坏，坏掉之后的部分没有恢复。原文件保存在 ") + backup)
		}
		for _, row := range []struct {
			label, hint string
			value       *int
		}{
			{tx("全局"), tx("调低上限不会中断正在运行的任务"), &limits.Global},
			{tx("每台设备"), "", &limits.Device},
			{tx("每个工作区"), "", &limits.Workspace},
			{tx("每种执行者"), "", &limits.Executor},
			{tx("每个 Bot"), tx("同时遵守 Bot 自己的并发限制"), &limits.Bot},
		} {
			prefRow(c, pal, row.label, row.hint, func() {
				b := smallButton(c, btnSecondary, limitLabel(*row.value)).Label(fmt.Sprintf(tx("%s并发上限"), row.label))
				b.PopoverMenuButton(func(m *ui.Menu) {
					for _, n := range []int{0, 1, 2, 3, 4, 5, 6, 8, 10, 12, 16, 24, 32, 64} {
						if m.Item(limitLabel(n)).Radio(n == *row.value).Chosen() && *row.value != n {
							*row.value = n
							s.setLimits(limits)
						}
					}
				})
			})
		}
		prefRow(c, pal, tx("单轮时长"), tx("插件和 Bot 的会话一轮超过就停下，等你回答的时间不算；对之后的新任务生效"), func() {
			b := smallButton(c, btnSecondary, timeoutLabel(limits.Timeout)).Label(tx("单轮时长上限"))
			b.PopoverMenuButton(func(m *ui.Menu) {
				for _, n := range []int{0, 15, 30, 60, 120, 240, 480, 1440} {
					d := time.Duration(n) * time.Minute
					if m.Item(timeoutLabel(d)).Radio(d == limits.Timeout).Chosen() && limits.Timeout != d {
						limits.Timeout = d
						s.setLimits(limits)
					}
				}
			})
		})
	})
}
