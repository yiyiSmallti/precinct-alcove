package shell

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

func (s *Shell) recoverySettings(c *ui.Context, pal *palette) {
	store := s.recovery.store
	if s.isRemote() || store == nil {
		return
	}
	settingsGroup(c, pal, tx("回合恢复"), func() {
		prefRow(c, pal, tx("中断后自动继续"), tx("运行时退出、网络恢复或重新打开 Alcove 后接上原会话。可能重复执行的步骤会先请你确认。"), func() {
			on := !store.ManualResume
			if toggle(c, &on).Label(tx("中断后自动继续")).Changed() {
				if err := store.Configure(!on, store.ManualLimit); err != nil {
					s.notice = tx("无法保存恢复设置：") + describe(err)
				}
			}
		})
		prefRow(c, pal, tx("用量重置后自动继续"), tx("模型服务给出重置时间时，到点继续这一轮。"), func() {
			on := !store.ManualLimit
			if toggle(c, &on).Label(tx("用量重置后自动继续")).Changed() {
				if err := store.Configure(store.ManualResume, !on); err != nil {
					s.notice = tx("无法保存恢复设置：") + describe(err)
				}
			}
		})
	})
}

func (s *Shell) recoveryBar(c *ui.Context, pal *palette, v *wsView, t *taskView) {
	w := s.recovery.turns[t]
	if s.isRemote() || w == nil || w.idleOnly || t.stopping || v.waiting(t) || t.meta.HeldBy != "" || t.meta.HandedTo != "" {
		return
	}
	if w.phase == observing && (!w.stalled || !t.session.Running() || s.nowT().Sub(t.lastProgress) < stallThreshold) {
		return
	}
	if w.phase == submittingResume || w.phase == stoppingStall {
		return
	}
	ui.Row(c).Key("turn-recovery").AlignItems(ui.Center).Gap(8).Children(func() {
		label := func(msg string) { ui.Text(c, msg).FontSize(12).TextColor(c.Theme().TextMuted).Grow(1).MinWidth(0) }
		if w.phase == observing {
			label(tx("已超过 5 分钟没有新输出或子进程活动，回合可能已卡住。"))
			if smallButton(c, btnSecondary, tx("继续等")).Clicked() {
				t.lastProgress = s.nowT()
				w.stalled = false
			}
			if smallButton(c, btnSecondary, tx("停止")).Clicked() {
				s.stopStall(v, t, w, false)
			}
			if smallButton(c, btnPrimary, tx("重试")).Tooltip(tx("先停止当前回合，再从中断处继续")).Clicked() {
				s.stopStall(v, t, w, true)
			}
			return
		}
		msg := recoveryNoteText(w.note)
		if !w.record.Reset.IsZero() {
			msg = fmt.Sprintf(tx("用量已达限额，重置时间 %s %s"), w.record.Reset.Local().Format("01-02 15:04:05"), msg)
		}
		switch {
		case w.phase == openingSession:
			msg = tx("正在重新连接原会话…")
		case w.phase == awaitingConsent || !s.autoAllowed(w):
			if msg == "" {
				msg = tx("上一回合已中断")
			}
			if w.record.Confirm {
				msg = fmt.Sprintf(tx("%s。部分步骤可能已执行，请核对后确认是否继续。"), msg)
			}
			label(msg)
			blocked := s.resumeBlocked(v, t)
			word, tip := tx("确认继续"), ""
			if blocked != "" {
				tip = tx(blocked)
			}
			if w.record.Reset.After(s.nowT()) {
				word = tx("到点继续")
				if tip == "" {
					tip = tx("用量重置后自动继续这一轮")
				}
			}
			resume := smallUsableButton(c, btnPrimary, word, s.canResume(v, t, w))
			if tip != "" {
				resume = resume.Tooltip(tip)
			}
			if resume.Clicked() {
				s.confirmResume(v, t, w)
			}
			if smallButton(c, btnGhost, tx("不继续")).Clicked() {
				s.forgetTurn(t)
			}
			return
		case s.resumeBlocked(v, t) != "":
			msg = fmt.Sprintf(tx("%s（%s）"), msg, tx(s.resumeBlocked(v, t)))
		case s.waitingForNetwork(w):
			msg += tx("，等待网络恢复")
		case s.nowT().Before(s.recovery.settleUntil):
			msg += tx("，唤醒后等待系统稳定")
		default:
			msg += tx("，将自动继续")
		}
		label(msg)
		if smallButton(c, btnSecondary, tx("取消恢复")).Clicked() {
			s.forgetTurn(t)
		}
		c.After(time.Second)
	})
}

