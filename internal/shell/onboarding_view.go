package shell

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
)

const (
	obStepModel         = 0
	obStepTheme         = 1
	obStepNotifications = 2
	obStepCount         = 3
)

var onboardingStepTitles = [obStepCount]string{
	"模型服务",
	"外观主题",
	"桌面通知",
}

// onboardingStepIDs are the steps as the 设置清单 knows them.
var onboardingStepIDs = [obStepCount]app.SetupGuideStepID{
	app.StepConnectModel,
	app.StepCustomizeAppearance,
	app.StepConfigureNotif,
}

type onboardingUI struct {
	open        bool
	step        int
	skipConfirm bool
	// Model step: one service's key.
	providerIdx int
	keyInput    string
	baseURL     string
	modelInput  string
	savingCred  bool
	credErr     string
	credSaved   string
}

type obProviderOption struct {
	id      string
	name    string
	needURL bool
	hint    string
}

var onboardingProviders = []obProviderOption{
	{id: "deepseek-official", name: "DeepSeek", hint: "DeepSeek API Key"},
	{id: "openai", name: "OpenAI", hint: "OpenAI API Key"},
	{id: "anthropic", name: "Anthropic", hint: "Anthropic API Key"},
	{id: credentials.ZaiCodingCN, name: "智谱 GLM", hint: "智谱 API Key"},
	{id: credentials.Custom, name: "OpenAI 兼容接口", needURL: true, hint: "密钥（接口不需要就留空）"},
}

func (s *Shell) openOnboarding() {
	if s.isRemote() {
		s.notice = tx("新手引导设置的是这台电脑，先切回本机。")
		return
	}
	o := s.settings.Onboarding
	step := 0
	if !o.Completed && !o.Skipped {
		step = onboardingResumeStep(o)
	}
	s.onboarding = onboardingUI{open: true, step: step}
}

// onboardingResumeStep maps persisted progress to the current wizard's
// step: Step names the step directly, while LastStep is the old five-step
// wizard's number (0 executor, 1 model, 2 theme, 3 notifications, 4 project)
// mapped to the three steps that remain.
func onboardingResumeStep(o app.OnboardingSettings) int {
	if o.Step != "" {
		if i := slices.Index(onboardingStepIDs[:], o.Step); i >= 0 {
			return i
		}
		return 0
	}
	oldSteps := [5]int{obStepModel, obStepModel, obStepTheme, obStepNotifications, obStepNotifications}
	if o.LastStep >= 0 && o.LastStep < len(oldSteps) {
		return oldSteps[o.LastStep]
	}
	return min(max(o.LastStep, 0), obStepCount-1)
}

// closeOnboarding ends the wizard, done or skipped. What was chosen on the
// way is saved already.
func (s *Shell) closeOnboarding(skipped bool) {
	now := s.nowT().UTC().Format(time.RFC3339)
	step := s.onboarding.step
	s.onboarding = onboardingUI{}
	s.updateDeviceSettings(func(st *app.Settings) {
		o := &st.Onboarding
		o.LastStep, o.Step = 0, ""
		switch {
		case !skipped:
			o.Completed, o.Skipped, o.CompletedAt = true, false, now
			if step == obStepNotifications {
				o.Reviewed = st.Onboarding.Review(app.StepConfigureNotif).Reviewed
			}
		case !o.Completed:
			o.Skipped = true
		}
	})
	if !skipped {
		if ps := s.projects(); len(ps) > 0 {
			s.openPersonalWorkspace(ps[len(ps)-1].ID)
		}
	}
}

// goOnboardingStep shows a step; the next start goes on from it.
func (s *Shell) goOnboardingStep(step int) {
	step = min(max(step, 0), obStepCount-1)
	s.onboarding.step = step
	s.updateDeviceSettings(func(st *app.Settings) {
		st.Onboarding.LastStep = 0
		st.Onboarding.Step = onboardingStepIDs[step]
	})
}

// nextOnboardingStep leaves a step with 下一步: what it shows is what the
// user wants, a default included.
func (s *Shell) nextOnboardingStep() {
	ob := &s.onboarding
	step := ob.step
	if step >= obStepCount-1 {
		return
	}
	ob.step = step + 1
	s.updateDeviceSettings(func(st *app.Settings) {
		st.Onboarding.LastStep = 0
		st.Onboarding.Step = onboardingStepIDs[step+1]
		switch step {
		case obStepTheme:
			st.Onboarding = st.Onboarding.Review(app.StepCustomizeAppearance)
		}
	})
}

