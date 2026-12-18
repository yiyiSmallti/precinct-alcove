package shell

import (
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

// botMemoryChoices are the two ways the bots' memory folders stand to each
// other (Settings.Bots.Memory): "" keeps each bot to its own.
var botMemoryChoices = []struct{ value, label, hint string }{
	{"", "强制隔离", "每个 bot 只能读写自己的记忆文件夹，碰不到别的 bot 的。"},
	{app.BotMemoryShared, "互通（只读）", "bot 可以查看其他 bot 的记忆，各自只能修改自己的记忆。"},
}

// botMemorySettings is the bot 记忆 row of the settings page.
func (s *Shell) botMemorySettings(c *ui.Context, pal *palette) {
	settingsGroup(c, pal, "Bot", func() {
		prefBlock(c, pal, tx("记忆"), tx("记忆"), "", func() {
			cur := s.settings.Bots.Memory
			if cur != app.BotMemoryShared {
				cur = ""
			}
			t := c.Theme()
			ui.Column(c).Gap(8).Grow(1).MinWidth(0).Children(func() {
				ui.Row(c).Gap(4).Wrap().Children(func() {
					for _, ch := range botMemoryChoices {
						b := button(c, btnGhost, tx(ch.label)).Key("bot-memory-" + ch.label)
						if ch.value == cur {
							b.Background(t.Accent.Alpha(0.14)).Border(1, t.Accent.Alpha(0.5)).TextColor(t.Accent)
						}
						if b.Clicked() && ch.value != cur {
							s.askBotMemory(ch.value)
						}
					}
				})
				for _, ch := range botMemoryChoices {
					if ch.value == cur {
						ui.Text(c, tx(ch.hint)).FontSize(12).TextColor(pal.subtle)
					}
				}
			})
		})
	})
}

// saveBotMemory saves this device's Settings.Bots.Memory.
// askBotMemory saves the choice. It stops the processes that started with the
// other one, so it asks first while any runs.
func (s *Shell) askBotMemory(v string) {
	run := func() { s.saveBotMemory(v) }
	if len(s.App.RunningRuntimes()) == 0 {
		run()
		return
	}
	s.ask = &askBox{
		title: tx("切换 bot 的记忆方式？"),
		body:  tx("切换时会停止正在运行的 bot 和执行者。"),
		ok:    tx("停止并切换"),
		run:   run,
	}
}

func (s *Shell) saveBotMemory(v string) {
	s.settings.Bots.Memory = v
	go func() {
		err := s.editLocalSettings(func(st *app.Settings) {
			st.Bots.Memory = v
		})
		if err != nil {
			s.post(func() { s.notice = tx("保存设置失败：") + describe(err) })
		}
	}()
}
