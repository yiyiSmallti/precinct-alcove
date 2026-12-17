package shell

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

const (
	obStepExecutor      = 0
	obStepModel         = 1
	obStepTheme         = 2
	obStepNotifications = 3
	obStepProject       = 4
	obStepCount         = 5
)

var onboardingStepTitles = [obStepCount]string{
	"执行者",
	"模型服务",
	"外观主题",
	"桌面通知",
	"添加项目",
}

type onboardingUI struct {
	open        bool
	step        int
	skipConfirm bool
	// Executor step
	selectedExecutor string
	// Model step inline quick-connect form
	providerIdx int
	keyInput    string
	baseURL     string
	modelInput  string
	labelInput  string
	savingCred  bool
	credErr     string
	credSaved   string
	// Theme step baseline for skip/restore
	baselineSet bool
	baseline    app.Appearance
	// Notifications step
	notifTested bool
	// Project step
	manualDir string
	projBusy  bool
	projErr   string
	projAdded string
}

type obProviderOption struct {
	id      string
	name    string
	needURL bool
	hint    string
}

var onboardingProviders = []obProviderOption{
	{id: "deepseek-official", name: "DeepSeek", hint: "填写 DeepSeek API Key"},
	{id: "openai", name: "OpenAI", hint: "填写 OpenAI API Key"},
	{id: "anthropic", name: "Anthropic", hint: "填写 Anthropic API Key"},
	{id: credentials.ZaiCodingCN, name: "智谱 GLM", hint: "填写智谱 API Key"},
	{id: credentials.Custom, name: "自定义兼容接口", needURL: true, hint: "填写兼容 OpenAI 协议的接口密钥（可留空）"},
}

func (s *Shell) openOnboarding() {
	ob := &s.onboarding
	ob.open = true
	ob.skipConfirm = false
	ob.step = min(max(s.settings.Onboarding.LastStep, 0), obStepCount-1)
	if s.settings.Onboarding.Completed {
		ob.step = 0
	}
	ob.selectedExecutor = s.settings.DefaultRuntime
	if ob.selectedExecutor == "" {
		ob.selectedExecutor = alrt.KindIndex
	}
	ob.baseline = s.settings.Appearance
	ob.baselineSet = true
	ob.credErr, ob.credSaved = "", ""
	ob.projErr, ob.projAdded = "", ""
	ob.notifTested = false
	s.ensureAgents()
}

func (s *Shell) finishOnboarding(skipped bool) {
	ob := &s.onboarding
	st := s.settings
	st.Onboarding.LastStep = ob.step
	if skipped {
		st.Onboarding.Skipped = true
	} else {
		st.Onboarding.Completed = true
		st.Onboarding.Skipped = false
		st.Onboarding.CompletedAt = s.nowT().UTC().Format(time.RFC3339)
	}
	if ob.selectedExecutor != "" {
		st.DefaultRuntime = ob.selectedExecutor
	}
	ob.open = false
	ob.skipConfirm = false
	s.settings = st
	s.saveSettings(st)
	if !skipped {
		if ps := s.projects(); len(ps) > 0 {
			s.page, s.curWS, s.curProj = pageWS+ps[0].ID, ps[0].ID, ps[0].ID
		} else if s.scratchID != "" {
			s.page, s.curWS = pageWS+s.scratchID, s.scratchID
		}
	}
}