func (s *Shell) onboardingDialog(c *ui.Context, pal *palette) {
	if !s.onboarding.open {
		return
	}
	if s.isRemote() {
		s.onboarding.open = false // it sets up this device
		return
	}
	t := c.Theme()
	ob := &s.onboarding
	open := true
	ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.38)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		panel.Key("onboarding-modal").Width(680).MaxWidthPercent(94).MaxHeightPercent(88).Radius(radXL).Background(pal.content).Border(1, pal.edge).Clip()
		castShadow(panel, pal, shadowFloat)

		// Header
		ui.Row(c).Padding(16, 20, 12).Gap(12).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			alcoveMark(c, pal, 24)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				heading(c, tx("欢迎使用 Alcove"), headingCard)
				ui.Text(c, tx("几步就能设好，以后都能在设置里改。")).FontSize(12).TextColor(t.TextMuted)
			})
			if !ob.skipConfirm {
				if smallButton(c, btnGhost, tx("跳过引导")).Clicked() {
					ob.skipConfirm = true
				}
			}
		})

		// Stepper bar
		ui.Row(c).Padding(12, 20).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			prog := s.setupGuideProgress()
			for i, rawTitle := range onboardingStepTitles {
				title := tx(rawTitle)
				active := i == ob.step
				// Set up, not merely gone past.
				done := !active && slices.ContainsFunc(prog.Steps, func(st app.SetupGuideStep) bool { return st.ID == onboardingStepIDs[i] && st.Done })
				stepRow := ui.Row(c).Key(fmt.Sprintf("ob-step:%d", i)).Gap(4).Padding(4, 8).Radius(radM).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().Label(title)
				switch {
				case active:
					stepRow.Background(t.Accent.Alpha(0.14).Over(pal.content))
				case stepRow.Hovered():
					stepRow.Background(pal.hover)
				}
				stepRow.Children(func() {
					// design-value: 步骤编号圆标: 半径是边长的一半
					badge := ui.Row(c).Size(18, 18).Radius(9).AlignItems(ui.Center).Justify(ui.Center)
					switch {
					case done:
						badge.Background(pal.done).Children(func() {
							ui.Icon(c, icCheck).Size(11, 11).TextColor(white)
						})
					case active:
						badge.Background(t.Accent).Children(func() {
							ui.Text(c, fmt.Sprint(i+1)).FontSize(11).FontWeight(600).TextColor(t.AccentText)
						})
					default:
						badge.Border(1, pal.hairline).Children(func() {
							ui.Text(c, fmt.Sprint(i+1)).FontSize(11).TextColor(t.TextMuted)
						})
					}
					lbl := ui.Text(c, title).FontSize(12)
					if active {
						lbl.FontWeight(600).TextColor(t.Text)
					} else {
						lbl.TextColor(t.TextMuted)
					}
				})
				if stepRow.Clicked() {
					ob.skipConfirm = false
					s.goOnboardingStep(i)
				}
			}
		})

		// Skip confirmation banner or step content
		ui.Scroll(c).Grow(1).Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(20, 20).Gap(16).Children(func() {
				if ob.skipConfirm {
					s.onboardingSkipConfirmBody(c, pal)
					return
				}
				switch ob.step {
				case obStepModel:
					s.onboardingModelStep(c, pal)
				case obStepTheme:
					s.onboardingThemeStep(c, pal)
				case obStepNotifications:
					s.onboardingNotificationsStep(c, pal)
				}
			})
		})

		// Footer
		if !ob.skipConfirm {
			ui.Row(c).Padding(12, 20).Gap(8).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
				if ob.step > 0 {
					if button(c, btnSecondary, tx("上一步")).Clicked() {
						s.goOnboardingStep(ob.step - 1)
					}
				}
				ui.Spacer(c)
				if ob.step < obStepCount-1 {
					if button(c, btnGhost, tx("跳过此步")).Clicked() {
						s.goOnboardingStep(ob.step + 1)
					}
					if button(c, btnPrimary, tx("下一步")).Clicked() {
						s.nextOnboardingStep()
					}
				} else {
					if button(c, btnPrimary, tx("开始使用")).Clicked() {
						s.closeOnboarding(false)
					}
				}
			})
		}
	})
	if !open {
		// Esc or a click outside: not a wish to skip it all until said so.
		ob.skipConfirm = true
	}
}

