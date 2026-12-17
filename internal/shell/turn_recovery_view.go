package shell

import (
	"time"

	"github.com/egoist/mygo/ui"
)

func (s *Shell) recoverySettings(c *ui.Context, pal *palette) {
	store := s.recovery.store
	if s.isRemote() || store == nil {
		return
	}
	settingsGroup(c, pal, "回合恢复", func() {
		prefRow(c, pal, "中断后自动继续", "运行时退出、网络恢复或重新打开 Alcove 后接上原会话。可能重复执行的步骤会先请你确认。", func() {
			on := !store.ManualResume
			if toggle(c, &on).Label("中断后自动继续").Changed() {
				if err := store.Configure(!on, store.ManualLimit); err != nil {
					s.notice = "无法保存恢复设置：" + describe(err)
				}
			}
		})
		prefRow(c, pal, "用量重置后自动继续", "模型服务给出重置时间时，到点继续这一轮。", func() {
			on := !store.ManualLimit
			if toggle(c, &on).Label("用量重置后自动继续").Changed() {
				if err := store.Configure(store.ManualResume, !on); err != nil {
					s.notice = "无法保存恢复设置：" + describe(err)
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
			label("已超过 5 分钟没有新输出或子进程活动，回合可能已卡住。")
			if smallButton(c, btnSecondary, "继续等").Clicked() {
				t.lastProgress = s.nowT()
				w.stalled = false
			}
			if smallButton(c, btnSecondary, "停止").Clicked() {
				s.stopStall(v, t, w, false)
			}
			if smallButton(c, btnPrimary, "重试").Tooltip("先停止当前回合，再从中断处继续").Clicked() {
				s.stopStall(v, t, w, true)
			}
			return
		}
		msg := w.note
		if !w.record.Reset.IsZero() {
			msg = "用量已达限额，重置时间 " + w.record.Reset.Local().Format("01-02 15:04:05") + " " + msg
		}
		switch {
		case w.phase == openingSession:
			msg = "正在重新连接原会话…"
		case w.phase == awaitingConsent || !s.autoAllowed(w):
			if msg == "" {
				msg = "上一回合已中断"
			}
			if w.record.Confirm {
				msg += "。部分步骤可能已执行，请核对后确认是否继续。"
			}
			label(msg)
			word, tip := "确认继续", s.resumeBlocked(v, t)
			if w.record.Reset.After(s.nowT()) {
				word = "到点继续"
				if tip == "" {
					tip = "用量重置后自动继续这一轮"
				}
			}
			resume := smallUsableButton(c, btnPrimary, word, s.canResume(v, t, w))
			if tip != "" {
				resume = resume.Tooltip(tip)
			}
			if resume.Clicked() {
				s.confirmResume(v, t, w)
			}
			if smallButton(c, btnGhost, "不继续").Clicked() {
				s.forgetTurn(t)
			}
			return
		case s.resumeBlocked(v, t) != "":
			msg += "，" + s.resumeBlocked(v, t)
		case s.waitingForNetwork(w):
			msg += "，等待网络恢复"
		case s.nowT().Before(s.recovery.settleUntil):
			msg += "，唤醒后等待系统稳定"
		default:
			msg += "，将自动继续"
		}
		label(msg)
		if smallButton(c, btnSecondary, "取消恢复").Clicked() {
			s.forgetTurn(t)
		}
		c.After(time.Second)
	})
}