func (s *Shell) onboardingDialog(c *ui.Context, pal *palette) {
	if !s.onboarding.open {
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
				heading(c, "欢迎使用 Alcove", headingCard)
				ui.Text(c, "只需几步完成基础设置，每一步都可随时在设置中修改。").FontSize(12).TextColor(t.TextMuted)
			})
			if !ob.skipConfirm {
				if smallButton(c, btnGhost, "跳过引导").Clicked() {
					ob.skipConfirm = true
				}
			}
		})

		// Stepper bar
		ui.Row(c).Padding(12, 20).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			for i, title := range onboardingStepTitles {
				active := i == ob.step
				done := i < ob.step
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
					ob.step = i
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
				case obStepExecutor:
					s.onboardingExecutorStep(c, pal)
				case obStepModel:
					s.onboardingModelStep(c, pal)
				case obStepTheme:
					s.onboardingThemeStep(c, pal)
				case obStepNotifications:
					s.onboardingNotificationsStep(c, pal)
				case obStepProject:
					s.onboardingProjectStep(c, pal)
				}
			})
		})

		// Footer
		if !ob.skipConfirm {
			ui.Row(c).Padding(12, 20).Gap(8).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
				if ob.step > 0 {
					if button(c, btnSecondary, "上一步").Clicked() {
						ob.step--
					}
				}
				ui.Spacer(c)
				if ob.step < obStepCount-1 {
					if button(c, btnGhost, "跳过此步").Clicked() {
						ob.step++
					}
					if button(c, btnPrimary, "下一步").Clicked() {
						s.saveOnboardingStepProgress()
						ob.step++
					}
				} else {
					if button(c, btnPrimary, "开始使用").Clicked() {
						s.finishOnboarding(false)
					}
				}
			})
		}
	})
	if !open {
		// Backdrop click or Escape asks skip confirmation instead of silently dropping progress.
		ob.skipConfirm = true
	}
}

func (s *Shell) saveOnboardingStepProgress() {
	st := s.settings
	st.Onboarding.LastStep = s.onboarding.step
	if s.onboarding.selectedExecutor != "" {
		st.DefaultRuntime = s.onboarding.selectedExecutor
	}
	s.settings = st
	s.saveSettings(st)
}

func (s *Shell) onboardingSkipConfirmBody(c *ui.Context, pal *palette) {
	t := c.Theme()
	cardBox(c, pal, cardPlain).Padding(16).Gap(12).Children(func() {
		heading(c, "确定要跳过新手引导吗？", headingCard)
		ui.Text(c, "你可以随时在「设置 › 通用」或按快捷键打开命令面板，重新运行引导向导或查看设置清单。").FontSize(13).TextColor(t.TextMuted)
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if button(c, btnPrimary, "继续引导").Clicked() {
				s.onboarding.skipConfirm = false
			}
			if button(c, btnSecondary, "确认跳过").Clicked() {
				if s.onboarding.step == obStepTheme && s.onboarding.baselineSet {
					s.setAppearance(s.onboarding.baseline)
				}
				s.finishOnboarding(true)
			}
		})
	})
}

func (s *Shell) onboardingExecutorStep(c *ui.Context, pal *palette) {
	t := c.Theme()
	ob := &s.onboarding
	ui.Column(c).Gap(4).Children(func() {
		heading(c, "选择默认执行者", headingCard)
		ui.Text(c, "Alcove 内置 Index 执行者，也可以自动检测并调用本机已安装的命令行编码代理。").FontSize(13).TextColor(t.TextMuted)
	})

	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		if s.agents.detecting {
			ui.Spinner(c).Size(12, 12)
			ui.Text(c, "正在检测本机已安装的执行者…").FontSize(12).TextColor(t.TextMuted).Grow(1)
		} else {
			n := 0
			if s.agents.report != nil {
				n = len(s.agents.report.Installed())
			}
			ui.Text(c, fmt.Sprintf("已检测到 %d 个本机命令行执行者", n)).FontSize(12).TextColor(t.TextMuted).Grow(1)
			if smallButton(c, btnSecondary, "重新检测").Clicked() {
				s.detectAgents()
			}
		}
	})

	// Built-in Index option
	s.onboardingExecutorCard(c, pal, alrt.KindIndex, "Index（内置）", "Alcove 内置执行者，配置模型密钥即可直接使用。", "内置可用", true, ob.selectedExecutor == alrt.KindIndex)

	// Key local coding agents from catalog
	featured := []string{"claude", "codex", "gemini", "agy"}
	for _, id := range featured {
		ag, ok := agents.Get(id)
		if !ok {
			continue
		}
		var statusText string
		installed := false
		if s.agents.report != nil {
			if st, found := s.agents.report.Find(id); found && st.Installed() {
				installed = true
				statusText = "已安装"
				if st.Version != "" {
					statusText += " " + st.Version
				}
			}
		}
		if !installed {
			if s.agents.detecting {
				statusText = "检测中…"
			} else {
				statusText = "未安装"
			}
		}
		rtKind := id
		if id == "claude" {
			rtKind = "claude-code"
		}
		s.onboardingExecutorCard(c, pal, rtKind, ag.Title, ag.Vendor+" 命令行编码代理", statusText, installed, ob.selectedExecutor == rtKind)
	}
}