func (s *Shell) onboardingSkipConfirmBody(c *ui.Context, pal *palette) {
	t := c.Theme()
	cardBox(c, pal, cardPlain).Padding(16).Gap(12).Children(func() {
		heading(c, tx("确定要跳过新手引导吗？"), headingCard)
		ui.Text(c, fmt.Sprintf(tx("以后可以在 设置 › 通用 里再打开，或者按 %s 搜「新手引导」。已经选好的会保留。"), keyHint("K", false))).FontSize(13).TextColor(t.TextMuted)
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if button(c, btnPrimary, tx("继续引导")).Clicked() {
				s.onboarding.skipConfirm = false
			}
			if button(c, btnSecondary, tx("确认跳过")).Clicked() {
				s.closeOnboarding(true)
			}
		})
	})
}

func (s *Shell) onboardingModelStep(c *ui.Context, pal *palette) {
	t := c.Theme()
	ob := &s.onboarding
	ui.Column(c).Gap(4).Children(func() {
		heading(c, tx("连接模型服务"), headingCard)
		ui.Text(c, tx("内置执行者需要一个模型服务。密钥只存在这台电脑的系统凭据库里，用时直接发给这个服务。")).FontSize(13).TextColor(t.TextMuted)
	})

	if len(s.creds) > 0 {
		cardBox(c, pal, cardPlain).Padding(12, 16).Gap(8).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icCheck).Size(14, 14).TextColor(pal.done)
				ui.Text(c, txn("已添加 %d 个模型服务", len(s.creds))).FontSize(13).FontWeight(600)
			})
			for _, cr := range s.creds {
				cur := cr.ID == s.settings.DefaultCredential
				row := ui.Row(c).Key("ob-cred:"+cr.ID).Padding(4, 8).Radius(radM).AlignItems(ui.Center).Gap(8).Cursor(ui.CursorPointer).Focusable().Label(tx(cr.Label))
				if cur {
					row.Background(pal.selected)
				}
				row.Children(func() {
					ui.Text(c, tx(cr.Label)).FontSize(13).Grow(1)
					if cur {
						ui.Text(c, tx("默认")).FontSize(12).TextColor(t.Accent)
					}
				})
				if row.Clicked() && !cur {
					s.updateDeviceSettings(func(st *app.Settings) { st.DefaultCredential = cr.ID })
				}
			}
		})
	}

	// Quick-connect inline form
	cardBox(c, pal, cardPlain).Padding(16).Gap(12).Children(func() {
		ui.Text(c, tx("添加一个服务")).FontSize(13).FontWeight(600)
		labels := make([]string, len(onboardingProviders))
		for i, p := range onboardingProviders {
			labels[i] = tx(p.name)
		}
		segmentPick(c, pal, "ob-provider", tx("模型服务商"), &ob.providerIdx, labels...)
		prov := onboardingProviders[min(max(ob.providerIdx, 0), len(onboardingProviders)-1)]

		ui.Column(c).Gap(8).Children(func() {
			if prov.needURL {
				textField(c, pal, &ob.baseURL, btnM, !ob.savingCred).Label(tx("接口地址")).Placeholder(tx("接口地址，如 https://api.example.com/v1"))
				textField(c, pal, &ob.modelInput, btnM, !ob.savingCred).Label(tx("模型名称")).Placeholder(tx("模型名称"))
			}
			textField(c, pal, &ob.keyInput, btnM, !ob.savingCred).Label(tx("密钥")).Password().Placeholder(tx(prov.hint))
		})

		if ob.credErr != "" {
			ui.Text(c, ob.credErr).FontSize(12).TextColor(t.Danger)
		}
		if ob.credSaved != "" {
			ui.Text(c, ob.credSaved).FontSize(12).TextColor(pal.done)
		}

		canSave := !ob.savingCred && strings.TrimSpace(ob.keyInput) != ""
		if prov.needURL {
			canSave = !ob.savingCred && strings.TrimSpace(ob.baseURL) != "" && strings.TrimSpace(ob.modelInput) != ""
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if usableButton(c, btnSecondary, tx("保存"), canSave).Clicked() && canSave {
				s.saveOnboardingCredential(prov)
			}
			if ob.savingCred {
				ui.Spinner(c).Size(12, 12)
			}
			ui.Spacer(c)
			// Closed but not finished: the next start goes on from here.
			if button(c, btnGhost, tx("在设置里添加其它服务")).Clicked() {
				s.updateDeviceSettings(func(st *app.Settings) {
					st.Onboarding.LastStep = 0
					st.Onboarding.Step = onboardingStepIDs[obStepModel]
				})
				ob.open = false
				s.page, s.prefs.tab = PageSettings, tabModel
			}
		})
	})
}

