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
	play := s.soundPlayer()
	volume := s.notificationSettings().Volume
	if volume <= 0 {
		volume = 100
	}
	go func() {
		path, err := pickAudio()
		if err == nil && path != "" {
			if verr := app.ValidateCustomSoundPath(path); verr != nil {
				err = verr
			} else if perr := play(app.NotificationSoundCustom, path, volume); perr != nil {
				// Do not keep a file that cannot play: a real notification
				// would fall back to the system tone on every delivery.
				err = fmt.Errorf("无法播放提示音：%w", perr)
			}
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
			s.updateNotificationSettings(func(n *app.NotificationSettings) {
				n.Sound = app.NotificationSoundCustom
				n.CustomSoundPath = path
			})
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
			changed = toggle(c, &on).Label(label + "开关").Disabled(locked).Changed()
		}).Padding(12, 16).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
		if !locked && (row.Cursor(ui.CursorPointer).Clicked() || changed) {
			s.updateNotificationSettings(change)
		}
	}
	settingsGroup(c, pal, "通知", func() {
		option("启用通知", "控制这台电脑的系统通知和提示音。", cfg.Enabled, false, func(n *app.NotificationSettings) { n.Enabled = app.BoolPtr(!cfg.Enabled) })
		option("任务完成", "任务执行结束、出错或停止时通知。", cfg.AgentTaskComplete, disabled, func(n *app.NotificationSettings) { n.AgentTaskComplete = app.BoolPtr(!cfg.AgentTaskComplete) })
		option("等你处理", "需要审批、回答提问或确认开工时通知。", cfg.AgentNeedsInput, disabled, func(n *app.NotificationSettings) { n.AgentNeedsInput = app.BoolPtr(!cfg.AgentNeedsInput) })
		option("终端响铃", "后台终端发出响铃时通知。", cfg.TerminalBell, disabled, func(n *app.NotificationSettings) { n.TerminalBell = app.BoolPtr(!cfg.TerminalBell) })
		ui.Text(c, "任务开始、收到补充和插件消息等其余通知随「启用通知」发送；以上三项分类全部关闭时不再弹出。").FontSize(12).TextColor(pal.subtle).Wrap().Padding(12, 16)
	})
	settingsGroup(c, pal, "显示与免打扰", func() {
		option("应用在前台时不弹", "窗口处于前台时跳过系统通知。", cfg.SuppressWhenFocused, disabled, func(n *app.NotificationSettings) { n.SuppressWhenFocused = app.BoolPtr(!cfg.SuppressWhenFocused) })
		if runtime.GOOS == "darwin" {
			option("Dock 角标计入等你处理", "在插件未读数上加上「等你处理」的条目数。", cfg.DockWaitingBadge, false, func(n *app.NotificationSettings) { n.DockWaitingBadge = app.BoolPtr(!cfg.DockWaitingBadge) })
		}
	})

	settingsGroup(c, pal, "声音与测试", func() {
		prefRow(c, pal, "提示音", "选择内置或自定义提示音后可调节音量。", func() {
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
					if ui.Select(c, &pick, labels).Label("选择提示音").Width(220).Disabled(selDisabled).Changed() && !selDisabled {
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
				if cfg.Sound == app.NotificationSoundCustom {
					if err := app.ValidateCustomSoundPath(cfg.CustomSoundPath); err != nil && cfg.CustomSoundPath != "" {
						ui.Text(c, "自定义提示音不可用，将改用系统默认提示音："+describe(err)).FontSize(12).TextColor(pal.waiting).Wrap()
					}
				}
				ui.Text(c, "支持常见音频格式，单个文件不超过 10 MB，最长播放 1 小时。").FontSize(12).TextColor(pal.subtle).Wrap()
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