func (s *Shell) onboardingExecutorCard(c *ui.Context, pal *palette, id, title, desc, badge string, ready, sel bool) {
	t := c.Theme()
	card := cardBox(c, pal, cardClick).Key("ob-exec:" + id).Padding(12, 16)
	if sel {
		card.Border(1, t.Accent).Background(t.Accent.Alpha(0.08).Over(pal.card))
	}
	card.Children(func() {
		ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icAgent).Size(16, 16).TextColor(t.Accent).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, title).FontSize(13).FontWeight(600)
				ui.Text(c, desc).FontSize(12).TextColor(t.TextMuted)
			})
			tone := t.TextMuted
			if ready {
				tone = pal.done
			}
			ui.Text(c, badge).FontSize(12).TextColor(tone).Shrink(0)
			if sel {
				ui.Icon(c, icCheck).Size(14, 14).TextColor(t.Accent).Shrink(0)
			}
		})
	})
	if card.Clicked() {
		s.onboarding.selectedExecutor = id
		s.settings.DefaultRuntime = id
		s.saveSettings(s.settings)
	}
}

func (s *Shell) onboardingModelStep(c *ui.Context, pal *palette) {
	t := c.Theme()
	ob := &s.onboarding
	ui.Column(c).Gap(4).Children(func() {
		heading(c, "连接模型服务", headingCard)
		ui.Text(c, "填写模型服务的 API 密钥以驱动内置执行者；密钥只保存在本机系统凭据库中，不会上传到第三方。").FontSize(13).TextColor(t.TextMuted)
	})

	if len(s.creds) > 0 {
		cardBox(c, pal, cardPlain).Padding(12, 16).Gap(8).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icCheck).Size(14, 14).TextColor(pal.done)
				ui.Text(c, fmt.Sprintf("已连接 %d 个模型服务", len(s.creds))).FontSize(13).FontWeight(600)
			})
			for _, cr := range s.creds {
				cur := cr.ID == s.settings.DefaultCredential
				row := ui.Row(c).Key("ob-cred:"+cr.ID).Padding(4, 8).Radius(radM).AlignItems(ui.Center).Gap(8).Cursor(ui.CursorPointer).Focusable().Label(cr.Label)
				if cur {
					row.Background(pal.selected)
				}
				row.Children(func() {
					ui.Text(c, cr.Label).FontSize(13).Grow(1)
					if cur {
						ui.Text(c, "默认").FontSize(12).TextColor(t.Accent)
					}
				})
				if row.Clicked() && !cur {
					s.settings.DefaultCredential = cr.ID
					s.saveSettings(s.settings)
				}
			}
		})
	}

	// Quick-connect inline form
	cardBox(c, pal, cardPlain).Padding(16).Gap(12).Children(func() {
		ui.Text(c, "快速添加模型凭据").FontSize(13).FontWeight(600)
		labels := make([]string, len(onboardingProviders))
		for i, p := range onboardingProviders {
			labels[i] = p.name
		}
		segmentPick(c, pal, "ob-provider", "模型服务商", &ob.providerIdx, labels...)
		prov := onboardingProviders[min(max(ob.providerIdx, 0), len(onboardingProviders)-1)]

		ui.Column(c).Gap(8).Children(func() {
			textField(c, pal, &ob.labelInput, btnM, !ob.savingCred).Placeholder("显示名称（可选，默认 " + prov.name + "）")
			if prov.needURL {
				textField(c, pal, &ob.baseURL, btnM, !ob.savingCred).Placeholder("接口地址，如 https://api.example.com/v1")
				textField(c, pal, &ob.modelInput, btnM, !ob.savingCred).Placeholder("模型名称，如 gpt-4o")
			}
			textField(c, pal, &ob.keyInput, btnM, !ob.savingCred).Password().Placeholder(prov.hint)
		})

		if ob.credErr != "" {
			ui.Text(c, ob.credErr).FontSize(12).TextColor(t.Danger)
		}
		if ob.credSaved != "" {
			ui.Text(c, ob.credSaved).FontSize(12).TextColor(pal.done)
		}

		canSave := !ob.savingCred && (strings.TrimSpace(ob.keyInput) != "" || prov.needURL && strings.TrimSpace(ob.baseURL) != "")
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if usableButton(c, btnSecondary, "保存凭据", canSave).Clicked() && canSave {
				s.saveOnboardingCredential(prov)
			}
			if ob.savingCred {
				ui.Spinner(c).Size(12, 12)
			}
		})
	})
}