func (s *Shell) saveOnboardingCredential(prov obProviderOption) {
	ob := &s.onboarding
	key, baseURL, model := strings.TrimSpace(ob.keyInput), strings.TrimSpace(ob.baseURL), strings.TrimSpace(ob.modelInput)
	ob.savingCred, ob.credErr, ob.credSaved = true, "", ""
	go func() {
		var cr *credentials.Credential
		var err error
		if prov.needURL {
			cr, err = s.App.Creds.AddCustom(prov.name, baseURL, "openai-completions", key, model)
		} else {
			cr, err = s.App.Creds.Add(prov.name, prov.id, "", key, "")
		}
		if err == nil {
			s.reload()
		}
		s.post(func() {
			ob.savingCred = false
			if err != nil {
				ob.credErr = tx("没有保存：") + describe(err)
				return
			}
			ob.keyInput, ob.baseURL, ob.modelInput = "", "", ""
			ob.credSaved = fmt.Sprintf(tx("已保存 %s 的设置，第一次用它时才会连接。"), tx(cr.Label))
			if s.settings.DefaultCredential == "" {
				s.updateDeviceSettings(func(st *app.Settings) { st.DefaultCredential = cr.ID })
			}
		})
	}()
}

func (s *Shell) onboardingThemeStep(c *ui.Context, pal *palette) {
	t := c.Theme()
	ap := s.settings.Appearance
	ui.Column(c).Gap(4).Children(func() {
		heading(c, tx("选择外观主题"), headingCard)
		ui.Text(c, tx("选了马上生效。更多选项在 设置 › 外观。")).FontSize(13).TextColor(t.TextMuted)
	})

	cardBox(c, pal, cardPlain).Padding(16).Gap(16).Children(func() {
		ui.Column(c).Gap(8).Children(func() {
			ui.Text(c, tx("外观模式")).FontSize(13).FontWeight(600)
			ui.Row(c).Gap(12).Children(func() {
				for _, m := range []struct{ id, label string }{{"", tx("跟随系统")}, {"light", tx("浅色")}, {"dark", tx("深色")}} {
					if modeCard(c, pal, ap, m.id, m.label, ap.Mode == m.id) {
						ap.Mode = m.id
						s.setAppearance(ap)
					}
				}
			})
		})
		ui.Column(c).Gap(8).Children(func() {
			ui.Text(c, tx("主题色")).FontSize(13).FontWeight(600)
			ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				cur := institutionHex(ap)
				for i, in := range institutions {
					d := derive(in.hex)
					col := d.light
					if t.Dark {
						col = d.dark
					}
					if swatch(c, pal, "ob-accent-"+in.hex, tx(in.name), col, cur == in.hex) {
						ap.Accent = in.hex
						if i == 0 {
							ap.Accent = ""
						}
						s.setAppearance(ap)
					}
				}
			})
		})
	})
}

func (s *Shell) onboardingNotificationsStep(c *ui.Context, pal *palette) {
	t := c.Theme()
	ui.Column(c).Gap(4).Children(func() {
		heading(c, tx("桌面通知"), headingCard)
		ui.Text(c, tx("Alcove 不在最前面时，有新消息或有事等你确认就用系统通知提醒你。第一次发送时系统可能会问你是否允许。")).FontSize(13).TextColor(t.TextMuted)
	})
	cardBox(c, pal, cardPlain).Padding(16).Children(func() {
		s.notificationControl(c)
	})
}
