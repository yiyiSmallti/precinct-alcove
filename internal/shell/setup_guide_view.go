package shell

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

type setupGuideUI struct {
	open     bool
	selected app.SetupGuideStepID
}

func (s *Shell) openSetupGuide() {
	s.guide = setupGuideUI{open: true, selected: s.setupGuideProgress().NextStepID}
}

func (s *Shell) setupGuideProgress() app.SetupGuideProgress {
	return app.EvaluateSetupGuide(app.SetupGuideInput{
		Settings:        s.settings,
		CredentialCount: len(s.creds),
		ProjectCount:    len(s.projects()),
		TaskCount:       s.taskTotal(),
	})
}

// setupGuideSidebarEntry renders a compact setup checklist progress card in the
// sidebar footer until all items are completed or the user hides it.
func (s *Shell) setupGuideSidebarEntry(c *ui.Context, pal *palette) {
	if !s.startupChecked || s.isRemote() || s.App.HostWindow() || s.settings.Onboarding.GuideDismissed {
		return
	}
	prog := s.setupGuideProgress()
	if prog.AllDone {
		return
	}
	t := c.Theme()
	card := ui.Column(c).Key("setup-guide-sidebar").Margin(0, 0, 8).Padding(8, 12).Gap(4).Radius(radL).
		Background(pal.content.Alpha(0.7)).Border(1, pal.hairline).Cursor(ui.CursorPointer).Focusable().Label(tx("设置清单"))
	if card.Hovered() {
		card.Background(pal.hover)
	}
	dismissed := false
	card.Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icCheck).Size(13, 13).TextColor(t.Accent).Shrink(0)
			ui.Text(c, tx("设置清单")).FontSize(12).FontWeight(600).Grow(1)
			ui.Text(c, fmt.Sprintf("%d/%d", prog.DoneCount, prog.TotalCount)).FontSize(11.5).FontFeatures("tnum").TextColor(t.TextMuted)
			if smallIconButton(c, pal, icClose, tx("隐藏设置清单")).Clicked() {
				dismissed = true
			}
		})
		// Progress bar track
		ui.Row(c).Height(4).Radius(radS).Background(pal.hairline).Clip().Children(func() {
			if prog.Percent > 0 {
				ui.Box(c).Height(4).WidthPercent(float32(prog.Percent)).Background(t.Accent)
			}
		})
	})
	if dismissed {
		s.hideSetupGuide()
		return
	}
	if card.Clicked() {
		s.openSetupGuide()
	}
}

func (s *Shell) hideSetupGuide() {
	s.updateDeviceSettings(func(st *app.Settings) { st.Onboarding.GuideDismissed = true })
}

// reviewStep marks a step whose default suits the user as done.
func (s *Shell) reviewStep(id app.SetupGuideStepID) {
	s.updateDeviceSettings(func(st *app.Settings) { st.Onboarding = st.Onboarding.Review(id) })
}