func (s *Shell) saveOnboardingCredential(prov obProviderOption) {
	ob := &s.onboarding
	label := strings.TrimSpace(ob.labelInput)
	if label == "" {
		label = prov.name
	}
	key := strings.TrimSpace(ob.keyInput)
	baseURL := strings.TrimSpace(ob.baseURL)
	model := strings.TrimSpace(ob.modelInput)
	if prov.needURL && baseURL == "" {
		ob.credErr = "请先填写兼容接口地址"
		return
	}
	if prov.needURL && model == "" {
		model = "default"
	}
	ob.savingCred = true
	ob.credErr = ""
	ob.credSaved = ""
	go func() {
		var (
			cr  *credentials.Credential
			err error
		)
		if prov.id == credentials.Custom {
			cr, err = s.App.Creds.AddCustom(label, baseURL, "openai-completions", key, model)
		} else {
			cr, err = s.App.Creds.Add(label, prov.id, baseURL, key, "")
		}
		if err == nil {
			st, serr := s.App.Settings()
			if serr == nil && st.DefaultCredential == "" {
				st.DefaultCredential = cr.ID
				_ = s.App.SaveSettings(st)
			}
			s.reload()
		}
		s.post(func() {
			ob.savingCred = false
			if err != nil {
				ob.credErr = "保存失败：" + describe(err)
				return
			}
			ob.keyInput = ""
			ob.labelInput = ""
			ob.modelInput = ""
			ob.credSaved = "已保存「" + cr.Label + "」并设为默认模型服务。"
		})
	}()
}

func (s *Shell) onboardingThemeStep(c *ui.Context, pal *palette) {
	t := c.Theme()
	ap := s.settings.Appearance
	ui.Column(c).Gap(4).Children(func() {
		heading(c, "选择外观主题", headingCard)
		ui.Text(c, "切换外观模式和主题色会实时生效，随时可在「设置 › 外观」中调整。").FontSize(13).TextColor(t.TextMuted)
	})

	cardBox(c, pal, cardPlain).Padding(16).Gap(16).Children(func() {
		ui.Column(c).Gap(8).Children(func() {
			ui.Text(c, "外观模式").FontSize(13).FontWeight(600)
			ui.Row(c).Gap(12).Children(func() {
				for _, m := range []struct{ id, label string }{{"", "跟随系统"}, {"light", "浅色"}, {"dark", "深色"}} {
					if modeCard(c, pal, ap, m.id, m.label, ap.Mode == m.id) {
						ap.Mode = m.id
						s.setAppearance(ap)
					}
				}
			})
		})
		ui.Column(c).Gap(8).Children(func() {
			ui.Text(c, "主题色").FontSize(13).FontWeight(600)
			ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				cur := institutionHex(ap)
				for i, in := range institutions {
					d := derive(in.hex)
					col := d.light
					if t.Dark {
						col = d.dark
					}
					if swatch(c, pal, "ob-accent-"+in.hex, in.name, col, cur == in.hex) {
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
	ob := &s.onboarding
	ui.Column(c).Gap(4).Children(func() {
		heading(c, "配置桌面通知", headingCard)
		ui.Text(c, "当任务执行完成、等待你的审批确认，或遇到异常需要介入时，Alcove 可以通过系统通知提醒你。").FontSize(13).TextColor(t.TextMuted)
	})

	cardBox(c, pal, cardPlain).Padding(16).Gap(12).Children(func() {
		on := s.settings.NotificationsOn()
		ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, "启用桌面通知").FontSize(13).FontWeight(600)
				ui.Text(c, "窗口不在前台时发送通知提醒").FontSize(12).TextColor(t.TextMuted)
			})
			if toggle(c, &on).Label("启用桌面通知").Changed() {
				s.setNotificationsEnabled(on)
			}
		})
		if s.Notify != nil {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if usableButton(c, btnSecondary, "发送测试通知", on).Clicked() && on {
					s.Notify("alcove", "Alcove 通知已开启", "", "这是一条测试通知，说明桌面提醒已正常工作。")
					ob.notifTested = true
				}
				if ob.notifTested {
					ui.Text(c, "已发送测试通知").FontSize(12).TextColor(pal.done)
				}
			})
		}
	})
}

