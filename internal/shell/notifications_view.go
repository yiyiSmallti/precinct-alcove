package shell

import (
	"fmt"
	"math"
	"path/filepath"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

var icBell = icon(`<path d="M18 8a6 6 0 0 0-12 0c0 7-3 9-3 9h18s-3-2-3-9"/><path d="M13.73 21a2 2 0 0 1-3.46 0"/>`)

func notificationSoundMenu(customPath string) (ids, labels []string) {
	builtIn := app.BuiltInNotificationSounds()
	ids = make([]string, 0, len(builtIn)+1)
	labels = make([]string, 0, len(builtIn)+1)
	for _, opt := range builtIn {
		ids = append(ids, opt.ID)
		labels = append(labels, opt.Label)
	}
	if customPath != "" {
		ids = append(ids, app.NotificationSoundCustom)
		labels = append(labels, "自定义："+filepath.Base(customPath))
	}
	return ids, labels
}

func (s *Shell) pickNotificationAudio() {
	if s.PickAudio == nil || s.notifications.pickingAudio {
		return
	}
	s.notifications.pickingAudio = true
	pickAudio := s.PickAudio
	go func() {
		path, err := pickAudio()
		s.post(func() {
			s.notifications.pickingAudio = false
			if err != nil {
				s.notifications.testStatus = "选择音频失败：" + describe(err)
				s.notifications.testErr = true
				return
			}
			if path == "" {
				return
			}
			if verr := app.ValidateCustomSoundPath(path); verr != nil {
				s.notifications.testStatus = describe(verr)
				s.notifications.testErr = true
				return
			}
			s.notifications.testStatus = ""
			s.notifications.testErr = false
			s.updateNotificationSettings(func(n *app.NotificationSettings) {
				n.Sound = app.NotificationSoundCustom
				n.CustomSoundPath = path
			})
			cfg := s.notificationSettings()
			s.previewNotificationSound(cfg.Sound, cfg.CustomSoundPath, cfg.Volume)
		})
	}()
}

// notificationsSettings renders the 通知 tab of the settings page.
func (s *Shell) notificationsSettings(c *ui.Context, pal *palette) {
	t := c.Theme()
	cfg := s.notificationSettings()
	disabled := !cfg.Enabled

	settingsGroup(c, pal, "通知", func() {
		prefRow(c, pal, "启用通知", "在后台接收系统通知。", func() {
			on := cfg.Enabled
			if toggle(c, &on).Label("启用通知").Changed() {
				s.updateNotificationSettings(func(n *app.NotificationSettings) {
					n.Enabled = app.BoolPtr(on)
				})
			}
		})
		prefRow(c, pal, "任务完成", "任务执行结束、出错或停止时通知。", func() {
			on := cfg.AgentTaskComplete
			if toggle(c, &on).Label("任务完成").Disabled(disabled).Changed() && !disabled {
				s.updateNotificationSettings(func(n *app.NotificationSettings) {
					n.AgentTaskComplete = app.BoolPtr(on)
				})
			}
		})
		prefRow(c, pal, "等你处理", "需要审批、回答提问或确认开工时通知。", func() {
			on := cfg.AgentNeedsInput
			if toggle(c, &on).Label("等你处理").Disabled(disabled).Changed() && !disabled {
				s.updateNotificationSettings(func(n *app.NotificationSettings) {
					n.AgentNeedsInput = app.BoolPtr(on)
				})
			}
		})
		prefRow(c, pal, "终端响铃", "后台终端发出响铃时通知。", func() {
			on := cfg.TerminalBell
			if toggle(c, &on).Label("终端响铃").Disabled(disabled).Changed() && !disabled {
				s.updateNotificationSettings(func(n *app.NotificationSettings) {
					n.TerminalBell = app.BoolPtr(on)
				})
			}
		})
	})

	settingsGroup(c, pal, "显示与免打扰", func() {
		prefRow(c, pal, "应用在前台时不弹", "窗口处于前台时跳过系统通知。", func() {
			on := cfg.SuppressWhenFocused
			if toggle(c, &on).Label("应用在前台时不弹").Disabled(disabled).Changed() && !disabled {
				s.updateNotificationSettings(func(n *app.NotificationSettings) {
					n.SuppressWhenFocused = app.BoolPtr(on)
				})
			}
		})
		prefRow(c, pal, "Dock 角标计入等你处理", "在应用图标角标中一并计入待处理的审批、提问和确认。", func() {
			on := cfg.DockWaitingBadge
			if toggle(c, &on).Label("Dock 角标计入等你处理").Changed() {
				s.updateNotificationSettings(func(n *app.NotificationSettings) {
					n.DockWaitingBadge = app.BoolPtr(on)
				})
			}
		})
	})

	settingsGroup(c, pal, "声音与测试", func() {
		prefRow(c, pal, "提示音", "选择收到系统通知时播放的提示音。", func() {
			ids, labels := notificationSoundMenu(cfg.CustomSoundPath)
			pick := labels[0]
			for i, id := range ids {
				if id == cfg.Sound {
					pick = labels[i]
					break
				}
			}
			ui.Column(c).Gap(8).Grow(1).MinWidth(0).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
					selDisabled := disabled || s.notifications.pickingAudio
					if ui.Select(c, &pick, labels).Label("提示音").Width(220).Disabled(selDisabled).Changed() && !selDisabled {
						for i, lb := range labels {
							if lb == pick {
								chosen := ids[i]
								s.notifications.testStatus = ""
								s.notifications.testErr = false
								s.updateNotificationSettings(func(n *app.NotificationSettings) {
									n.Sound = chosen
								})
								s.previewNotificationSound(chosen, cfg.CustomSoundPath, cfg.Volume)
								break
							}
						}
					}
					if s.PickAudio != nil {
						btnLabel := "选择音频…"
						if cfg.CustomSoundPath != "" {
							btnLabel = "更换音频…"
						}
						if smallUsableButton(c, btnSecondary, btnLabel, !selDisabled).Clicked() && !selDisabled {
							s.pickNotificationAudio()
						}
					}
					if app.UsesCustomNotificationSound(cfg.Sound) {
						if smallUsableButton(c, btnGhost, "试听", cfg.Enabled).Clicked() && cfg.Enabled {
							s.notifications.testStatus = ""
							s.notifications.testErr = false
							s.previewNotificationSound(cfg.Sound, cfg.CustomSoundPath, cfg.Volume)
						}
					}
				})
				if cfg.CustomSoundPath != "" {
					ui.Text(c, "自定义文件："+shortDir(cfg.CustomSoundPath)).FontSize(12).Font(pal.mono).TextColor(pal.subtle).SingleLine().Ellipsis("…").Tooltip(cfg.CustomSoundPath)
				}
			})
		})

		if app.UsesCustomNotificationSound(cfg.Sound) {
			prefRow(c, pal, "音量", "调节提示音的播放音量。", func() {
				vol := float64(cfg.Volume)
				ui.Row(c).Gap(12).AlignItems(ui.Center).Grow(1).MinWidth(0).Children(func() {
					sl := ui.Slider(c, &vol, 0, 100).Step(5).Grow(1).MinWidth(140).Disabled(disabled).Label("提示音音量")
					if sl.Changed() && !disabled {
						next := app.ClampNotificationVolume(int(math.Round(vol)))
						if next != cfg.Volume {
							s.updateNotificationSettings(func(n *app.NotificationSettings) {
								n.Volume = app.IntPtr(next)
							})
						}
					}
					ui.Text(c, fmt.Sprintf("%d%%", cfg.Volume)).FontSize(12).Font(pal.mono).TextColor(t.TextMuted).Shrink(0)
				})
			})
		}

		prefRow(c, pal, "测试通知", "发送一条测试通知以检查系统通知权限与提示音。", func() {
			ui.Column(c).Gap(8).Grow(1).MinWidth(0).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					if usableButton(c, btnSecondary, "发送测试通知", cfg.Enabled).Clicked() && cfg.Enabled {
						s.sendTestNotification()
					}
				})
				if s.notifications.testStatus != "" {
					col := t.TextMuted
					if s.notifications.testErr {
						col = t.Danger
					} else if s.notifications.testStatus == "已发送测试通知" {
						col = pal.done
					}
					ui.Text(c, s.notifications.testStatus).FontSize(12).TextColor(col)
				}
			})
		})
	})
}
