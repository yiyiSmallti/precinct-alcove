package shell

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

type feedbackUI struct {
	open        bool
	started     bool // a draft is kept when the window is closed over it
	cat         int
	title       string
	description string
	addEnv      bool
	addLog      bool
	env         app.FeedbackEnv
	logLoading  bool
	log         string
	logNote     string // why there is no log to add
	sent        issueSend
	err         string
}

var feedbackCategories = []app.FeedbackCategory{app.FeedbackBug, app.FeedbackFeature, app.FeedbackQuestion}

func (s *Shell) openFeedback() {
	fb := &s.feedback
	if !fb.started {
		*fb = feedbackUI{started: true, addEnv: true}
	}
	// The log is read again, and asked for again, each time.
	fb.open, fb.addLog, fb.log, fb.logNote = true, false, "", ""
	fb.sent, fb.err = issueSend{}, ""
	if s.App != nil {
		fb.env = s.App.FeedbackEnv(s.Version, *s.deviceSettings())
	}
}

// loadFeedbackLog reads and redacts the log once the user wants it along.
func (s *Shell) loadFeedbackLog() {
	fb := &s.feedback
	if s.App == nil || fb.logLoading {
		return
	}
	fb.logLoading, fb.logNote = true, ""
	go func() {
		text, _, err := s.App.FeedbackLog()
		s.post(func() {
			fb.logLoading = false
			fb.log = text
			switch {
			case err != nil:
				fb.addLog = false
				fb.logNote = tx("读不到系统凭据库或日志，没法确认日志里有没有密钥，所以不能带上：") + describe(err)
			case text == "":
				fb.addLog = false
				fb.logNote = tx("还没有运行日志。")
			}
		})
	}()
}

func (fb *feedbackUI) issue() app.Issue {
	f := app.Feedback{Category: feedbackCategories[min(max(fb.cat, 0), len(feedbackCategories)-1)], Title: fb.title, Description: fb.description}
	if fb.addEnv {
		f.Env = &fb.env
	}
	if fb.addLog {
		f.Log = fb.log
	}
	return f.Issue()
}

// ready reports whether the form can be sent, and says what is missing.
func (fb *feedbackUI) ready() bool {
	fb.err = ""
	if strings.TrimSpace(fb.description) == "" {
		fb.err = tx("先写一点内容。")
	}
	return fb.err == ""
}

func (s *Shell) feedbackDialog(c *ui.Context, pal *palette) {
	fb := &s.feedback
	if !fb.open {
		return
	}
	t := c.Theme()
	ui.DialogBase(c, &fb.open, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.32)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		panel.Key("feedback-modal").Width(580).MaxWidthPercent(94).MaxHeightPercent(90).Radius(radXL).Background(pal.content).Border(1, pal.edge).Clip()
		castShadow(panel, pal, shadowFloat)

		ui.Row(c).Padding(16, 20, 12).Gap(12).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				heading(c, tx("发送反馈"), headingCard)
				ui.Text(c, tx("在浏览器里打开填好的 GitHub Issue，由你提交。需要一个 GitHub 账号。")).FontSize(12).TextColor(t.TextMuted)
			})
			if iconButton(c, pal, icClose, tx("关闭反馈"), false).Clicked() {
				fb.open = false
			}
		})

		ui.Scroll(c).Grow(1).Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(16, 20).Gap(12).Children(func() {
				if v := s.newerVersion(); v != "" {
					well(c, pal).Padding(8, 12).Children(func() {
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Text(c, fmt.Sprintf(tx("有新版本 %s，你遇到的问题也许已经修好了。"), v)).FontSize(12.5).Grow(1).MinWidth(0)
							if smallButton(c, btnSecondary, tx("去更新")).Clicked() {
								fb.open = false
								s.page, s.prefs.tab = PageSettings, tabOther
							}
						})
					})
				}
				segmentPick(c, pal, "feedback-kind", tx("反馈类型"), &fb.cat, tx("遇到问题"), tx("提建议"), tx("想问问"))
				textField(c, pal, &fb.title, btnM, true).Label(tx("标题")).Placeholder(tx("标题（可选）"))
				areaField(c, pal, &fb.description, btnM, true).Label(tx("反馈内容")).Placeholder(tx("发生了什么？怎样能再遇到？你希望它怎么样？")).Lines(4, 10)
				issueOption(c, &fb.addEnv, tx("带上 Alcove 版本和系统"))
				if issueOption(c, &fb.addLog, tx("带上最近的运行日志")).Changed() && fb.addLog {
					s.loadFeedbackLog()
				}
				if fb.logLoading {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Spinner(c).Size(12, 12)
						ui.Text(c, tx("正在读取日志并脱敏…")).FontSize(12).TextColor(t.TextMuted)
					})
				}
				if fb.logNote != "" {
					ui.Text(c, fb.logNote).FontSize(12).TextColor(t.TextMuted)
				}
				issuePreview(c, pal, fb.issue())
				if fb.err != "" && strings.TrimSpace(fb.description) == "" {
					ui.Text(c, fb.err).FontSize(12).TextColor(t.Danger)
				}
				issueResult(c, pal, fb.sent)
			})
		})

		ui.Row(c).Padding(12, 20).Gap(8).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
			// Until the log is in the preview, neither button has all of it.
			idle := !fb.logLoading
			if usableButton(c, btnSecondary, tx("复制内容"), idle).Clicked() && idle && fb.ready() {
				s.copyIssue(fb.issue(), &fb.sent)
			}
			ui.Spacer(c)
			if fb.sent.opened {
				if button(c, btnGhost, tx("完成")).Clicked() {
					*fb = feedbackUI{}
				}
			} else if button(c, btnGhost, tx("取消")).Clicked() {
				fb.open = false
			}
			if usableButton(c, btnPrimary, tx("在浏览器里打开"), idle).Clicked() && idle && fb.ready() {
				s.openIssue(fb.issue(), &fb.sent)
			}
		})
	})
}

// newerVersion is a later version that can be had now, "" when none is known.
func (s *Shell) newerVersion() string {
	u := &s.updates
	switch {
	case u.installed != "":
		return u.installed
	case u.release != nil:
		return u.release.Version
	}
	return ""
}