func (s *Shell) setupGuideDialog(c *ui.Context, pal *palette) {
	if !s.guide.open {
		return
	}
	if s.isRemote() {
		s.guide.open = false // the list is of this device
		return
	}
	t := c.Theme()
	prog := s.setupGuideProgress()
	if s.guide.selected == "" {
		s.guide.selected = prog.NextStepID
	}
	var activeStep app.SetupGuideStep
	for _, st := range prog.Steps {
		if st.ID == s.guide.selected {
			activeStep = st
			break
		}
	}
	if activeStep.ID == "" && len(prog.Steps) > 0 {
		activeStep = prog.Steps[0]
		s.guide.selected = activeStep.ID
	}

	ui.DialogBase(c, &s.guide.open, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.32)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		panel.Key("setup-guide-modal").Width(680).MaxWidthPercent(94).MaxHeightPercent(84).Radius(radXL).Background(pal.content).Border(1, pal.edge).Clip()
		castShadow(panel, pal, shadowFloat)

		// Header
		ui.Row(c).Padding(16, 20, 12).Gap(12).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					heading(c, tx("设置清单"), headingCard)
					ui.Text(c, fmt.Sprintf(tx("已完成 %d / %d（%d%%）"), prog.DoneCount, prog.TotalCount, prog.Percent)).
						FontSize(12).FontFeatures("tnum").TextColor(t.Accent)
				})
				ui.Text(c, tx("每一项都可以以后再做。")).FontSize(12).TextColor(t.TextMuted)
			})
			if !s.settings.Onboarding.GuideDismissed {
				if smallButton(c, btnGhost, tx("从侧栏隐藏")).Clicked() {
					s.hideSetupGuide()
					s.guide.open = false
				}
			}
			if iconButton(c, pal, icClose, tx("关闭设置清单"), false).Clicked() {
				s.guide.open = false
			}
		})

		// Progress bar
		ui.Row(c).Padding(0, 20, 12).Children(func() {
			ui.Row(c).Grow(1).Height(4).Radius(radS).Background(pal.hairline).Clip().Children(func() {
				if prog.Percent > 0 {
					ui.Box(c).Height(4).WidthPercent(float32(prog.Percent)).Background(t.Accent)
				}
			})
		})

		// Split master-detail body
		ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
			// Left checklist column
			ui.Scroll(c).Width(260).Shrink(0).BorderWidth(0, 0, 0, 1).BorderColor(pal.hairline).Children(func() {
				ui.Column(c).Padding(12, 8).Gap(4).Children(func() {
					num := 0
					for _, st := range prog.Steps {
						if !st.Optional {
							num++
						}
						sel := st.ID == activeStep.ID
						row := ui.Row(c).Key("guide-step:"+string(st.ID)).Padding(8, 8).Gap(8).Radius(radM).AlignItems(ui.Center).
							Cursor(ui.CursorPointer).Focusable().Label(tx(st.Title))
						switch {
						case sel:
							row.Background(pal.selected)
						case row.Hovered():
							row.Background(pal.hover)
						}
						row.Children(func() {
							// design-value: 清单圆标: 半径是边长的一半
							mark := ui.Row(c).Size(18, 18).Radius(9).AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
							if st.Done {
								mark.Background(pal.done).Children(func() {
									ui.Icon(c, icCheck).Size(11, 11).TextColor(white)
								})
							} else {
								mark.Border(1, pal.hairline).Children(func() {
									if !st.Optional {
										ui.Text(c, fmt.Sprint(num)).FontSize(11).TextColor(t.TextMuted)
									}
								})
							}
							lbl := ui.Text(c, tx(st.Title)).FontSize(12.5).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							if sel {
								lbl.FontWeight(600)
							}
						})
						if row.Clicked() {
							s.guide.selected = st.ID
						}
					}
				})
			})

			// Right detail pane
			ui.Column(c).Grow(1).MinWidth(0).Padding(20).Gap(12).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					heading(c, tx(activeStep.Title), headingCard)
					if activeStep.Done {
						ui.Text(c, tx("已完成")).FontSize(12).FontWeight(600).TextColor(pal.done)
					} else if activeStep.Optional {
						ui.Text(c, tx("可选")).FontSize(12).TextColor(t.TextMuted)
					} else {
						ui.Text(c, tx("待完成")).FontSize(12).TextColor(pal.waiting)
					}
				})
				ui.Text(c, tx(activeStep.Description)).FontSize(13).TextColor(t.TextMuted)
				ui.Spacer(c)
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					if button(c, btnPrimary, tx(activeStep.ActionLabel)).Clicked() {
						s.runSetupGuideAction(activeStep.ID)
					}
					// What has a default that may be just right.
					switch activeStep.ID {
					case app.StepChooseExecutor, app.StepConfigureNotif, app.StepCustomizeAppearance:
						if !activeStep.Done && button(c, btnSecondary, tx("保持现在这样")).Clicked() {
							s.reviewStep(activeStep.ID)
						}
					}
				})
			})
		})
	})
}

func (s *Shell) runSetupGuideAction(id app.SetupGuideStepID) {
	s.guide.open = false
	switch id {
	case app.StepChooseExecutor:
		s.page, s.prefs.tab = PageSettings, tabAgents
		s.ensureAgents()
	case app.StepConnectModel:
		s.page, s.prefs.tab = PageSettings, tabModel
	case app.StepAddProject:
		s.createWorkspace()
	case app.StepConfigureNotif:
		s.page, s.prefs.tab = PageSettings, tabOther
		s.setSectionOpen("other:guidance", true)
	case app.StepCustomizeAppearance:
		s.page, s.prefs.tab = PageSettings, tabLook
	case app.StepStartTask:
		s.newTaskHere()
	case app.StepMultiProject:
		s.page = PageTasks
	}
}
