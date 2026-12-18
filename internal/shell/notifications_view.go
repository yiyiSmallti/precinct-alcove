package shell

import (
	"fmt"
	"math"
	"path/filepath"
	"runtime"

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
		labels = append(labels, tx(opt.Label))
	}
	if customPath != "" {
		ids = append(ids, app.NotificationSoundCustom)
		labels = append(labels, tx("自定义：")+filepath.Base(customPath))
	}
	return ids, labels
}

func (s *Shell) pickNotificationAudio() {
	if s.PickAudio == nil || s.notifications.pickingAudio {
		return
	}
	s.notifications.pickingAudio = true
	pickAudio := s.PickAudio
	play := s.soundPlayerFor(true)
	volume := s.notificationSettings().Volume
	go func() {
		path, err := pickAudio()
		if err == nil && path != "" {
			err = app.ValidateCustomSoundPath(path)
		}
		s.post(func() {
			s.notifications.pickingAudio = false
			if err != nil {
				s.notifications.testStatus = describe(err)
				s.notifications.testErr = true
				return
			}
			if path == "" {
				return
			}
			s.notifications.testStatus = ""
			s.notifications.testErr = false
			// Keep the chosen file first; the preview is a background try
			// and a file that cannot play falls back on delivery.
			s.updateNotificationSettings(func(n *app.NotificationSettings) {
				n.Sound = app.NotificationSoundCustom
				n.CustomSoundPath = path
			})
			if volume <= 0 {
				return
			}
			go func() {
				if perr := play(app.NotificationSoundCustom, path, volume); perr != nil {
					s.post(func() {
						s.notifications.testStatus = describe(fmt.Errorf(tx("无法播放提示音：%w"), perr))
						s.notifications.testErr = true
					})
				}
			}()
		})
	}()
}

