package shell

import (
	"context"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/projectsecrets"
)

var icKey = icon(`<circle cx="8" cy="15" r="4"/><path d="m11 12 8-8M16 7l3 3M14 9l2 2"/>`)

var projectSecretProviders = []struct{ value, label string }{
	{projectsecrets.ProviderVault, "本机钥匙串"},
	{projectsecrets.ProviderOnePassword, "1Password"},
	{projectsecrets.ProviderAWS, "AWS Secrets Manager"},
	{projectsecrets.ProviderHostEnv, "宿主环境变量"},
}

var projectSecretStages = []struct{ value, label string }{
	{projectsecrets.StageRuntime, "运行时"},
	{projectsecrets.StageBuild, "构建时"},
	{projectsecrets.StageBoth, "运行时和构建"},
}

func projectSecretProviderLabel(value string) string {
	for _, p := range projectSecretProviders {
		if p.value == value {
			return p.label
		}
	}
	return projectSecretProviders[0].label
}

func projectSecretProviderValue(label string) string {
	for _, p := range projectSecretProviders {
		if p.label == label {
			return p.value
		}
	}
	return projectsecrets.ProviderVault
}

func projectSecretStageLabel(value string) string {
	for _, s := range projectSecretStages {
		if s.value == value {
			return s.label
		}
	}
	return projectSecretStages[0].label
}

func projectSecretStageValue(label string) string {
	for _, s := range projectSecretStages {
		if s.label == label {
			return s.value
		}
	}
	return projectsecrets.StageRuntime
}

type projectSecretsUI struct {
	wsID      string
	loadedFor string
	entries   []projectsecrets.Entry
	loading   bool
	loadAgain bool
	err       string

	editing *projectSecretForm

	testing bool
	testRes *projectsecrets.Result
	testErr string

	status string
}

type projectSecretForm struct {
	editingName string
	name        string
	description string
	required    bool
	stage       string
	provider    string
	literal     string
	reference   string
	account     string
	secretID    string
	jsonKey     string
	region      string
	profile     string
	envVarName  string
	busy        bool
	err         string
}

// projectSecretsSettings is the 项目密钥 section of 通用 settings.
func (s *Shell) projectSecretsSettings(c *ui.Context, pal *palette) {
	summary := "按项目注入环境变量，值只进钥匙串"
	s.collapsibleGroup(c, pal, "other:project-secrets", "项目密钥", summary, false, func() {
		s.projectSecretsRows(c, pal)
	})
}

func (s *Shell) projectSecretWorkspaceID() string {
	for _, w := range s.workspaces {
		if w.ID == s.projSecrets.wsID {
			return w.ID
		}
	}
	for _, w := range s.workspaces {
		if w.ID == s.curWS {
			return w.ID
		}
	}
	if len(s.workspaces) > 0 {
		return s.workspaces[0].ID
	}
	return ""
}

func (s *Shell) maybeLoadProjectSecrets() {
	wsID := s.projectSecretWorkspaceID()
	if wsID == "" {
		return
	}
	if s.projSecrets.wsID != wsID {
		s.projSecrets.wsID = wsID
		s.projSecrets.loadedFor = ""
		s.projSecrets.entries = nil
		s.projSecrets.editing = nil
		s.projSecrets.testRes = nil
		s.projSecrets.testErr = ""
		s.projSecrets.err = ""
	}
	if s.projSecrets.loading || s.projSecrets.loadedFor == wsID {
		return
	}
	s.loadProjectSecrets(wsID)
}

func (s *Shell) loadProjectSecrets(wsID string) {
	if s.App == nil {
		return
	}
	if s.projSecrets.loading {
		s.projSecrets.loadAgain = true
		return
	}
	s.projSecrets.loading = true
	go func() {
		entries, err := s.App.ListProjectSecrets(wsID)
		s.post(func() {
			s.projSecrets.loading = false
			if s.projSecrets.wsID != wsID {
				s.projSecrets.loadAgain = false
				return
			}
			s.projSecrets.loadedFor = wsID
			if err != nil {
				s.projSecrets.err = "读取项目密钥失败：" + describe(err)
			} else {
				s.projSecrets.err = ""
				s.projSecrets.entries = entries
			}
			if s.projSecrets.loadAgain {
				s.projSecrets.loadAgain = false
				s.projSecrets.loadedFor = ""
				s.maybeLoadProjectSecrets()
			}
		})
	}()
}

