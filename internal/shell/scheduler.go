package shell

import (
	"fmt"
	"strconv"
	"strings"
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

// queueText translates a queue label at display. The position is formatted
// here; reasons stay in Chinese in the journal and in what paired devices
// read, so each known reason is translated when shown.
func queueText(label string) string {
	if label == "" {
		return ""
	}
	if rest, ok := strings.CutPrefix(label, "排队第 "); ok {
		if pos, why, found := strings.Cut(rest, " 位 · "); found {
			if n, err := strconv.Atoi(pos); err == nil {
				return fmt.Sprintf(tx("排队第 %d 位 · %s"), n, reasonText(why))
			}
		}
		if pos, ok := strings.CutSuffix(rest, " 位"); ok {
			if n, err := strconv.Atoi(pos); err == nil {
				return fmt.Sprintf(tx("排队第 %d 位"), n)
			}
		}
	}
	return reasonText(label)
}

func reasonText(why string) string {
	if why == "" {
		return ""
	}
	if tail, ok := strings.CutPrefix(why, "失败退避，"); ok {
		if clock, ok := strings.CutSuffix(tail, " 重试"); ok {
			return fmt.Sprintf(tx("失败退避，%s 重试"), clock)
		}
	}
	if tail, ok := strings.CutPrefix(why, "这一轮超过了 "); ok {
		if what, ok := strings.CutSuffix(tail, " 的时长上限，已停下"); ok {
			return fmt.Sprintf(tx("这一轮超过了 %s 的时长上限，已停下"), reasonText(what))
		}
	}
	if tail, ok := strings.CutSuffix(why, " 小时"); ok {
		if n, err := strconv.Atoi(tail); err == nil {
			return fmt.Sprintf(tx("%d 小时"), n)
		}
	}
	if tail, ok := strings.CutSuffix(why, " 分钟"); ok {
		if n, err := strconv.Atoi(tail); err == nil {
			return fmt.Sprintf(tx("%d 分钟"), n)
		}
	}
	if tail, ok := strings.CutSuffix(why, " 秒"); ok {
		if n, err := strconv.Atoi(tail); err == nil {
			return fmt.Sprintf(tx("%d 秒"), n)
		}
	}
	switch why {
	case "上级任务已停止":
		return tx("上级任务已停止")
	case "前置任务未成功，等待人工处理":
		return tx("前置任务未成功，等待人工处理")
	case "等待前置任务完成":
		return tx("等待前置任务完成")
	case "同一文件夹或分支正在排队":
		return tx("同一文件夹或分支正在排队")
	case "今日卡片额度已用完，明天继续":
		return tx("今日卡片额度已用完，明天继续")
	case "系统内存紧张，暂停启动":
		return tx("系统内存紧张，暂停启动")
	case "子进程数量增长过快，暂停启动":
		return tx("子进程数量增长过快，暂停启动")
	case "已达到全局并发上限":
		return tx("已达到全局并发上限")
	case "已达到设备并发上限":
		return tx("已达到设备并发上限")
	case "已达到工作区并发上限":
		return tx("已达到工作区并发上限")
	case "已达到执行者并发上限":
		return tx("已达到执行者并发上限")
	case "已达到 Bot 并发上限":
		return tx("已达到 Bot 并发上限")
	case "排队记录写不进磁盘，恢复后继续":
		return tx("排队记录写不进磁盘，恢复后继续")
	case "等待启动":
		return tx("等待启动")
	case "等待回答":
		return tx("等待回答")
	case "等待问题得到回答":
		return tx("等待问题得到回答")
	case "等待 Bot 连接":
		return tx("等待 Bot 连接")
	case "等待执行设备确认停止":
		return tx("等待执行设备确认停止")
	case "等待 Bot 可用":
		return tx("等待 Bot 可用")
	case "运行超时":
		return tx("运行超时")
	case "执行者失联":
		return tx("执行者失联")
	case "已达到每卡 token 上限":
		return tx("已达到每卡 token 上限")
	case "已达到每卡运行时长上限":
		return tx("已达到每卡运行时长上限")
	case "Alcove 重启，运行中断":
		return tx("Alcove 重启，运行中断")
	case "Bot 未接收卡片":
		return tx("Bot 未接收卡片")
	case "执行设备已不再持有这张卡片":
		return tx("执行设备已不再持有这张卡片")
	case "卡片已改派或停止":
		return tx("卡片已改派或停止")
	}
	return tx(why)
}

// schedulerNote translates a card's scheduler-generated status at display.
func schedulerNote(note string) string {
	if rest, ok := strings.CutPrefix(note, "试了 "); ok {
		if nstr, tail, found := strings.Cut(rest, " 次都没成，已暂停，等你处理。最后一次："); found {
			if n, err := strconv.Atoi(nstr); err == nil {
				return fmt.Sprintf(tx("试了 %d 次都没成，已暂停，等你处理。最后一次：%s"), n, reasonText(tail))
			}
		}
	}
	return reasonText(note)
}

func (s *Shell) schedulerSettings(c *ui.Context, pal *palette) {
	warn := func(text string) {
		ui.Text(c, text).FontSize(12).TextColor(c.Theme().Danger).Padding(12, 16).Selectable()
	}
	db, err := s.App.Scheduler()
	if err != nil {
		s.collapsibleGroup(c, pal, "other:scheduler", tx("任务并发"), "", true, func() {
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
