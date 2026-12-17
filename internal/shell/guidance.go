package shell

import (
	"log"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

// guidanceState is the window's onboarding, setup guide, contextual tips,
// crash reports, feedback and uninstall cleanup.
type guidanceState struct {
	onboarding onboardingUI
	guide      setupGuideUI
	tips       tipsUI
	crash      crashReportUI
	feedback   feedbackUI
	cleanup    uninstallUI

	startupChecked bool
	notifTried     bool // 发一条试试 was clicked
	// ClearWebCache empties the cache of the browser's pages, for the
	// uninstall cleanup where its files are locked while Alcove runs.
	ClearWebCache func() error
	// notifOff mirrors this device's Settings.NotificationsEnabled for the
	// notification hook, which runs off the UI thread.
	notifOff atomic.Bool
}

// NotificationsEnabled reports whether this device shows desktop
// notifications. Safe from any goroutine.
func (s *Shell) NotificationsEnabled() bool { return !s.notifOff.Load() }

// deviceSettings are this device's settings, also while the window shows
// another one's.
func (s *Shell) deviceSettings() *app.Settings {
	if s.isRemote() && s.remote.local != nil {
		return &s.remote.local.settings
	}
	return &s.settings
}

// updateDeviceSettings changes this device's settings: those the window
// holds at once, the file in the background. Only what change touches is
// changed in the file, which can hold settings the window has not read yet.
// change runs twice, the second time off the UI thread.
func (s *Shell) updateDeviceSettings(change func(*app.Settings)) {
	change(s.deviceSettings())
	local := !s.isRemote()
	var n uint64
	if local {
		n = s.settingsSaved.Add(1)
	}
	s.saves.pending.Add(1)
	go func() {
		defer s.saves.pending.Done()
		s.settingsSave.Lock()
		defer s.settingsSave.Unlock()
		st, err := s.App.Settings()
		if err == nil {
			change(&st)
			err = s.App.SaveSettings(st)
		}
		if local && n == s.settingsSaved.Load() {
			s.reload()
		}
		if err != nil {
			s.post(func() { s.notice = tx("无法保存设置：") + describe(err) })
		}
	}()
}

// CheckStartupFlows runs once, after Load: it shows the crash that ended the
// last run, else the first-launch wizard on an installation nothing was done
// with yet, and lets the tips show. It reads files; call it off the UI
// thread.
func (s *Shell) CheckStartupFlows() {
	if s.App == nil {
		return
	}
	rep, err := s.App.StartupCrash(s.Version, time.Now())
	if err != nil {
		log.Printf("crash report: %v", err)
	}
	s.post(func() {
		s.startupChecked, s.tips.active = true, true
		if rep != nil {
			s.openCrashReport(rep, true)
			return
		}
		s.startOnboarding()
	})
}

// startOnboarding opens the wizard when it is due. The window of a resident
// host sets nothing up: the host was.
func (s *Shell) startOnboarding() {
	if s.isRemote() || s.App.HostWindow() ||
		!app.ShouldShowOnboarding(s.settings, len(s.projects()), len(s.creds), s.taskTotal()) {
		return
	}
	if !s.settings.Onboarding.Started {
		s.updateDeviceSettings(func(st *app.Settings) { st.Onboarding.Started = true })
	}
	s.openOnboarding()
}

func (s *Shell) taskTotal() int {
	n := 0
	for _, list := range s.index {
		n += len(list)
	}
	return n
}

// guidanceOverlays are the dialogs of this file's parts.
func (s *Shell) guidanceOverlays(c *ui.Context, pal *palette) {
	s.onboardingDialog(c, pal)
	s.setupGuideDialog(c, pal)
	s.crashReportDialog(c, pal)
	s.feedbackDialog(c, pal)
}

func (s *Shell) guidanceDialogOpen() bool {
	return s.onboarding.open || s.guide.open || s.crash.open || s.feedback.open
}

func (s *Shell) setNotificationsEnabled(on bool) {
	s.notifOff.Store(!on)
	s.updateDeviceSettings(func(st *app.Settings) {
		st.NotificationsEnabled = app.BoolPtr(on)
		st.Notifications.Enabled = app.BoolPtr(on)
	})
}

func (s *Shell) setTipsDisabled(off bool) {
	s.updateDeviceSettings(func(st *app.Settings) { st.Tips.Disabled = off })
}

func (s *Shell) dismissTip(id string) {
	s.updateDeviceSettings(func(st *app.Settings) { st.Tips = st.Tips.WithDismissed(id) })
}

// resetTips shows every tip again.
func (s *Shell) resetTips() {
	s.updateDeviceSettings(func(st *app.Settings) { st.Tips = app.TipsSettings{} })
	s.tips.active = true
}

// guidanceSettings is the 引导、通知与反馈 section of 设置 › 通用.
func (s *Shell) guidanceSettings(c *ui.Context, pal *palette) {
	t := c.Theme()
	st := s.deviceSettings()
	summary := tx("情境提示已打开")
	if st.Tips.Disabled {
		summary = tx("情境提示已关闭")
	}
	s.collapsibleGroup(c, pal, "other:guidance", tx("引导、通知与反馈"), summary, false, func() {
		prefRow(c, pal, tx("桌面通知"), tx("有新消息、有事等你确认时提醒"), func() {
			s.notificationControl(c)
		})
		prefRow(c, pal, tx("情境提示"), tx("第一次走到一个页面时，在顶上说一句它能做什么"), func() {
			on := !st.Tips.Disabled
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if toggle(c, &on).Label(tx("显示情境提示")).Changed() {
					s.setTipsDisabled(!on)
				}
				if len(st.Tips.Dismissed) > 0 && smallButton(c, btnSecondary, tx("重新显示看过的")).Clicked() {
					s.resetTips()
				}
			})
		})
		if !s.isRemote() {
			prefRow(c, pal, tx("新手引导"), "", func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
					if smallButton(c, btnSecondary, tx("打开设置清单")).Clicked() {
						s.openSetupGuide()
					}
					if smallButton(c, btnSecondary, tx("重新走一遍引导")).Clicked() {
						s.openOnboarding()
					}
					if st.Onboarding.GuideDismissed && smallButton(c, btnGhost, tx("在侧栏显示清单")).Clicked() {
						s.updateDeviceSettings(func(st *app.Settings) { st.Onboarding.GuideDismissed = false })
					}
				})
			})
		}
		prefRow(c, pal, tx("反馈"), tx("写好后在浏览器里打开填好的 GitHub Issue，由你提交"), func() {
			ui.Column(c).Gap(4).Grow(1).MinWidth(0).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
					if smallButton(c, btnSecondary, tx("发送反馈…")).Clicked() {
						s.openFeedback()
					}
					if smallUsableButton(c, btnSecondary, tx("查看上次崩溃"), !s.crash.loading).Clicked() {
						s.openLatestCrash()
					}
				})
				if s.crash.none != "" {
					ui.Text(c, s.crash.none).FontSize(12).TextColor(t.TextMuted)
				}
			})
		})
	})
}