func (s *Shell) projectSecretsRows(c *ui.Context, pal *palette) {
	t := c.Theme()
	s.maybeLoadProjectSecrets()
	wsID := s.projectSecretWorkspaceID()
	ui.Column(c).Gap(0).Children(func() {
		prefRow(c, pal, "工作区", "密钥按工作区保存，只在这个工作区的任务和终端里注入", func() {
			if len(s.workspaces) == 0 {
				ui.Text(c, "还没有工作区").FontSize(13).TextColor(t.TextMuted)
				return
			}
			labels := make([]string, 0, len(s.workspaces))
			cur := ""
			for _, w := range s.workspaces {
				name := s.wsName(w)
				labels = append(labels, name)
				if w.ID == wsID {
					cur = name
				}
			}
			if ui.Select(c, &cur, labels).Label("工作区").Width(260).Changed() {
				for _, w := range s.workspaces {
					if s.wsName(w) == cur {
						s.projSecrets.wsID = w.ID
						s.projSecrets.loadedFor = ""
						s.projSecrets.editing = nil
						s.projSecrets.testRes = nil
						s.projSecrets.testErr = ""
						break
					}
				}
			}
		})

		if s.projSecrets.err != "" {
			ui.Text(c, s.projSecrets.err).FontSize(12).TextColor(t.Danger).Padding(8, 16).Selectable()
		}

		header := ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
		header.Children(func() {
			ui.Text(c, "声明的环境变量").FontSize(13).FontWeight(600).SingleLine()
			ui.Spacer(c)
			if usableButton(c, btnSecondary, "测试解析", !s.projSecrets.testing && len(s.projSecrets.entries) > 0).Clicked() && !s.projSecrets.testing && len(s.projSecrets.entries) > 0 {
				s.testProjectSecrets(wsID)
			}
			if s.projSecrets.testing {
				ui.Spinner(c)
			}
			if smallButton(c, btnSecondary, "新增密钥").Clicked() {
				s.projSecrets.editing = &projectSecretForm{
					required: true, stage: projectsecrets.StageRuntime, provider: projectsecrets.ProviderVault,
				}
				s.projSecrets.status = ""
			}
		})

		if s.projSecrets.editing != nil {
			s.projectSecretFormView(c, pal, wsID)
		}

		if s.projSecrets.testRes != nil || s.projSecrets.testErr != "" {
			ui.Column(c).Gap(4).Padding(8, 16, 12, 16).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
				ui.Text(c, "解析结果").FontSize(12).FontWeight(600).TextColor(t.TextMuted)
				if s.projSecrets.testErr != "" {
					ui.Text(c, s.projSecrets.testErr).FontSize(12).TextColor(t.Danger).Selectable()
				}
				if res := s.projSecrets.testRes; res != nil {
					for _, chk := range res.Entries {
						row := ui.Row(c).Gap(8).AlignItems(ui.Center)
						row.Children(func() {
							if chk.Status == "resolved" {
								ui.Icon(c, icCheck).Size(13, 13).TextColor(pal.running)
								ui.Text(c, chk.Name+" 解析成功").FontSize(12.5).TextColor(t.Text)
							} else {
								ui.Icon(c, icX).Size(13, 13).TextColor(t.Danger)
								msg := chk.Name + " 解析失败"
								if chk.Error != "" {
									msg += "：" + chk.Error
								}
								ui.Text(c, msg).FontSize(12.5).TextColor(t.Danger).Selectable()
							}
						})
					}
				}
			})
		}

		if s.projSecrets.status != "" {
			ui.Text(c, s.projSecrets.status).FontSize(12).TextColor(pal.running).Padding(8, 16).Selectable()
		}

		if s.projSecrets.loadedFor != wsID && s.projSecrets.loading {
			ui.Text(c, "正在读取项目密钥…").FontSize(12.5).TextColor(t.TextMuted).Padding(12, 16)
			return
		}
		if len(s.projSecrets.entries) == 0 {
			ui.Text(c, "还没有项目密钥。新增后，任务和终端启动时会自动注入这些环境变量。").FontSize(12.5).TextColor(t.TextMuted).Padding(12, 16)
			return
		}
		ui.Column(c).Margin(0, 0, 0, 0).Children(func() {
			for i, e := range s.projSecrets.entries {
				s.projectSecretRow(c, pal, wsID, e, i == len(s.projSecrets.entries)-1)
			}
		})
	})
}

func projectSecretStageText(stage string) string {
	switch stage {
	case projectsecrets.StageBuild:
		return "构建时"
	case projectsecrets.StageBoth:
		return "运行时和构建"
	default:
		return "运行时"
	}
}