// notificationsSettings renders the 通知 tab of the settings page.
func (s *Shell) notificationsSettings(c *ui.Context, pal *palette) {
	t := c.Theme()
	cfg := s.notificationSettings()
	disabled := !cfg.Enabled

	// A click on either the description or the switch toggles once.
	option := func(label, hint string, on, locked bool, change func(*app.NotificationSettings)) {
		changed := false
		row := formField(c, label, hint, narrowForm(c), func() {
			changed = toggle(c, &on).Label(fmt.Sprintf(tx("%s开关"), label)).Disabled(locked).Changed()
		}).Padding(12, 16).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
		revealSetting(c, pal, row, label)
		if !locked && (row.Cursor(ui.CursorPointer).Clicked() || changed) {
			s.updateNotificationSettings(change)
		}
	}
	settingsGroup(c, pal, tx("通知"), func() {
		option(tx("启用通知"), tx("控制这台电脑的系统通知和提示音。"), cfg.Enabled, false, func(n *app.NotificationSettings) { n.Enabled = app.BoolPtr(!cfg.Enabled) })
		option(tx("任务完成"), tx("任务执行结束、出错或停止时通知。"), cfg.AgentTaskComplete, disabled, func(n *app.NotificationSettings) { n.AgentTaskComplete = app.BoolPtr(!cfg.AgentTaskComplete) })
		option(tx("等你处理"), tx("需要审批、回答提问或确认开工时通知。"), cfg.AgentNeedsInput, disabled, func(n *app.NotificationSettings) { n.AgentNeedsInput = app.BoolPtr(!cfg.AgentNeedsInput) })
		option(tx("终端响铃"), tx("后台终端发出响铃时通知。"), cfg.TerminalBell, disabled, func(n *app.NotificationSettings) { n.TerminalBell = app.BoolPtr(!cfg.TerminalBell) })
		ui.Text(c, tx("任务开始、收到补充和插件消息等其余通知随「启用通知」发送；以上三项分类全部关闭时不再弹出。")).FontSize(12).TextColor(pal.subtle).Wrap().Padding(12, 16)
	})
	settingsGroup(c, pal, tx("显示与免打扰"), func() {
		option(tx("应用在前台时不弹"), tx("窗口处于前台时跳过系统通知。"), cfg.SuppressWhenFocused, disabled, func(n *app.NotificationSettings) { n.SuppressWhenFocused = app.BoolPtr(!cfg.SuppressWhenFocused) })
		if runtime.GOOS == "darwin" {
			option(tx("Dock 角标计入等你处理"), tx("在插件未读数上加上「等你处理」的条目数。"), cfg.DockWaitingBadge, false, func(n *app.NotificationSettings) { n.DockWaitingBadge = app.BoolPtr(!cfg.DockWaitingBadge) })
		}
	})

	s.noticeFilterSettings(c, pal)

	settingsGroup(c, pal, tx("电脑与设备"), func() {
		watch := func(label, hint string, on bool, change func(*app.NotificationSettings)) {
			option(label, hint, on, disabled, func(n *app.NotificationSettings) { change(n); s.armDeviceWatch(watchFirst) })
		}
		watch(tx("磁盘快满"), tx("可用空间不到 10 GB（小磁盘为 5%）时提醒，每天最多一次。"), cfg.DiskLow, func(n *app.NotificationSettings) { n.DiskLow = app.BoolPtr(!cfg.DiskLow) })
		if s.hostID == "" {
			watch(tx("聊天记录过大"), tx("占用超过 2 GB 时提醒，每天最多一次。"), cfg.ChatLarge, func(n *app.NotificationSettings) { n.ChatLarge = app.BoolPtr(!cfg.ChatLarge) })
		}
		watch(tx("后台浏览器标签过多"), tx("10 个以上的标签超过一小时没看时提醒，每天最多一次。"), cfg.HiddenTabs, func(n *app.NotificationSettings) { n.HiddenTabs = app.BoolPtr(!cfg.HiddenTabs) })
		if s.hostID == "" {
			watch(tx("设备上线和离线"), tx("已配对的电脑或手机连上、断开时提醒。"), cfg.DeviceStatus, func(n *app.NotificationSettings) { n.DeviceStatus = app.BoolPtr(!cfg.DeviceStatus) })
		}
	})

	settingsGroup(c, pal, tx("声音与测试"), func() {
		prefRow(c, pal, tx("提示音"), tx("选择内置或自定义提示音后可调节音量。"), func() {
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
					if ui.Select(c, &pick, labels).Label(tx("选择提示音")).Width(220).Disabled(selDisabled).Changed() && !selDisabled {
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
						btnLabel := tx("选择音频…")
						if cfg.CustomSoundPath != "" {
							btnLabel = tx("更换音频…")
						}
						if smallUsableButton(c, btnSecondary, btnLabel, !selDisabled).Clicked() && !selDisabled {
							s.pickNotificationAudio()
						}
					}
					if app.UsesCustomNotificationSound(cfg.Sound) {
						if smallUsableButton(c, btnGhost, tx("试听"), cfg.Enabled).Clicked() && cfg.Enabled {
							s.notifications.testStatus = ""
							s.notifications.testErr = false
							s.previewNotificationSound(cfg.Sound, cfg.CustomSoundPath, cfg.Volume)
						}
					}
				})
				if cfg.CustomSoundPath != "" {
					ui.Text(c, tx("自定义文件：")+shortDir(cfg.CustomSoundPath)).FontSize(12).Font(pal.mono).TextColor(pal.subtle).SingleLine().Ellipsis("…").Tooltip(cfg.CustomSoundPath)
				}
				if cfg.Sound == app.NotificationSoundCustom {
					if err := app.ValidateCustomSoundPath(cfg.CustomSoundPath); err != nil && cfg.CustomSoundPath != "" {
						ui.Text(c, tx("自定义提示音不可用，将改用系统默认提示音：")+describe(err)).FontSize(12).TextColor(pal.waiting).Wrap()
					}
				}
				ui.Text(c, tx("支持常见音频格式，单个文件不超过 10 MB，最长播放 30 秒。")).FontSize(12).TextColor(pal.subtle).Wrap()
			})
		})

		if app.UsesCustomNotificationSound(cfg.Sound) {
			prefRow(c, pal, tx("音量"), tx("调节提示音的播放音量。"), func() {
				vol := float64(cfg.Volume)
				ui.Row(c).Gap(12).AlignItems(ui.Center).Grow(1).MinWidth(0).Children(func() {
					sl := ui.Slider(c, &vol, 0, 100).Step(5).Width(220).Disabled(disabled).Label(tx("提示音音量"))
					if sl.Changed() && !disabled {
						next := app.ClampNotificationVolume(int(math.Round(vol)))
						if next != cfg.Volume {
							s.updateNotificationSettings(func(n *app.NotificationSettings) {
								n.Volume = app.IntPtr(next)
							})
						}
					}
					// One width for every reading, so that the slider stays under the pointer.
					ui.Text(c, fmt.Sprintf("%d%%", cfg.Volume)).FontSize(12).Font(pal.mono).TextColor(t.TextMuted).Width(36).TextAlign(ui.End).Shrink(0)
				})
			})
		}

		prefRow(c, pal, tx("测试通知"), tx("发送一条测试通知以检查系统通知权限与提示音。"), func() {
			ui.Column(c).Gap(8).Grow(1).MinWidth(0).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					if usableButton(c, btnSecondary, tx("发送测试通知"), cfg.Enabled).Clicked() && cfg.Enabled {
						s.sendTestNotification()
					}
				})
				if s.notifications.testStatus != "" {
					col := t.TextMuted
					if s.notifications.testErr {
						col = t.Danger
					} else if s.notifications.testStatus == tx("已发送测试通知") {
						col = pal.done
					}
					ui.Text(c, s.notifications.testStatus).FontSize(12).TextColor(col)
				}
			})
		})
	})
}
