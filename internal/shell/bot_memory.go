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
	settingsGroup(c, pal, "bot", func() {
		prefRow(c, pal, tx("记忆"), "", func() {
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
							s.saveBotMemory(ch.value)
						}
					}
				})
				for _, ch := range botMemoryChoices {
					if ch.value == cur {
						ui.Text(c, tx(ch.hint)+tx("切换时会停止正在运行的 bot 和执行者。")).FontSize(12).TextColor(pal.subtle)
					}
				}
			})
		})
	})
}

// saveBotMemory saves this device's Settings.Bots.Memory.
func (s *Shell) saveBotMemory(v string) {
	s.settings.Bots.Memory = v
	go func() {
		st, err := s.App.Settings()
		if err == nil {
			st.Bots.Memory = v
			err = s.App.SaveSettings(st)
		}
		if err != nil {
			s.post(func() { s.notice = tx("保存设置失败：") + describe(err) })
		}
	}()
}