// damagedText translates each clause of the store's damage notice, whether
// one or both files could not be read.
func damagedText(msg string) string {
	for _, clause := range []string{
		"回合恢复设置已损坏，原文件已另存，自动继续已关闭，可在「设置 → 执行者」重新打开。",
		"中断回合的记录已损坏，原文件已另存，请打开上次未完成的任务手动继续。",
	} {
		if strings.Contains(msg, clause) {
			msg = strings.ReplaceAll(msg, clause, tx(clause))
		}
	}
	return msg
}

// recoveryNoteText shows a turn's note in the UI language. Notes keep their
// source language in state because they are not persisted, and some carry the
// error that caused them.
func recoveryNoteText(note string) string {
	if note == "" {
		return ""
	}
	for _, d := range []struct{ start, end, key string }{
		{"启动失败，稍后重试（", "）", "启动失败，稍后重试（%s）"},
		{"无法恢复原会话，请检查执行者后重试（", "）", "无法恢复原会话，请检查执行者后重试（%s）"},
		{"无法确认继续指令是否送达，请检查对话后再试（", "）", "无法确认继续指令是否送达，请检查对话后再试（%s）"},
	} {
		if strings.HasPrefix(note, d.start) && strings.HasSuffix(note, d.end) {
			inner := strings.TrimSuffix(strings.TrimPrefix(note, d.start), d.end)
			return fmt.Sprintf(tx(d.key), tx(inner))
		}
	}
	const crash3 = "运行时在 5 分钟内意外退出 3 次，已暂停自动重启"
	if strings.HasPrefix(note, crash3) {
		rest := strings.TrimPrefix(note, crash3)
		const crash3Detail = "（最近一次：%s）。请检查执行者安装和模型配置后重试"
		if strings.HasPrefix(rest, "（最近一次：") && strings.HasSuffix(rest, "）。请检查执行者安装和模型配置后重试") {
			detail := strings.TrimSuffix(strings.TrimPrefix(rest, "（最近一次："), "）。请检查执行者安装和模型配置后重试")
			return fmt.Sprintf(tx(crash3Detail), crashDetailText(detail))
		}
		if rest == "。请检查执行者安装和模型配置后重试" {
			return fmt.Sprintf(tx("%s。请检查执行者安装和模型配置后重试"), tx(crash3))
		}
		return tx(crash3) + rest
	}
	if strings.HasPrefix(note, "运行时意外退出：") {
		return fmt.Sprintf(tx("运行时意外退出：%s"), crashDetailText(strings.TrimPrefix(note, "运行时意外退出：")))
	}
	return tx(note)
}

// crashDetailText translates the exit code and known cause that Crash adds,
// leaving the runtime's own last line as it was written.
func crashDetailText(detail string) string {
	if how, why, ok := strings.Cut(detail, "，"); ok {
		if strings.HasPrefix(how, "退出码 ") {
			how = fmt.Sprintf(tx("退出码 %s"), strings.TrimPrefix(how, "退出码 "))
		}
		return how + tx("，") + tx(why)
	}
	if strings.HasPrefix(detail, "退出码 ") {
		return fmt.Sprintf(tx("退出码 %s"), strings.TrimPrefix(detail, "退出码 "))
	}
	return tx(detail)
}