// trialNote is the "plugin" of the 发一条试试 notification: a click opens
// where notifications are set (OpenInbox).
const trialNote = "alcove:trial"

// openNotificationSettings shows 设置 › 通用 with the notifications open. A
// dialog that is up, the wizard say, stays the one to go on with.
func (s *Shell) openNotificationSettings() {
	if s.guidanceDialogOpen() {
		return
	}
	s.page, s.prefs.tab = PageSettings, tabOther
	s.setSectionOpen("other:guidance", true)
}

// notificationControl turns desktop notifications on and off and sends one
// to try.
func (s *Shell) notificationControl(c *ui.Context) {
	t := c.Theme()
	if s.Notify == nil && s.DesktopNotify == nil {
		ui.Text(c, tx("这里发不了系统通知")).FontSize(12.5).TextColor(t.TextMuted)
		return
	}
	on := s.notificationSettings().Enabled
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		if toggle(c, &on).Label(tx("显示桌面通知")).Changed() {
			s.setNotificationsEnabled(on)
		}
		if on && smallButton(c, btnSecondary, tx("发一条试试")).Clicked() {
			if s.Notify != nil {
				notify := s.Notify
				go notify(trialNote, "Alcove", "", tx("有新消息或有事等你确认时，会在这里提醒你。"))
			} else {
				s.desktopDelivery().dispatch(DesktopNotification{
					Title: "Alcove", Body: tx("有新消息或有事等你确认时，会在这里提醒你。"),
					Group: trialNote, OnClick: func() { s.OpenInbox(trialNote) },
				})
			}
			s.notifTried = true
		}
		if on && s.notifTried {
			ui.Text(c, tx("没看到的话，在系统的通知设置里允许 Alcove。")).FontSize(12).TextColor(t.TextMuted)
		}
	})
}

// appendGuidanceCommands puts this file's parts in the command palette.
func (s *Shell) appendGuidanceCommands(add func(command)) {
	if !s.isRemote() {
		add(command{
			key:   "onboarding",
			alias: "wizard welcome guide",
			icon:  icSparkle,
			title: tx("新手引导"),
			sub:   tx("执行者、模型、主题、通知和项目"),
			run:   s.openOnboarding,
		})
		add(command{
			key:   "setup-guide",
			alias: "checklist progress",
			icon:  icCheck,
			title: tx("设置清单"),
			sub:   tx("看看还有什么没设好"),
			run:   s.openSetupGuide,
		})
	}
	add(command{
		key:   "feedback",
		alias: "issue bug feature report",
		icon:  icBulb,
		title: tx("发送反馈"),
		sub:   tx("报告问题、提建议或提问"),
		run:   s.openFeedback,
	})
	add(command{
		key:   "crash-report",
		alias: "crash log panic",
		icon:  icAlert,
		title: tx("查看上次崩溃"),
		sub:   tx("崩溃日志和报告"),
		run: func() {
			s.openLatestCrash()
			// Where it says so when there is none.
			s.page, s.prefs.tab = PageSettings, tabOther
			s.setSectionOpen("other:guidance", true)
		},
	})
	add(command{
		key:   "uninstall-cleanup",
		alias: "uninstall cleanup hooks cli service cache",
		icon:  icGear,
		title: tx("设置 › 卸载与清理"),
		sub:   tx("逐项移除钩子、命令、后台服务和缓存"),
		run: func() {
			s.page, s.prefs.tab = PageSettings, tabOther
			s.setSectionOpen("other:uninstall", true)
			s.scanUninstallPlan()
		},
	})
}