func (s *Shell) onboardingProjectStep(c *ui.Context, pal *palette) {
	t := c.Theme()
	ob := &s.onboarding
	ui.Column(c).Gap(4).Children(func() {
		heading(c, "添加第一个项目", headingCard)
		ui.Text(c, "选择一个本地代码仓库或工作文件夹添加到 Alcove；也可以稍后再添加。").FontSize(13).TextColor(t.TextMuted)
	})

	if ps := s.projects(); len(ps) > 0 {
		cardBox(c, pal, cardPlain).Padding(12, 16).Gap(8).Children(func() {
			ui.Text(c, fmt.Sprintf("已添加 %d 个项目", len(ps))).FontSize(13).FontWeight(600)
			for _, w := range ps {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, icFolder).Size(14, 14).TextColor(t.Accent)
					ui.Text(c, s.wsName(w)).FontSize(13).FontWeight(500)
					ui.Text(c, shortDir(w.Dir)).FontSize(12).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Grow(1)
				})
			}
		})
	}

	cardBox(c, pal, cardPlain).Padding(16).Gap(12).Children(func() {
		if s.PickFolder != nil {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if usableButton(c, btnPrimary, "选择项目文件夹…", !ob.projBusy).Clicked() && !ob.projBusy {
					s.pickOnboardingProject()
				}
				if ob.projBusy {
					ui.Spinner(c).Size(12, 12)
				}
			})
		}
		ui.Column(c).Gap(4).Children(func() {
			ui.Text(c, "或直接输入文件夹路径").FontSize(12).TextColor(t.TextMuted)
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				in := textField(c, pal, &ob.manualDir, btnM, !ob.projBusy).Placeholder("/path/to/your/project").Grow(1)
				canAdd := !ob.projBusy && strings.TrimSpace(ob.manualDir) != ""
				if (usableButton(c, btnSecondary, "添加路径", canAdd).Clicked() || in.Submitted()) && canAdd {
					s.addOnboardingProjectDir(strings.TrimSpace(ob.manualDir))
				}
			})
		})
		if ob.projErr != "" {
			ui.Text(c, ob.projErr).FontSize(12).TextColor(t.Danger)
		}
		if ob.projAdded != "" {
			ui.Text(c, ob.projAdded).FontSize(12).TextColor(pal.done)
		}
	})
}

func (s *Shell) pickOnboardingProject() {
	pick := s.PickFolder
	if pick == nil {
		return
	}
	s.onboarding.projBusy = true
	s.onboarding.projErr = ""
	go func() {
		dir, err := pick()
		if err != nil {
			s.post(func() {
				s.onboarding.projBusy = false
				s.onboarding.projErr = "选择文件夹失败：" + describe(err)
			})
			return
		}
		if dir == "" {
			s.post(func() { s.onboarding.projBusy = false })
			return
		}
		s.finishAddOnboardingProjectDir(dir)
	}()
}

func (s *Shell) addOnboardingProjectDir(dir string) {
	s.onboarding.projBusy = true
	s.onboarding.projErr = ""
	go s.finishAddOnboardingProjectDir(dir)
}

func (s *Shell) finishAddOnboardingProjectDir(dir string) {
	w, err := s.App.CreateWorkspace(context.Background(), "", dir)
	if err == nil {
		s.reload()
	}
	s.post(func() {
		s.onboarding.projBusy = false
		if err != nil {
			s.onboarding.projErr = "添加项目失败：" + describe(err)
			return
		}
		s.onboarding.manualDir = ""
		s.onboarding.projAdded = "已添加项目「" + w.Name + "」。"
	})
}