func (s *Shell) projectSecretRow(c *ui.Context, pal *palette, wsID string, e projectsecrets.Entry, last bool) {
	t := c.Theme()
	row := ui.Row(c).Key("projsec:"+e.Name).Padding(12, 16, 12, 16).Gap(8).AlignItems(ui.Center)
	if !last {
		row.BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
	}
	row.Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, e.Name).FontSize(13).FontWeight(600).SingleLine()
				if e.Required {
					ui.Text(c, "必填").FontSize(11).TextColor(t.TextMuted).Background(pal.selected).Padding(1, 4).Radius(radS).Shrink(0)
				} else {
					ui.Text(c, "可选").FontSize(11).TextColor(t.TextMuted).Background(pal.selected).Padding(1, 4).Radius(radS).Shrink(0)
				}
				ui.Text(c, projectSecretStageText(e.StageOf())).FontSize(11).TextColor(t.TextMuted).Shrink(0)
			})
			line := projectSecretProviderLabel(e.Provider) + " · " + e.Ref()
			if e.Provider == projectsecrets.ProviderVault && !e.HasValue {
				line += " · 未保存值"
			}
			ui.Text(c, line).FontSize(12).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Selectable()
			if e.Description != "" {
				ui.Text(c, e.Description).FontSize(11.5).TextColor(pal.subtle).SingleLine().Ellipsis("…")
			}
		})
		if s.danger.waiting("projsec:" + wsID + ":" + e.Name) {
			if removalButton(c, "确认删除").Key("projsec-del:"+e.Name).Clicked() && s.danger.press("projsec:"+wsID+":"+e.Name) {
				s.deleteProjectSecret(wsID, e.Name)
			}
			if smallButton(c, btnGhost, "取消").Clicked() {
				s.danger.close()
			}
		} else {
			if smallButton(c, btnGhost, "编辑").Clicked() {
				s.projSecrets.editing = &projectSecretForm{
					editingName: e.Name, name: e.Name, description: e.Description, required: e.Required,
					stage: e.StageOf(), provider: e.Provider, reference: e.Reference, account: e.Account,
					secretID: e.SecretID, jsonKey: e.JSONKey, region: e.Region, profile: e.Profile, envVarName: e.EnvVarName,
				}
				s.projSecrets.status = ""
			}
			if removalButton(c, "删除").Key("projsec-del:" + e.Name).Clicked() {
				s.danger.press("projsec:" + wsID + ":" + e.Name)
			}
		}
	})
}

