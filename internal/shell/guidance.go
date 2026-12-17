package shell

import (
	"context"
	"sync/atomic"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

// guidanceState holds the UI state for onboarding, setup guide, contextual tips,
// crash reports, in-app feedback, and uninstall cleanup. Embedded on one line in Shell.
type guidanceState struct {
	onboarding onboardingUI
	guide      setupGuideUI
	tips       tipsUI
	crash      crashReportUI
	feedback   feedbackUI
	cleanup    uninstallUI

	startupChecked bool
	notifEnabled   atomic.Bool
}

// NotificationsEnabled reports whether desktop notifications are enabled.
// Safe to call from any goroutine (e.g. main's notification callback).
func (s *Shell) NotificationsEnabled() bool {
	if !s.startupChecked {
		return s.settings.NotificationsOn()
	}
	return s.notifEnabled.Load()
}

// CheckStartupFlows runs once after Load on desktop startup: checks for an
// unacknowledged crash report first, then opens the first-launch onboarding
// wizard on brand-new installations, and activates contextual tips.
func (s *Shell) CheckStartupFlows() {
	if s.App == nil {
		return
	}
	go func() {
		rep, _ := s.App.DetectPendingCrash()
		s.post(func() {
			s.startupChecked = true
			s.notifEnabled.Store(s.settings.NotificationsOn())
			s.tips.active = true
			if rep != nil {
				s.openCrashReportWith(rep)
				return
			}
			if app.ShouldShowOnboarding(s.settings, len(s.projects()), len(s.creds)) {
				s.openOnboarding()
			}
		})
	}()
}

// guidanceOverlays renders the modals owned by guidance/feedback/maintenance.
func (s *Shell) guidanceOverlays(c *ui.Context, pal *palette) {
	s.onboardingDialog(c, pal)
	s.setupGuideDialog(c, pal)
	s.crashReportDialog(c, pal)
	s.feedbackDialog(c, pal)
}

// hasBlockingGuidanceModal reports whether any guidance modal currently covers the window.
func (s *Shell) hasBlockingGuidanceModal() bool {
	return s.onboarding.open || s.guide.open || s.crash.open || s.feedback.open
}

// setNotificationsEnabled persists Settings.NotificationsEnabled.
func (s *Shell) setNotificationsEnabled(on bool) {
	s.notifEnabled.Store(on)
	s.settings.NotificationsEnabled = app.BoolPtr(on)
	s.saveSettings(s.settings)
}

// setTipsDisabled persists Settings.Tips.Disabled.
func (s *Shell) setTipsDisabled(disabled bool) {
	s.settings.Tips.Disabled = disabled
	s.tips.stepIdx = 0
	s.saveSettings(s.settings)
}

// dismissTip records tipID in Settings.Tips.Dismissed and saves settings.
func (s *Shell) dismissTip(tipID string) {
	s.settings.Tips = s.settings.Tips.WithDismissed(tipID)
	s.tips.stepIdx = 0
	s.saveSettings(s.settings)
}

// resetDismissedTips clears all dismissed tips and re-enables contextual tips.
func (s *Shell) resetDismissedTips() {
	s.settings.Tips = app.TipsSettings{}
	s.tips.active = true
	s.tips.stepIdx = 0
	s.saveSettings(s.settings)
}

// guidanceSettings renders the 引导、通知与反馈 collapsible section in 设置 › 通用.
func (s *Shell) guidanceSettings(c *ui.Context, pal *palette) {
	t := c.Theme()
	summary := "情境提示已开启"
	if s.settings.Tips.Disabled {
		summary = "情境提示已关闭"
	}
	s.collapsibleGroup(c, pal, "other:guidance", "引导、通知与反馈", summary, false, func() {
		prefRow(c, pal, "桌面通知", "任务完成、需要确认或执行出错时提醒", func() {
			on := s.settings.NotificationsOn()
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if toggle(c, &on).Label("启用桌面通知").Changed() {
					s.setNotificationsEnabled(on)
				}
				if s.Notify != nil && on {
					if smallButton(c, btnSecondary, "发送测试通知").Clicked() {
						s.Notify("alcove", "Alcove 通知测试", "", "任务完成或需要确认时，你会在这里收到提醒。")
					}
				}
			})
		})
		prefRow(c, pal, "情境提示", "在页面顶部展示可关闭的功能引导与快捷键提示", func() {
			on := !s.settings.Tips.Disabled
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if toggle(c, &on).Label("显示情境提示").Changed() {
					s.setTipsDisabled(!on)
					if on {
						s.tips.active = true
					}
				}
				if len(s.settings.Tips.Dismissed) > 0 || s.settings.Tips.Disabled {
					if smallButton(c, btnSecondary, "重置提示").Clicked() {
						s.resetDismissedTips()
					}
				}
			})
		})
		prefRow(c, pal, "新手引导与设置清单", "随时重新运行首次启动向导或查看设置完成进度", func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				if smallButton(c, btnSecondary, "打开设置清单").Clicked() {
					s.openSetupGuide()
				}
				if smallButton(c, btnSecondary, "重新运行新手引导").Clicked() {
					s.openOnboarding()
				}
				if s.settings.Onboarding.GuideDismissed {
					if smallButton(c, btnGhost, "在侧栏重新显示清单").Clicked() {
						s.settings.Onboarding.GuideDismissed = false
						s.saveSettings(s.settings)
					}
				}
			})
		})
		prefRow(c, pal, "反馈与崩溃报告", "通过预填 GitHub Issue 反馈问题，或检查本地脱敏崩溃日志", func() {
			ui.Column(c).Gap(4).Grow(1).MinWidth(0).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
					if smallButton(c, btnSecondary, "发送反馈…").Clicked() {
						s.openFeedbackDialog()
					}
					if smallButton(c, btnSecondary, "查看崩溃报告").Clicked() {
						s.openLatestCrashReport()
					}
				})
				if s.crash.emptyNotice != "" {
					ui.Text(c, s.crash.emptyNotice).FontSize(12).TextColor(t.TextMuted)
				}
			})
		})
	})
}

