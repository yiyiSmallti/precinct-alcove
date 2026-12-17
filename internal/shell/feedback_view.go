package shell

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

type feedbackUI struct {
	open          bool
	catIdx        int // 0=bug, 1=feature, 2=question
	title         string
	description   string
	includeEnv    bool
	includeLogs   bool
	showPreview   bool
	env           app.FeedbackEnv
	redactedLogs  string
	logRedactions int
	copied        bool
	err           string
}

func (s *Shell) openFeedbackDialog() {
	fb := &s.feedback
	fb.open = true
	fb.err = ""
	fb.copied = false
	if !fb.includeEnv && fb.description == "" && fb.title == "" {
		fb.includeEnv = true
	}
	if s.App != nil {
		fb.env = s.App.CollectFeedbackEnv(s.Version)
		fb.redactedLogs, fb.logRedactions = s.App.RedactedRecentLog(0)
	}
}

func (fb *feedbackUI) category() app.FeedbackCategory {
	switch fb.catIdx {
	case 1:
		return app.FeedbackFeature
	case 2:
		return app.FeedbackQuestion
	default:
		return app.FeedbackBug
	}
}

func (fb *feedbackUI) draft() app.FeedbackDraft {
	return app.FeedbackDraft{
		Category:      fb.category(),
		Title:         fb.title,
		Description:   fb.description,
		IncludeEnv:    fb.includeEnv,
		IncludeLogs:   fb.includeLogs,
		Env:           fb.env,
		RedactedLogs:  fb.redactedLogs,
		LogRedactions: fb.logRedactions,
	}
}

func (s *Shell) feedbackDialog(c *ui.Context, pal *palette) {
	fb := &s.feedback
	if !fb.open {
		return
	}
	t := c.Theme()
	ui.DialogBase(c, &fb.open, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.32)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		panel.Key("feedback-modal").Width(580).MaxWidthPercent(94).MaxHeightPercent(86).Radius(radXL).Background(pal.content).Border(1, pal.edge).Clip()
		castShadow(panel, pal, shadowFloat)

		// Header
		ui.Row(c).Padding(16, 20, 12).Gap(12).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				heading(c, "发送反馈", headingCard)
				ui.Text(c, "填写后将在浏览器打开预填的 GitHub Issue，或复制为 Markdown 手动提交。").FontSize(12).TextColor(t.TextMuted)
			})
			if iconButton(c, pal, icClose, "关闭反馈窗口", false).Clicked() {
				fb.open = false
			}
		})

		ui.Scroll(c).Grow(1).Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(16, 20).Gap(12).Children(func() {
				// Newer update reminder (mirrors Orca FeedbackUpdatePrompt)
				if rel := s.updates.release; rel != nil {
					ui.Row(c).Padding(8, 12).Gap(8).Radius(radL).AlignItems(ui.Center).
						Background(t.Accent.Alpha(0.08).Over(pal.content)).Border(1, t.Accent.Alpha(0.2)).Children(func() {
						ui.Text(c, "检测到新版本 "+rel.Version+"，升级后可能已修复你遇到的问题。").FontSize(12).Grow(1)
						if smallButton(c, btnSecondary, "前往更新").Clicked() {
							fb.open = false
							s.page, s.prefs.tab = PageSettings, tabOther
						}
					})
				}

				ui.Column(c).Gap(4).Children(func() {
					ui.Text(c, "反馈类型").FontSize(12.5).FontWeight(500)
					segmentPick(c, pal, "fb-cat", "反馈类型", &fb.catIdx, "问题反馈", "功能建议", "使用咨询")
				})

				ui.Column(c).Gap(4).Children(func() {
					ui.Text(c, "标题（可选）").FontSize(12.5).FontWeight(500)
					textField(c, pal, &fb.title, btnM, true).Placeholder("一句话概括问题或建议")
				})

				ui.Column(c).Gap(4).Children(func() {
					ui.Text(c, "详细描述").FontSize(12.5).FontWeight(500)
					areaField(c, pal, &fb.description, btnM, true).Placeholder("请描述遇到的问题、复现步骤、期望行为，或你的功能建议…").Lines(5, 10)
				})

				ui.Column(c).Gap(8).Children(func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						toggle(c, &fb.includeEnv).Label("附带运行环境信息")
						ui.Text(c, fmt.Sprintf("附带运行环境信息（Alcove %s · %s/%s）", fb.env.AppVersion, fb.env.OS, fb.env.Arch)).
							FontSize(12.5).TextColor(t.TextMuted).Grow(1)
					})
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						toggle(c, &fb.includeLogs).Label("附带近期脱敏日志")
						logLabel := "附带近期运行日志（自动脱敏）"
						if fb.redactedLogs == "" {
							logLabel = "附带近期运行日志（当前无可用日志）"
						}
						ui.Text(c, logLabel).FontSize(12.5).TextColor(t.TextMuted).Grow(1)
						lbl := "预览内容"
						if fb.showPreview {
							lbl = "收起预览"
						}
						if smallButton(c, btnGhost, lbl).Clicked() {
							fb.showPreview = !fb.showPreview
						}
					})
				})

				if fb.showPreview {
					md := app.FormatFeedbackMarkdown(fb.draft())
					well(c, pal).Padding(12).MaxHeight(180).Clip().Children(func() {
						ui.Scroll(c).MaxHeight(156).Children(func() {
							ui.Text(c, strings.TrimSpace(md)).FontSize(11.5).Font(pal.mono).TextColor(t.TextMuted).Selectable()
						})
					})
				}

				if fb.err != "" {
					ui.Text(c, fb.err).FontSize(12).TextColor(t.Danger)
				}
				if fb.copied {
					ui.Text(c, "已将反馈内容复制到剪贴板。").FontSize(12).TextColor(pal.done)
				}
			})
		})

		// Footer
		ui.Row(c).Padding(12, 20).Gap(8).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
			if button(c, btnSecondary, "复制内容").Clicked() {
				if strings.TrimSpace(fb.description) == "" {
					fb.err = "请先填写反馈内容。"
				} else {
					fb.err = ""
					if s.CopyText != nil {
						s.CopyText(app.FormatFeedbackMarkdown(fb.draft()))
					}
					fb.copied = true
				}
			}
			ui.Spacer(c)
			if button(c, btnGhost, "取消").Clicked() {
				fb.open = false
			}
			if button(c, btnPrimary, "打开 GitHub Issue").Clicked() {
				if strings.TrimSpace(fb.description) == "" {
					fb.err = "请先填写反馈内容。"
					return
				}
				fb.err = ""
				d := fb.draft()
				issueURL, truncated := app.BuildFeedbackIssueURL(app.DefaultIssueRepo, d)
				if truncated && s.CopyText != nil {
					s.CopyText(app.FormatFeedbackMarkdown(d))
					fb.copied = true
				}
				openURL(issueURL)
				fb.title = ""
				fb.description = ""
				fb.open = false
			}
		})
	})
}