func (s *Shell) projectSecretFormView(c *ui.Context, pal *palette, wsID string) {
	t := c.Theme()
	f := s.projSecrets.editing
	cardBox(c, pal, cardPlain).Margin(0, 16, 0, 16).Children(func() {
		ui.Column(c).Gap(0).Children(func() {
			ui.Row(c).Padding(12, 16, 12, 16).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
				title := "新增项目密钥"
				if f.editingName != "" {
					title = "编辑 " + f.editingName
				}
				ui.Text(c, title).FontSize(13).FontWeight(600)
			})
			ui.Column(c).Gap(0).Children(func() {
				prefRow(c, pal, "变量名", "大写字母、数字和下划线，例如 API_TOKEN", func() {
					in := textField(c, pal, &f.name, btnM, !f.busy).Placeholder("API_TOKEN").Grow(1)
					if f.editingName != "" {
						in.Disabled(true)
					}
				})
				prefRow(c, pal, "说明", "可选，给自己看的备注", func() {
					textField(c, pal, &f.description, btnM, !f.busy).Placeholder("这个密钥用在哪里").Grow(1)
				})
				prefRow(c, pal, "来源", "值保存到本机钥匙串，或引用外部密钥服务", func() {
					cur := projectSecretProviderLabel(f.provider)
					labels := make([]string, 0, len(projectSecretProviders))
					for _, p := range projectSecretProviders {
						labels = append(labels, p.label)
					}
					if ui.Select(c, &cur, labels).Disabled(f.busy).Width(240).Changed() {
						f.provider = projectSecretProviderValue(cur)
					}
				})
				prefRow(c, pal, "阶段", "运行时注入任务和终端，构建时注入构建环境", func() {
					cur := projectSecretStageLabel(f.stage)
					labels := make([]string, 0, len(projectSecretStages))
					for _, st := range projectSecretStages {
						labels = append(labels, st.label)
					}
					if ui.Select(c, &cur, labels).Disabled(f.busy).Width(240).Changed() {
						f.stage = projectSecretStageValue(cur)
					}
				})
				prefRow(c, pal, "必填", "解析失败时是否阻止任务和终端启动", func() {
					row := ui.Row(c).Gap(8).AlignItems(ui.Center)
					row.Children(func() {
						toggle(c, &f.required)
						ui.Text(c, "必须能解析到值").FontSize(12.5).TextColor(t.TextMuted)
					})
				})
				switch f.provider {
				case projectsecrets.ProviderOnePassword:
					prefRow(c, pal, "1Password 引用", "以 op:// 开头，例如 op://Private/API/token", func() {
						textField(c, pal, &f.reference, btnM, !f.busy).Placeholder("op://Vault/Item/field").Grow(1)
					})
					prefRow(c, pal, "账号", "可选，1Password 账号或邮箱", func() {
						textField(c, pal, &f.account, btnM, !f.busy).Placeholder("留空使用当前默认账号").Grow(1)
					})
				case projectsecrets.ProviderAWS:
					prefRow(c, pal, "Secret ID", "AWS Secrets Manager 里的密钥名称或 ARN", func() {
						textField(c, pal, &f.secretID, btnM, !f.busy).Placeholder("my/app/secret").Grow(1)
					})
					prefRow(c, pal, "JSON 字段", "可选，只取 JSON 里的某个字段", func() {
						textField(c, pal, &f.jsonKey, btnM, !f.busy).Placeholder("例如 token").Grow(1)
					})
					prefRow(c, pal, "区域", "可选，例如 us-east-1", func() {
						textField(c, pal, &f.region, btnM, !f.busy).Placeholder("us-east-1").Grow(1)
					})
					prefRow(c, pal, "Profile", "可选，aws CLI 的 profile", func() {
						textField(c, pal, &f.profile, btnM, !f.busy).Placeholder("留空使用默认 profile").Grow(1)
					})
				case projectsecrets.ProviderHostEnv:
					prefRow(c, pal, "宿主环境变量", "从运行 Alcove 的环境里读取", func() {
						textField(c, pal, &f.envVarName, btnM, !f.busy).Placeholder("例如 DEV_API_TOKEN").Grow(1)
					})
				default:
					prefRow(c, pal, "密钥值", "只存进本机钥匙串，不会显示在界面上", func() {
						ph := "输入密钥值"
						if f.editingName != "" {
							ph = "留空表示保持已保存的值"
						}
						textField(c, pal, &f.literal, btnM, !f.busy).Password().Placeholder(ph).Grow(1)
					})
				}
				if f.err != "" {
					ui.Text(c, f.err).FontSize(12).TextColor(t.Danger).Padding(8, 16).Selectable()
				}
				ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
					if usableButton(c, btnPrimary, "保存", !f.busy).Clicked() && !f.busy {
						s.saveProjectSecret(wsID, f)
					}
					if smallButton(c, btnGhost, "取消").Clicked() && !f.busy {
						s.projSecrets.editing = nil
					}
					if f.busy {
						ui.Spinner(c)
					}
				})
			})
		})
	})
}

func (s *Shell) saveProjectSecret(wsID string, f *projectSecretForm) {
	entry := projectsecrets.Entry{
		Name: f.name, Description: f.description, Required: f.required, Stage: f.stage, Provider: f.provider,
		Reference: f.reference, Account: f.account, SecretID: f.secretID, JSONKey: f.jsonKey,
		Region: f.region, Profile: f.profile, EnvVarName: f.envVarName,
	}
	literal := f.literal
	f.busy, f.err = true, ""
	go func() {
		err := s.App.SaveProjectSecret(wsID, entry, literal)
		s.post(func() {
			f.busy = false
			if err != nil {
				f.err = describe(err)
				return
			}
			f.literal = ""
			s.projSecrets.editing = nil
			s.projSecrets.status = "已保存 " + entry.Name
			s.projSecrets.loadedFor = ""
			s.maybeLoadProjectSecrets()
		})
	}()
}

func (s *Shell) deleteProjectSecret(wsID, name string) {
	go func() {
		err := s.App.DeleteProjectSecret(wsID, name)
		s.post(func() {
			if err != nil {
				s.projSecrets.err = "删除失败：" + describe(err)
				return
			}
			s.projSecrets.status = "已删除 " + name
			s.projSecrets.loadedFor = ""
			s.maybeLoadProjectSecrets()
		})
	}()
}

func (s *Shell) testProjectSecrets(wsID string) {
	s.projSecrets.testing = true
	s.projSecrets.testRes = nil
	s.projSecrets.testErr = ""
	go func() {
		res, err := s.App.TestProjectSecrets(context.Background(), wsID)
		s.post(func() {
			s.projSecrets.testing = false
			s.projSecrets.testRes = &res
			if err != nil {
				s.projSecrets.testErr = err.Error()
			} else {
				s.projSecrets.testErr = ""
			}
		})
	}()
}