// appendGuidanceCommands registers onboarding, setup guide, feedback, crash report,
// and uninstall cleanup entries in the ⌘K command palette.
func (s *Shell) appendGuidanceCommands(add func(command)) {
	add(command{
		key:   "onboarding",
		alias: "wizard welcome guide",
		icon:  icSparkle,
		title: "新手引导向导",
		sub:   "配置执行者、模型、主题、通知与项目",
		run:   s.openOnboarding,
	})
	add(command{
		key:   "setup-guide",
		alias: "checklist progress",
		icon:  icCheck,
		title: "设置清单与进度",
		sub:   "查看并完成 Alcove 核心设置项",
		run:   s.openSetupGuide,
	})
	add(command{
		key:   "feedback",
		alias: "issue bug feature report",
		icon:  icBulb,
		title: "发送反馈",
		sub:   "预填 GitHub Issue 反馈问题或建议",
		run:   s.openFeedbackDialog,
	})
	add(command{
		key:   "crash-report",
		alias: "crash log panic",
		icon:  icAlert,
		title: "查看崩溃报告",
		sub:   "查看脱敏崩溃日志并生成 Issue",
		run:   s.openLatestCrashReport,
	})
	add(command{
		key:   "uninstall-cleanup",
		alias: "uninstall cleanup hooks cli service cache",
		icon:  icGear,
		title: "设置 › 卸载与清理",
		sub:   "逐项移除钩子、CLI、后台服务与缓存",
		run: func() {
			s.page, s.prefs.tab = PageSettings, tabOther
			s.setSectionOpen("other:uninstall", true)
			s.scanUninstallPlan()
		},
	})
}

// openLatestCrashReport loads logs/crash.log (if any) and opens the crash report dialog.
func (s *Shell) openLatestCrashReport() {
	if s.App == nil {
		return
	}
	s.crash.emptyNotice = ""
	go func() {
		rep, err := s.App.LatestCrashReport()
		s.post(func() {
			if err != nil {
				s.crash.emptyNotice = "读取崩溃日志失败：" + describe(err)
				return
			}
			if rep == nil {
				s.crash.emptyNotice = "目前没有记录到崩溃日志。"
				return
			}
			s.openCrashReportWith(rep)
		})
	}()
}

// scanUninstallPlan refreshes the uninstall inventory in the background.
func (s *Shell) scanUninstallPlan() {
	if s.App == nil || s.cleanup.scanning {
		return
	}
	s.cleanup.scanning = true
	s.cleanup.err = ""
	go func() {
		plan := s.App.BuildUninstallPlan(context.Background())
		s.post(func() {
			s.cleanup.scanning = false
			s.cleanup.loaded = true
			s.cleanup.plan = plan
		})
	}()
}
