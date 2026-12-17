package shell

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

type crashReportUI struct {
	open        bool
	report      *app.CrashReport
	notes       string
	includeLogs bool
	showLogs    bool
	copied      bool
	openedHint  string
	emptyNotice string
}

func (s *Shell) openCrashReportWith(rep *app.CrashReport) {
	if rep == nil {
		return
	}
	s.crash.open = true
	s.crash.report = rep
	s.crash.notes = ""
	s.crash.includeLogs = true
	s.crash.showLogs = true
	s.crash.copied = false
	s.crash.openedHint = ""
	s.crash.emptyNotice = ""
}

func (s *Shell) acknowledgeAndCloseCrash() {
	rep := s.crash.report
	s.crash.open = false
	if rep != nil && s.App != nil {
		r := *rep
		go func() {
			_ = s.App.AcknowledgeCrashReport(r)
		}()
	}
}

func (s *Shell) crashReportDialog(c *ui.Context, pal *palette) {
	cr := &s.crash
	if !cr.open || cr.report == nil {
		return
	}
	t := c.Theme()
	rep := *cr.report
	open := true
	ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.36)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		panel.Key("crash-report-modal").Width(620).MaxWidthPercent(94).MaxHeightPercent(86).Radius(radXL).Background(pal.content).Border(1, pal.edge).Clip()
		castShadow(panel, pal, shadowFloat)

		// Header
		ui.Row(c).Padding(16, 20, 12).Gap(12).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			ui.Icon(c, icAlert).Size(18, 18).TextColor(t.Danger).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				heading(c, "上次运行意外退出", headingCard)
				meta := fmt.Sprintf("Alcove %s · %s/%s · 已脱敏 %d 处敏感信息", rep.AppVersion, rep.OS, rep.Arch, rep.Redactions)
				if !rep.DetectedAt.IsZero() {
					meta = rep.DetectedAt.Local().Format("2006-01-02 15:04") + " · " + meta
				}
				ui.Text(c, meta).FontSize(12).TextColor(t.TextMuted)
			})
			if iconButton(c, pal, icClose, "关闭崩溃报告", false).Clicked() {
				s.acknowledgeAndCloseCrash()
			}
		})

		// Body
		ui.Scroll(c).Grow(1).Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(16, 20).Gap(12).Children(func() {
				ui.Text(c, "Alcove 检测到上次运行留下了一份崩溃日志。你可以复制脱敏后的报告，或在浏览器打开预填的 GitHub Issue 提交反馈（不会自动上传任何数据）。").
					FontSize(13).TextColor(t.TextMuted)

				if rep.Summary != "" {
					well(c, pal).Padding(8, 12).Gap(4).Children(func() {
						ui.Text(c, "崩溃摘要").FontSize(11.5).FontWeight(600).TextColor(t.TextMuted)
						ui.Text(c, rep.Summary).FontSize(12.5).Font(pal.mono).Selectable()
					})
				}

				ui.Column(c).Gap(4).Children(func() {
					ui.Text(c, "补充说明（可选）").FontSize(12.5).FontWeight(500)
					areaField(c, pal, &cr.notes, btnM, true).Placeholder("崩溃前你正在做什么？复现步骤是什么？").Lines(3, 6)
				})

				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					toggle(c, &cr.includeLogs).Label("附带脱敏后的崩溃日志与近期运行日志")
					ui.Text(c, "附带脱敏后的崩溃日志与近期运行日志").FontSize(12.5).Grow(1)
					lbl := "收起日志"
					if !cr.showLogs {
						lbl = "展开脱敏日志"
					}
					if smallButton(c, btnGhost, lbl).Clicked() {
						cr.showLogs = !cr.showLogs
					}
				})

				if rep.KeychainSkipped {
					ui.Text(c, "提示：读取系统钥匙串失败，已使用正则模式和主目录路径规则完成脱敏；提交前请再次确认日志内容。").
						FontSize(12).TextColor(pal.waiting)
				}

				if cr.showLogs {
					preview := app.FormatCrashReportMarkdown(rep, cr.notes, cr.includeLogs)
					well(c, pal).Padding(12).MaxHeight(240).Clip().Children(func() {
						ui.Scroll(c).MaxHeight(216).Children(func() {
							ui.Text(c, strings.TrimSpace(preview)).FontSize(11.5).Font(pal.mono).TextColor(t.TextMuted).Selectable()
						})
					})
				}

				if cr.copied {
					ui.Text(c, "已将脱敏崩溃报告复制到剪贴板。").FontSize(12).TextColor(pal.done)
				}
				if cr.openedHint != "" {
					ui.Text(c, cr.openedHint).FontSize(12).TextColor(t.Accent)
				}
			})
		})

		// Footer
		ui.Row(c).Padding(12, 20).Gap(8).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
			if button(c, btnSecondary, "复制报告").Clicked() {
				md := app.FormatCrashReportMarkdown(rep, cr.notes, cr.includeLogs)
				if s.CopyText != nil {
					s.CopyText(md)
				}
				cr.copied = true
			}
			ui.Spacer(c)
			if button(c, btnGhost, "忽略").Clicked() {
				s.acknowledgeAndCloseCrash()
			}
			if button(c, btnPrimary, "在浏览器打开 GitHub Issue").Clicked() {
				issueURL, truncated := app.BuildCrashIssueURL(app.DefaultIssueRepo, rep, cr.notes, cr.includeLogs)
				if truncated && s.CopyText != nil {
					s.CopyText(app.FormatCrashReportMarkdown(rep, cr.notes, cr.includeLogs))
					cr.copied = true
				}
				openURL(issueURL)
				s.acknowledgeAndCloseCrash()
			}
		})
	})
	if !open {
		s.acknowledgeAndCloseCrash()
	}
}
