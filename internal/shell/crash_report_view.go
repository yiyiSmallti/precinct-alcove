package shell

import (
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

type crashReportUI struct {
	open     bool
	startup  bool // shown by itself at start: the wizard may follow
	loading  bool
	report   app.CrashReport
	notes    string
	addCrash bool
	addLog   bool
	sent     issueSend
	none     string // why 查看上次崩溃 opened nothing
}

func (s *Shell) openCrashReport(rep *app.CrashReport, startup bool) {
	s.crash = crashReportUI{open: true, startup: startup, report: *rep, addCrash: true}
}

// openLatestCrash opens the last crash there is a log of.
func (s *Shell) openLatestCrash() {
	if s.App == nil || s.crash.loading {
		return
	}
	s.crash.loading, s.crash.none = true, ""
	go func() {
		rep, err := s.App.LatestCrash()
		s.post(func() {
			s.crash.loading = false
			switch {
			case err != nil:
				s.crash.none = tx("读不了崩溃日志：") + describe(err)
			case rep == nil:
				s.crash.none = tx("没有崩溃记录。")
			default:
				s.openCrashReport(rep, false)
			}
		})
	}()
}

func (s *Shell) closeCrashReport() {
	startup := s.crash.startup
	s.crash = crashReportUI{}
	if startup {
		s.startOnboarding()
	}
}

func (s *Shell) crashReportDialog(c *ui.Context, pal *palette) {
	cr := &s.crash
	if !cr.open {
		return
	}
	t := c.Theme()
	rep := &cr.report
	open := true
	ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
		is := rep.Issue(cr.notes, cr.addCrash, cr.addLog)
		backdrop.Background(black.Alpha(0.36)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		panel.Key("crash-report-modal").Width(620).MaxWidthPercent(94).MaxHeightPercent(90).Radius(radXL).Background(pal.content).Border(1, pal.edge).Clip()
		castShadow(panel, pal, shadowFloat)

		ui.Row(c).Padding(16, 20, 12).Gap(12).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			ui.Icon(c, icAlert).Size(18, 18).TextColor(t.Danger).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				title := tx("Alcove 上次意外退出了")
				if !cr.startup {
					title = tx("上次崩溃")
				}
				heading(c, title, headingCard)
				meta := rep.At.Local().Format("2006-01-02 15:04")
				if rep.Version != "" {
					meta += " · Alcove " + rep.Version
				}
				ui.Text(c, meta).FontSize(12).TextColor(t.TextMuted)
			})
			if iconButton(c, pal, icClose, tx("关闭崩溃报告"), false).Clicked() {
				open = false
			}
		})

		ui.Scroll(c).Grow(1).Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(16, 20).Gap(12).Children(func() {
				ui.Text(c, tx("愿意的话，可以把经过告诉开发者。Alcove 不会自己上传任何东西：下面的内容由你看过，再到浏览器里提交。")).FontSize(13).TextColor(t.TextMuted)
				ui.Column(c).Gap(4).Children(func() {
					ui.Text(c, tx("当时在做什么（可选）")).FontSize(12.5).FontWeight(500)
					areaField(c, pal, &cr.notes, btnM, true).Label(tx("当时在做什么")).Placeholder(tx("比如：正在切换任务")).Lines(2, 5)
				})
				if rep.Unredacted {
					ui.Text(c, tx("读不到系统凭据库，没法确认日志里有没有密钥，所以没有带上日志。")).FontSize(12).TextColor(pal.waiting)
				} else {
					issueOption(c, &cr.addCrash, tx("带上崩溃日志"))
					if rep.AppLog != "" {
						issueOption(c, &cr.addLog, tx("带上崩溃前后的运行日志"))
					}
				}
				issuePreview(c, pal, is)
				issueResult(c, pal, cr.sent)
			})
		})

		ui.Row(c).Padding(12, 20).Gap(8).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
			if button(c, btnSecondary, tx("复制报告")).Clicked() {
				s.copyIssue(is, &cr.sent)
			}
			if s.Reveal != nil && button(c, btnGhost, tx("显示原始日志")).Clicked() {
				reveal, path := s.Reveal, rep.LogPath
				go reveal(path)
			}
			ui.Spacer(c)
			if button(c, btnGhost, tx("关闭")).Clicked() {
				open = false
			}
			if button(c, btnPrimary, tx("在浏览器里打开")).Clicked() {
				s.openIssue(is, &cr.sent)
			}
		})
	})
	if !open {
		s.closeCrashReport()
	}
}

// issueOption is one part of an issue the user adds or leaves out.
func issueOption(c *ui.Context, on *bool, label string) ui.Element {
	var tg ui.Element
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		tg = toggle(c, on).Label(label)
		ui.Text(c, label).FontSize(12.5).Grow(1).MinWidth(0)
	})
	return tg
}
