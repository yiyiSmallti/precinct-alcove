package shell

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/catalog"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// The 模型 settings tab: one box per connected service with the models it
// switches between, the services to connect, and when conversations are
// compacted. Which model and effort a task runs at is picked over the
// composer (runBar).

// providerGroups sorts the services to connect, by credentials.Provider ID.
var providerGroups = []struct {
	title string
	ids   []string
}{
	{"国内", []string{"deepseek-official", "moonshotai-cn", "zai-coding-cn", "qwen-token-plan-cn", "minimax-cn", "xiaomi"}},
	{"国际", []string{"openai", credentials.ChatGPT, "anthropic", "google", "xai", "mistral", "groq"}},
	{"聚合与自定义", []string{"openrouter", "opencode-go", credentials.Custom}},
}

// zcodeLoginUI is a ZCode sign-in on the credential form: the login chosen,
// the flow polling for it, and its last failure.
type zcodeLoginUI struct {
	login  string // the sign-in chosen, by ZCodeLogin.ID
	flow   *credentials.ZCodeFlow
	cancel context.CancelFunc
	err    string
}

// chatgptLoginUI is a ChatGPT sign-in on the credential form: the flow
// listening for its callback, and its last failure.
type chatgptLoginUI struct {
	flow   *credentials.ChatGPTFlow
	cancel context.CancelFunc
	err    string
}

// effortNames are the composer's words for catalog.Efforts.
var effortNames = map[string]string{
	"off": "关闭", "minimal": "最少", "low": "低", "medium": "中", "high": "高", "xhigh": "超高", "max": "极限",
}

// thresholds are the compaction points offered, in percent.
var thresholds = []int{50, 60, 70, 80, 90}

func (s *Shell) modelSettings(c *ui.Context, pal *palette) {
	s.organizationServices(c, pal)
	if s.prefs.addedCred == "" && s.prefs.addedLabel != "" {
		for _, cr := range s.creds {
			if cr.Label == s.prefs.addedLabel {
				s.prefs.addedLabel = ""
				s.litAddedCred(cr.ID)
				break
			}
		}
	}
	for i, cr := range s.orderedCreds() {
		title := ""
		if i == 0 {
			title = "已连接的服务"
		}
		lit := cr.ID == s.prefs.addedCred
		ui.Column(c).Key(cr.ID).Children(func() {
			settingsGroup(c, pal, title, func() { s.serviceBox(c, pal, cr, lit) })
		})
	}
	s.addService(c, pal)
	s.webSearchSettings(c, pal)
	s.modelAdvancedSettings(c, pal)
}

func (s *Shell) modelAdvancedSettings(c *ui.Context, pal *palette) {
	cp := s.settings.Compaction
	summary := fmt.Sprintf("自动压缩 %d%%", threshold(cp))
	if cp.Off {
		summary = "自动压缩已关闭"
	}
	if s.settings.ToolModel.Model != "" {
		summary = "工具模型：" + s.settings.ToolModel.Model + " · " + summary
	}
	s.collapsibleGroup(c, pal, "model:advanced", "高级设置", summary, false, func() {
		if len(s.creds) > 0 {
			s.toolModelRows(c, pal)
		}
		s.compactionRows(c, pal)
		s.effortStyleRow(c, pal)
	})
}

// effortStyleRow is how the run panel's thinking-effort control looks. It
// is a model's setting, not a font's: it sits with the models, in 高级设置.
func (s *Shell) effortStyleRow(c *ui.Context, pal *palette) {
	ap := s.settings.Appearance
	prefRow(c, pal, "思考强度样式", "", func() {
		ui.Row(c).Gap(12).Wrap().Children(func() {
			cur := effortStyleOf(ap)
			for _, st := range effortStyles {
				if effortStyleCard(c, pal, st, cur == st.id) && cur != st.id {
					ap.EffortStyle = st.id
					s.setAppearance(ap)
				}
			}
		})
	})
}

// toolChoice is one model offered for background work.
type toolChoice struct {
	label string
	tm    app.ToolModel
}

// toolChoices are the models background work can run on next to the
// default credential's: the enabled models of every credential that does
// not take the default one's place (app.ToolConflict), the first being
// the runtime's own model. A custom service offers the one it is set to.
func (s *Shell) toolChoices(def *credentials.Credential) []toolChoice {
	out := []toolChoice{{label: "和对话相同（默认）"}}
	for _, cr := range s.creds {
		if def != nil && app.ToolConflict(*def, cr) {
			continue
		}
		models := credentials.EnabledModels(cr)
		if cr.Provider == credentials.Custom {
			models = []string{credentials.ModelOf(cr)}
		}
		for _, m := range models {
			out = append(out, toolChoice{label: cr.Label + " · " + m, tm: app.ToolModel{Credential: cr.ID, Model: m}})
		}
	}
	// Credentials may share a name: the picker matches a choice by its
	// label, so a label taken already gets the connection's address, then a
	// number, until it is the only one.
	seen := map[string]bool{}
	for i := range out {
		label := out[i].label
		if seen[label] {
			for _, cr := range s.creds {
				if cr.ID == out[i].tm.Credential && cr.BaseURL != "" {
					label += "（" + hostOf(cr.BaseURL) + "）"
				}
			}
			for n := 2; seen[label]; n++ {
				label = fmt.Sprintf("%s（%d）", out[i].label, n)
			}
		}
		seen[label] = true
		out[i].label = label
	}
	return out
}

// toolModelSettings is the model plugins' background work runs on, such
// as the daily bot's tidying and learning.
func (s *Shell) toolModelSettings(c *ui.Context, pal *palette) {
	settingsGroup(c, pal, "工具模型", func() {
		s.toolModelRows(c, pal)
	})
}

func (s *Shell) toolModelRows(c *ui.Context, pal *palette) {
	t := c.Theme()
	def := s.defaultCred()
	cur := s.settings.ToolModel
	prefRow(c, pal, "后台活用的模型", "", func() {
		choices := s.toolChoices(def)
		var options []string
		pick := choices[0].label
		for _, ch := range choices {
			options = append(options, ch.label)
			if ch.tm == cur {
				pick = ch.label
			}
		}
		if ui.Select(c, &pick, options).Label("工具模型").Width(240).Changed() {
			for _, ch := range choices {
				if ch.label == pick {
					st := s.settings
					st.ToolModel = ch.tm
					s.saveSettings(st)
					break
				}
			}
		}
	})
	// A choice the default credential no longer allows (it changed to
	// another credential of the same service) is kept, unused.
	if cur.Credential != "" && def != nil {
		for _, cr := range s.creds {
			if cr.ID == cur.Credential && app.ToolConflict(*def, cr) {
				ui.Text(c, "选的工具模型和现在对话用的服务冲突，后台活暂时改用对话的模型。").FontSize(12).TextColor(t.Danger).Padding(8, 16)
			}
		}
	}
}

// orderedCreds lists the connected services newest first, so a service does
// not move when its lit mark clears.
func (s *Shell) orderedCreds() []credentials.Credential {
	out := append([]credentials.Credential(nil), s.creds...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

// credLabel is the label of a connected service, "" when it is not there.
func (s *Shell) credLabel(id string) string {
	for _, cr := range s.creds {
		if cr.ID == id {
			return cr.Label
		}
	}
	return ""
}

// credMoreMenu is a connected service's ⋯: the way out of it, in a menu so
// that a page of services does not read as a page of red buttons, and asked
// once more before the service and its key go.
func (s *Shell) credMoreMenu(c *ui.Context, pal *palette, cr credentials.Credential) {
	key := "cred:" + cr.ID
	if s.danger.waiting(key) {
		if smallButton(c, btnSecondary, "不删").Key("keep:" + cr.ID).Clicked() {
			s.danger.close()
		}
		if smallButton(c, btnDanger, "确认删除").Key("rm:"+cr.ID).Label("确认删除服务 "+cr.Label).Clicked() && s.danger.press(key) {
			s.removeCredential(cr.ID)
		}
		return
	}
	iconButton(c, pal, icMore, "更多", false).Key("more:" + cr.ID).PopoverMenuButton(func(m *ui.Menu) {
		if m.Item("删除服务…").Chosen() {
			s.danger.press(key)
		}
	})
}

// serviceBox is one connected service: its name, the picker of its models
// when open, and the models it switches between, each with its context cap.
// lit is the service just added, marked with a tag (the card itself is not
// tinted, which swallowed the row's own colors).
func (s *Shell) serviceBox(c *ui.Context, pal *palette, cr credentials.Credential, lit bool) {
	t := c.Theme()
	curID, curModel := s.runChoice()
	p, _ := credentials.ProviderOf(cr.Provider)
	pick := s.picks[cr.ID]
	ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Background(pal.code).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, cr.Label).FontSize(13).FontWeight(600).SingleLine()
				if lit {
					markTag(c, pal, t.Accent, "刚连接")
				}
			})
			sub := p.Name
			if cr.BaseURL != "" {
				sub += " · " + hostOf(cr.BaseURL)
			}
			ui.Text(c, sub).FontSize(11.5).TextColor(t.TextMuted).SingleLine()
		})
		if pick != nil {
			if usableButton(c, btnGhost, "取消", !pick.saving).Clicked() {
				delete(s.picks, cr.ID)
			}
			if usableButton(c, btnSecondary, "保存", len(pick.picked) > 0 && !pick.saving).Clicked() {
				s.savePick(cr, pick)
			}
		} else if button(c, btnSecondary, "管理模型").Clicked() {
			s.openPick(cr)
		}
		s.credMoreMenu(c, pal, cr)
	})
	if pick != nil {
		ui.Column(c).Key("pick").Children(func() { s.modelPicker(c, pal, cr, pick) })
		if cr.Provider == credentials.Custom || pick.filter != "" {
			return
		}
	}
	for _, model := range credentials.EnabledModels(cr) {
		current := curID == cr.ID && curModel == model
		m := s.App.ModelInfo(cr, model)
		cfgKey := "mcfg:" + cr.ID + "/" + model
		cfgOpen := s.isSectionOpen(cfgKey, false)
		ui.Column(c).Key("m:"+model).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			ui.Row(c).Padding(8, 16).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Row(c).Width(14).Shrink(0).Justify(ui.Center).Children(func() {
					if current {
						ui.Icon(c, icCheck).Size(14, 14).TextColor(t.Accent)
					}
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, model).FontSize(13).SingleLine().Ellipsis("…").Selectable()
					meta := tokens(m.Context)
					if len(m.Efforts) > 0 {
						var names []string
						for _, e := range m.Efforts {
							names = append(names, effortName(e))
						}
						meta += " · 思考：" + strings.Join(names, "/")
					}
					ui.Text(c, meta).FontSize(11.5).TextColor(pal.subtle).SingleLine()
				})
				cfgLabel := "参数"
				if cfgOpen {
					cfgLabel = "收起"
				}
				if smallButton(c, btnSecondary, cfgLabel).Key("cfg:" + model).Tooltip("这个模型的上下文与思考强度").Clicked() {
					s.setSectionOpen(cfgKey, !cfgOpen)
				}
				if current {
					selectedButton(c, "使用中").MinWidth(56)
				} else if button(c, btnSecondary, "使用").MinWidth(56).Clicked() {
					s.switchModel(cr.ID, model)
				}
			})
			if cfgOpen {
				s.modelTuningDrawer(c, pal, cr, m)
			}
		})
	}
}

func (s *Shell) modelTuningDrawer(c *ui.Context, pal *palette, cr credentials.Credential, m catalog.Model) {
	t := c.Theme()
	_, customOverride := cr.Efforts[m.ID]
	_, reported := cr.ReportedEfforts[m.ID]
	source := "来自模型目录"
	switch {
	case customOverride:
		source = "已手动配置"
	case reported:
		source = "来自服务商上报"
	}
	ui.Column(c).Padding(8, 16, 12, 40).Gap(8).Background(pal.code.Alpha(0.55)).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "上下文上限").FontSize(12).TextColor(t.TextMuted).Width(78).Shrink(0)
			s.contextSelect(c, cr, m)
		})
		ui.Row(c).Gap(8).AlignItems(ui.Start).Children(func() {
			ui.Text(c, "思考强度").FontSize(12).TextColor(t.TextMuted).Width(78).Shrink(0).Padding(4, 0, 0)
			ui.Column(c).Gap(4).Grow(1).MinWidth(0).Children(func() {
				ui.Row(c).Gap(4).Wrap().Children(func() {
					for _, lv := range catalog.Efforts {
						on := m.Supports(lv)
						if pickChip(c, pal, effortName(lv), on) {
							var next []string
							for _, e := range catalog.Efforts {
								if (e == lv && !on) || (e != lv && m.Supports(e)) {
									next = append(next, e)
								}
							}
							s.setModelEfforts(cr.ID, m.ID, next, false)
						}
					}
				})
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, source).FontSize(11.5).TextColor(pal.subtle)
					if customOverride {
						if smallButton(c, btnGhost, "恢复自动").Key("reset-eff:" + m.ID).Clicked() {
							s.setModelEfforts(cr.ID, m.ID, nil, true)
						}
					}
				})
			})
		})
	})
}

// sizeName names a context size of m in a list of them.
func sizeName(m catalog.Model, n int) string {
	switch {
	case n == 0:
		return "自动（" + tokens(m.Context) + "）"
	case n > m.Max:
		return tokens(n) + "（大于窗口）"
	case n == m.Max:
		return tokens(n) + "（最大）"
	}
	return tokens(n)
}

// contextSelect sets how much context a conversation of m gets before it
// is compacted (app.ContextSizes).
func (s *Shell) contextSelect(c *ui.Context, cr credentials.Credential, m catalog.Model) {
	sizes, cur := app.ContextSizes(cr, m)
	var options []string
	for _, n := range sizes {
		options = append(options, sizeName(m, n))
	}
	pick := sizeName(m, cur)
	if ui.Select(c, &pick, options).Label("上下文上限").Width(132).Shrink(0).Changed() {
		for _, n := range sizes {
			if sizeName(m, n) == pick {
				s.setContext(cr.ID, m.ID, n)
			}
		}
	}
}

// tokens writes a token count the way services state windows: 272K, 1M
// (also 2^20, as DeepSeek's 1,048,576), 1.05M.
func tokens(n int) string {
	switch {
	case n >= 1000000 && (n%1000000 == 0 || n%(1<<20) == 0):
		return fmt.Sprintf("%dM", max(n/1000000, n>>20))
	case n >= 1000000:
		return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", float64(n)/1000000), "0"), ".") + "M"
	case n >= 1000:
		return fmt.Sprintf("%dK", (n+500)/1000)
	}
	return fmt.Sprint(n)
}

// addService lists the services to connect; collapsed when the user already
// has at least one connected service (unless a form is currently open).
func (s *Shell) addService(c *ui.Context, pal *palette) {
	t := c.Theme()
	f := &s.form
	defOpen := len(s.creds) == 0 || f.open
	s.collapsibleGroup(c, pal, "model:add", "添加服务", "国内 / 国际 / 自定义网关", defOpen, func() {
		// The form's last row keeps its room from the group's edge: the
		// page-scroller ends here, and a button flush with it reads as cut.
		if p, ok := providerNamed(f.provider); f.open && ok {
			// The open form leads the section: the chips under it are a
			// wall of fifteen, and a form below them starts past the fold.
			ui.Column(c).Key("form:" + p.ID).Children(func() {
				ui.Text(c, "连接 "+p.Name).FontSize(13).FontWeight(600).Padding(12, 16, 0).TextColor(t.Text)
				s.credentialForm(c, pal, p)
			})
		}
		ui.Column(c).Padding(12, 16, 16).Gap(8).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			for _, g := range providerGroups {
				ui.Row(c).Key(g.title).Gap(8).AlignItems(ui.Start).Children(func() {
					ui.Text(c, g.title).FontSize(11.5).TextColor(pal.subtle).Width(72).Shrink(0).Padding(4, 0, 0)
					ui.Row(c).Gap(4).Wrap().Grow(1).MinWidth(0).Children(func() {
						for _, id := range g.ids {
							p, ok := credentials.ProviderOf(id)
							if !ok {
								continue
							}
							open := f.open && f.provider == p.Name
							if serviceChip(c, pal, p.Name, open) {
								if open {
									s.dropForm()
								} else {
									s.cancelZCode()
									s.formGen++
									s.form = credForm{provider: p.Name, open: true, protocol: credentials.Protocols[0].Name, gen: s.formGen}
								}
							}
						}
					})
				})
			}
			if !f.open && s.prefs.addedCred != "" {
				if label := s.credLabel(s.prefs.addedCred); label != "" {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, icCheck).Size(14, 14).TextColor(pal.done)
						ui.Text(c, "已连接「"+label+"」").FontSize(12.5).TextColor(pal.done)
					})
				}
			}
		})
	})
}

// serviceChip is one service to connect.
func serviceChip(c *ui.Context, pal *palette, name string, on bool) bool {
	t := c.Theme()
	chip := chipButton(c, pal, "svc:"+name, name, on)
	// One width for the chips that fit in it: fifteen services in ragged
	// rows of two and three read as a pile, in columns as a list.
	chip.MinWidth(112)
	chip.Children(func() {
		ui.Text(c, name).FontSize(12.5).TextColor(t.Text).SingleLine()
	})
	return chip.Clicked()
}

// credentialForm connects a service p: a name, its key and, for a custom
// endpoint, where it is and what it speaks. The models come after, from
// the service's own list (openPick).
func (s *Shell) credentialForm(c *ui.Context, pal *palette, p credentials.Provider) {
	t := c.Theme()
	f := &s.form
	custom := p.ID == credentials.Custom
	usable := !f.saving
	// The GLM Coding gateway's key is one a ZCode sign-in mints: the
	// browser signs in, and the key lands here on its own.
	zcode := p.ID == credentials.ZaiCodingCN
	// The ChatGPT subscription has no key at all: signing in is the whole
	// connection, and dsh keeps the grant the sign-in gives it.
	chatgpt := p.ID == credentials.ChatGPT
	prefRow(c, pal, "名称", "", func() {
		name := p.Name + " 个人"
		if custom {
			name = "公司网关"
		}
		if chatgpt {
			name = "ChatGPT 个人"
		}
		textField(c, pal, &f.label, btnM, usable).Placeholder("例如：" + name).Grow(1)
	})
	if custom {
		prefRow(c, pal, "接口地址", "", func() {
			textField(c, pal, &f.baseURL, btnM, usable).Placeholder("https://api.example.com/v1").Grow(1)
		})
		prefRow(c, pal, "协议", "", func() { ui.Select(c, &f.protocol, protocolNames()).Width(260).Disabled(f.saving) })
	}
	keyPlaceholder := ""
	if custom {
		keyPlaceholder = "本地网关可留空"
	}
	keyHint := ""
	if zcode {
		keyHint = "或用 ZCode 登录拿到"
	}
	if chatgpt {
		s.chatgptRow(c, pal, usable)
	} else {
		prefRow(c, pal, "API key", keyHint, func() {
			in := textField(c, pal, &f.key, btnM, usable).Password().Grow(1)
			if keyPlaceholder != "" {
				in.Placeholder(keyPlaceholder)
			}
			if zcode {
				chip := chipButton(c, pal, "zcode-login", "ZCode 登录", false).Shrink(0)
				chip.Children(func() {
					ui.Text(c, "ZCode 登录").FontSize(12).TextColor(t.Text).SingleLine()
				})
				if usable {
					chip.PopoverMenuButton(func(mn *ui.Menu) {
						for _, l := range credentials.ZCodeLogins {
							if mn.Item(l.Name + "（" + l.Host + "）").Radio(false).Chosen() {
								s.startZCode(l)
							}
						}
					})
				}
			}
		})
	}
	if custom {
		prefRow(c, pal, "模型", "", func() {
			textField(c, pal, &f.model, btnM, usable).Placeholder("例如：qwen3-coder").Grow(1)
		})
	} else if p.BaseEnv != "" {
		prefRow(c, pal, "接口地址", "", func() {
			textField(c, pal, &f.baseURL, btnM, usable).Placeholder("可选，默认地址").Grow(1)
		})
	}
	missing := f.missing(custom)
	if chatgpt {
		// The sign-in is the whole connection: nothing is typed in.
		missing = nil
	}
	ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		switch {
		case f.chatgpt != nil && f.chatgpt.err != "":
			ui.Text(c, "ChatGPT 登录失败："+f.chatgpt.err).FontSize(12.5).TextColor(t.Danger).Grow(1).MinWidth(0).Selectable()
		case f.chatgpt != nil && f.chatgpt.flow != nil:
			ui.Text(c, "已在浏览器打开 ChatGPT 的登录页，完成授权后这里自动连接。").FontSize(12).TextColor(pal.subtle).Grow(1).MinWidth(0).Selectable()
		case f.chatgpt != nil:
			ui.Text(c, "正在打开 ChatGPT 的登录页，完成授权后这里自动连接。").FontSize(12).TextColor(pal.subtle).Grow(1).MinWidth(0).Selectable()
		case f.zcode != nil && f.zcode.err != "":
			ui.Text(c, "ZCode 登录失败："+f.zcode.err).FontSize(12.5).TextColor(t.Danger).Grow(1).MinWidth(0).Selectable()
		case f.zcode != nil && f.zcode.flow != nil:
			ui.Text(c, "已在浏览器打开 ZCode 的登录页，完成授权后这里自动保存。").FontSize(12).TextColor(pal.subtle).Grow(1).MinWidth(0).Selectable()
		case f.zcode != nil:
			ui.Text(c, "正在打开 ZCode 的登录页，完成授权后这里自动保存。").FontSize(12).TextColor(pal.subtle).Grow(1).MinWidth(0).Selectable()
		case f.err != "":
			ui.Text(c, f.err).FontSize(12.5).TextColor(t.Danger).Grow(1).MinWidth(0)
		case len(missing) > 0:
			ui.Text(c, "还要填："+strings.Join(missing, "、")).FontSize(12).TextColor(pal.subtle).Grow(1).MinWidth(0)
		default:
			ui.Spacer(c)
		}
		if f.saving || (f.zcode != nil && f.zcode.err == "") || (f.chatgpt != nil && f.chatgpt.err == "") {
			ui.Spinner(c)
		}
		if button(c, btnSecondary, "取消").Clicked() && !f.saving {
			s.dropForm()
		}
		// The ChatGPT subscription is connected by its sign-in, not a save.
		if !chatgpt && usableButton(c, btnPrimary, "保存", len(missing) == 0 && !f.saving).Clicked() && !f.saving {
			f.saving = true
			s.addCredential()
		}
	})
}

// chatgptRow is the ChatGPT subscription's row on the credential form: the
// sign-in that connects it, or the account it is connected as and the way
// out.
func (s *Shell) chatgptRow(c *ui.Context, pal *palette, usable bool) {
	t := c.Theme()
	cred, connected := s.chatgptCred()
	if connected {
		email, plan := "", ""
		if a := s.chatgptAuth; a != nil {
			email, plan = a.Email, a.Plan
		}
		prefRow(c, pal, "ChatGPT", "已连接", func() {
			who := email
			if who == "" {
				who = cred.Label
			}
			if plan != "" {
				who += " · " + plan
			}
			ui.Text(c, who).FontSize(12.5).TextColor(t.Text).Grow(1).MinWidth(0).SingleLine()
			if smallButton(c, btnGhost, "退出登录").Clicked() && usable {
				s.chatgptSignOut(cred)
			}
		})
		return
	}
	prefRow(c, pal, "ChatGPT", "用浏览器登录 ChatGPT（Codex 订阅）", func() {
		if smallButton(c, btnGhost, "ChatGPT 登录").Clicked() && usable {
			s.startChatGPT()
		}
	})
}

// chatgptCred is the connected ChatGPT credential, if any: one subscription
// is connected at a time.
func (s *Shell) chatgptCred() (credentials.Credential, bool) {
	for _, cr := range s.creds {
		if cr.Provider == credentials.ChatGPT {
			return cr, true
		}
	}
	return credentials.Credential{}, false
}

// chatgptSignOut forgets the ChatGPT subscription and tells the next
// runtime to drop dsh's record of it. The store work stays off the UI
// thread, as every other credential change.
func (s *Shell) chatgptSignOut(cred credentials.Credential) {
	go func() {
		err := s.App.Creds.Remove(cred.ID)
		if err == nil {
			err = s.App.Creds.ChatGPTSignOut()
		}
		s.reload()
		s.post(func() {
			if err != nil {
				s.notice = "无法退出 ChatGPT 登录：" + describe(err)
				return
			}
			s.notice = "已退出 ChatGPT 登录"
			s.dropForm()
		})
	}()
}

// startChatGPT opens the ChatGPT sign-in flow for the credential form: the
// worker listens on the Codex callback address, the browser opens the page
// once it is there, and the grant the callback gives connects the account —
// as magpie adds one.
func (s *Shell) startChatGPT() {
	s.cancelChatGPT()
	f := &s.form
	ctx, cancel := context.WithCancel(context.Background())
	run := &chatgptLoginUI{cancel: cancel}
	f.chatgpt = run
	f.err = ""
	gen := f.gen
	go func() {
		flow, err := credentials.ChatGPTStart(ctx, startChatGPTClient)
		s.post(func() {
			// The form was closed, or another sign-in started.
			if s.form.gen != gen || s.form.chatgpt != run {
				return
			}
			if err != nil {
				cancel()
				run.err = describe(err)
				return
			}
			run.flow = flow
			openURL(flow.URL)
		})
		if err != nil {
			return
		}
		auth, perr := flow.Wait(ctx)
		s.post(func() { s.chatgptDone(gen, run, cancel, auth, perr) })
	}()
}

// startChatGPTClient is the HTTP client a ChatGPT sign-in asks with, nil the
// default one; a var, for the tests.
var startChatGPTClient *http.Client

// chatgptDone is what a finished sign-in gives the form: the grant fills
// the key and the save connects the account on its own; a failure stays and
// says so. A closed form, or another sign-in, says nothing to fill.
func (s *Shell) chatgptDone(gen int, run *chatgptLoginUI, cancel context.CancelFunc, auth *credentials.ChatGPTAuth, err error) {
	if s.form.gen != gen || s.form.chatgpt != run {
		return
	}
	if err != nil {
		run.err = describe(err)
		return
	}
	if strings.TrimSpace(s.form.label) == "" {
		s.form.label = auth.Email
	}
	s.form.key = auth.Grant()
	s.form.chatgpt = nil
	cancel()
	f := &s.form
	f.saving = true
	s.addCredential()
}

// cancelChatGPT stops a ChatGPT sign-in in flight on the credential form.
func (s *Shell) cancelChatGPT() {
	if s.form.chatgpt != nil {
		if s.form.chatgpt.cancel != nil {
			s.form.chatgpt.cancel()
		}
		if s.form.chatgpt.flow != nil {
			s.form.chatgpt.flow.Close()
		}
		s.form.chatgpt = nil
	}
}

// startZCode opens ZCode's sign-in flow for the credential form: the worker
// POSTs cli/init and polls, the browser opens the sign-in page once it is
// there, and the key the poll gives fills the form and saves it — the
// account is connected the moment the sign-in completes, as magpie adds one.
func (s *Shell) startZCode(l credentials.ZCodeLogin) {
	s.cancelZCode()
	f := &s.form
	ctx, cancel := context.WithCancel(context.Background())
	run := &zcodeLoginUI{login: l.ID, cancel: cancel}
	f.zcode = run
	f.err = ""
	gen := f.gen
	go func() {
		flow, err := credentials.ZCodeStart(ctx, startZCodeClient, l.ID)
		s.post(func() {
			// The form was closed, or another sign-in started.
			if s.form.gen != gen || s.form.zcode != run {
				return
			}
			if err != nil {
				cancel()
				run.err = describe(err)
				return
			}
			run.flow = flow
			openURL(flow.URL)
		})
		if err != nil {
			return
		}
		auth, perr := flow.Poll(ctx)
		s.post(func() { s.zcodeDone(gen, run, cancel, auth, perr) })
	}()
}

// startZCodeClient is the HTTP client a ZCode sign-in asks with, nil the
// default one; a var, for the tests to delay the answers.
var startZCodeClient *http.Client

// zcodeDone is what a finished sign-in gives the credential form: the key
// fills it and the save connects the account on its own; a failure stays
// and says so. The form was closed, or another sign-in started, says
// nothing to fill.
func (s *Shell) zcodeDone(gen int, run *zcodeLoginUI, cancel context.CancelFunc, auth *credentials.ZCodeAuth, err error) {
	if s.form.gen != gen || s.form.zcode != run {
		return
	}
	if err != nil {
		run.err = describe(err)
		return
	}
	if strings.TrimSpace(s.form.label) == "" {
		s.form.label = auth.Email
	}
	s.form.key = auth.Key
	s.form.zcode = nil
	cancel()
	f := &s.form
	f.saving = true
	s.addCredential()
}

// cancelZCode stops a ZCode sign-in in flight on the credential form.
func (s *Shell) cancelZCode() {
	if s.form.zcode != nil {
		if s.form.zcode.cancel != nil {
			s.form.zcode.cancel()
		}
		s.form.zcode = nil
	}
}

// dropForm closes the credential form, stopping a sign-in in flight.
func (s *Shell) dropForm() {
	s.cancelZCode()
	s.cancelChatGPT()
	s.form = credForm{}
}

// missing names the form's empty required fields, in the order shown. A
// custom endpoint's key is optional: a local gateway may check none.
func (f *credForm) missing(custom bool) []string {
	var out []string
	need := func(v, name string) {
		if strings.TrimSpace(v) == "" {
			out = append(out, name)
		}
	}
	need(f.label, "名称")
	if custom {
		need(f.baseURL, "接口地址")
		need(f.model, "模型")
	} else {
		need(f.key, "API key")
	}
	return out
}

// modelPicker lists a credential's models to tick: the service's list
// when it gives one, and any model name typed in.
func (s *Shell) modelPicker(c *ui.Context, pal *palette, cr credentials.Credential, m *modelPick) {
	t := c.Theme()
	ui.Column(c).Padding(12, 16, 12).Gap(8).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			status, col := fmt.Sprintf("已选 %d 个", len(m.picked)), t.TextMuted
			switch {
			case m.fetching:
				status = "正在获取模型列表…"
			case m.saveErr != "":
				status, col = "保存失败："+m.saveErr, t.Danger
			case m.err != "":
				if modelsUnsupported(m.err) {
					status = "这个服务不支持列出模型，直接输入模型名添加。"
				} else {
					status, col = "获取失败："+m.err, t.Danger
				}
			case m.remote != nil:
				status = fmt.Sprintf("%d 个可用 · 已选 %d 个", len(m.remote), len(m.picked))
			}
			ui.Text(c, status).FontSize(12).TextColor(col).Grow(1).MinWidth(0).Selectable()
			if credentials.CanList(cr) && !m.fetching && !m.saving && !s.isRemote() && smallButton(c, btnGhost, "刷新列表").Clicked() {
				s.fetchModels(cr)
			}
			if m.fetching || m.saving {
				ui.Spinner(c)
			}
		})
		if m.saving {
			return
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			in := textField(c, pal, &m.filter, btnM, true).Grow(1).MinWidth(0).Placeholder("搜索模型，或填写完整模型名")
			name := strings.TrimSpace(m.filter)
			add := usableButton(c, btnSecondary, "添加模型", name != "" && !m.has(name)).Clicked()
			if (in.Submitted() || add) && name != "" {
				if !m.has(name) {
					m.toggle(name)
				}
				m.filter = ""
			}
		})
		typed := strings.TrimSpace(m.filter)
		// Ticked ones first, in the order ticked, then the service's.
		all := append([]string(nil), m.picked...)
		for _, id := range m.remote {
			if !m.has(id) {
				all = append(all, id)
			}
		}
		var shown []string
		for _, id := range all {
			if typed == "" || strings.Contains(strings.ToLower(id), strings.ToLower(typed)) {
				shown = append(shown, id)
			}
		}
		const most = 120
		more := 0
		if len(shown) > most {
			more, shown = len(shown)-most, shown[:most]
		}
		ui.Row(c).Gap(4).Wrap().Children(func() {
			for _, id := range shown {
				if pickChip(c, pal, id, m.has(id)) {
					m.toggle(id)
				}
			}
		})
		if len(shown) == 0 && typed != "" {
			ui.Text(c, "没有匹配项，可添加完整模型名后保存。").FontSize(12).TextColor(t.TextMuted)
		}
		if more > 0 {
			ui.Text(c, fmt.Sprintf("还有 %d 个，输入关键词筛选。", more)).FontSize(11.5).TextColor(pal.subtle)
		}

	})
}

// modelsUnsupported reports whether err is the service saying it has no
// model list (a 404 or an unimplemented endpoint). That is not a failure the
// user can act on, so the picker says so instead of showing it in red.
func modelsUnsupported(err string) bool {
	l := strings.ToLower(err)
	return strings.Contains(l, "404") || strings.Contains(l, "not found") ||
		strings.Contains(l, "unsupported") || strings.Contains(l, "未实现") || strings.Contains(l, "不支持")
}

// pickChip is one model to tick on or off.
func pickChip(c *ui.Context, pal *palette, model string, on bool) bool {
	t := c.Theme()
	chip := chipButton(c, pal, "pick:"+model, model, on)
	chip.Children(func() {
		if on {
			ui.Icon(c, icCheck).Size(12, 12).TextColor(t.Accent)
		}
		ui.Text(c, model).FontSize(12).TextColor(t.Text)
	})
	return chip.Clicked()
}

// compactionSettings is when a conversation nearing its window is
// compacted, for every model; each model's cap is on its row above.
func (s *Shell) compactionSettings(c *ui.Context, pal *palette) {
	settingsGroup(c, pal, "上下文与压缩", func() {
		s.compactionRows(c, pal)
	})
}

func (s *Shell) compactionRows(c *ui.Context, pal *palette) {
	cp := s.settings.Compaction
	prefRow(c, pal, "自动压缩", "", func() {
		on := !cp.Off
		if toggle(c, &on).Label("自动压缩").Changed() {
			st := s.settings
			st.Compaction.Off = !on
			s.saveSettings(st)
		}
	})
	prefRow(c, pal, "压缩时机", "", func() {
		cur := cp.Threshold
		if cur <= 0 || cur >= 100 {
			cur = app.DefaultThreshold
		}
		var options []string
		pick := ""
		for _, n := range thresholds {
			o := fmt.Sprintf("%d%%", n)
			if n == app.DefaultThreshold {
				o += "（默认）"
			}
			if n == cur {
				pick = o
			}
			options = append(options, o)
		}
		if ui.Select(c, &pick, options).Label("压缩时机").Width(140).Disabled(cp.Off).Changed() {
			for i, o := range options {
				if o == pick {
					st := s.settings
					st.Compaction.Threshold = thresholds[i]
					if thresholds[i] == app.DefaultThreshold {
						st.Compaction.Threshold = 0
					}
					s.saveSettings(st)
				}
			}
		}
	})
}

// menuChip is a small menu button showing text.
func menuChip(c *ui.Context, pal *palette, text, label string) ui.Element {
	t := c.Theme()
	chip := ui.Row(c).Key("chip:"+label).Height(22).Padding(0, 4, 0, 4).Gap(2).AlignItems(ui.Center).Radius(6).Cursor(ui.CursorPointer).Focusable().Label(label).Shrink(0)
	if chip.Hovered() {
		chip.Background(pal.hover)
	}
	chip.Children(func() {
		ui.Text(c, text).FontSize(12).FontWeight(600).TextColor(t.Text).SingleLine()
		ui.Icon(c, icChevron).Size(11, 11).TextColor(pal.subtle)
	})
	return chip
}

// runTrail is the right of a task composer's foot: the model the task runs
// with at which thinking effort, switched in one panel (modelPanel), and how
// full its context is. A workspace not on the personal credentials shows only
// the context it took. The panels open over the composer.
func (s *Shell) runTrail(c *ui.Context, pal *palette, v *wsView, tk *taskView, fit composerFit) {
	if program, ok := strings.CutPrefix(v.draftRuntime, draftTerminal); tk == nil && ok {
		s.cliChip(c, pal, v, program, fit)
		return
	}
	used := 0
	if tk != nil {
		used = tk.session.Context
	}
	// The model and its effort are the window's own in a personal workspace;
	// an org's workspace runs with what the org gives it, which is not the
	// personal default and is not named here.
	var def *credentials.Credential
	if v.ws.OwnerName() == workspace.Personal {
		def = s.defaultCred()
	}
	// The ring opens what the context holds. Nothing used yet is nothing to
	// say: the foot carries no ring until a turn has taken some of it.
	meter := func(limit int) {
		if used <= 0 {
			return
		}
		var u events.Usage
		if tk != nil {
			u = tk.session.Usage
		}
		m := contextMeter(c, pal, used, limit, s.settings.Compaction, fit.percent)
		if m.Clicked() {
			s.ctxMenu = !s.ctxMenu
		}
		ui.PopoverBase(c, m, &s.ctxMenu, func(panel ui.Element) {
			floatSurface(c, pal, panel.AttachTo(m, ui.AnchorBottomRight, ui.AnchorTopRight).Margin(4, 0, 0, 0).Width(280).Padding(12, 12))
			s.contextPanel(c, pal, v, tk, used, limit, u, s.settings.Compaction)
		})
	}
	if v.ws.OwnerName() == cloisterPluginName && !s.isRemote() {
		s.orgModelChip(c, pal, v, tk, fit)
		meter(0)
		return
	}
	if def == nil {
		// An org's workspace runs with what the org gives it: no model to
		// pick here, but the ring still says how full the context is.
		meter(0)
		return
	}
	m, limit := s.runModel(*def)
	chip := s.runChip(c, pal, *def, m, fit)
	if chip.Clicked() {
		s.runMenu = !s.runMenu
	}
	running := tk != nil && tk.session.Running()
	ui.PopoverBase(c, chip, &s.runMenu, func(panel ui.Element) {
		floatSurface(c, pal, panel.AttachTo(chip, ui.AnchorBottomRight, ui.AnchorTopRight).Margin(4, 0, 0, 0).Width(312).Padding(4))
		s.modelPanel(c, pal, modelMenu{
			cur: *def, model: m, used: used, limit: limit, showCtx: true, running: running,
			pick:  func(id, model string) { s.switchModel(id, model) },
			setup: func() { s.runMenu = false; s.page, s.prefs.tab = PageSettings, tabModel },
		})
	})
	meter(limit)
}

// executorChip is who runs this message. A task not started yet picks among
// the readies (the user's picker in every workspace, org ones included, ADR
// 0008 决定 8); a task that started says who runs it, in small words, and
// offers only a hand-over to another agent.
func (s *Shell) executorChip(c *ui.Context, pal *palette, v *wsView, tk *taskView, fit composerFit) {
	t := c.Theme()
	if tk != nil {
		kind := tk.meta.RuntimeKind()
		name := s.runtimeTitle(kind)
		if s.switchBlocked(tk) != "" {
			// Fixed at launch: the words alone, no picker to open.
			ui.Row(c).Key("rt-locked").Gap(4).AlignItems(ui.Center).Shrink(0).
				Tooltip("会话创建后固定使用该运行时").Children(func() {
				s.executorMark(c, kind, 16)
				if fit.executor {
					ui.Text(c, name).FontSize(11.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…").MaxWidth(fit.wide(180))
				}
			})
			return
		}
		chip := composerChip(c, pal, "rt-locked", "运行时", false).Tooltip("会话创建后固定使用该运行时；点这里可以切换给别的 Agent 接着做")
		chip.Shrink(0)
		chip.Children(func() {
			s.executorMark(c, kind, 16)
			if fit.executor {
				ui.Text(c, name).FontSize(11.5).FontWeight(500).TextColor(t.TextMuted).SingleLine().Ellipsis("…").MaxWidth(fit.wide(180))
			}
			if fit.chevron {
				ui.Icon(c, icChevron).Size(10, 10).TextColor(pal.subtle).Shrink(0)
			}
		})
		chip.PopoverMenuButton(func(mn *ui.Menu) { s.switchMenu(mn, v, tk) })
		return
	}
	defKind := s.settings.RuntimeFor("")
	curKind := v.draftRuntime
	if curKind == "" {
		curKind = defKind
	}
	if !strings.HasPrefix(curKind, draftTerminal) {
		curKind = alrt.NormalizeKind(curKind)
	}
	name := s.runtimeTitle(curKind)
	if !s.isRuntimeReady(curKind) && !strings.HasPrefix(curKind, draftTerminal) {
		name += s.runtimeUnavailableSuffix(curKind)
	}
	// 交给 is who takes the task: Index, who runs it here on a runtime of
	// the user's choosing, or one of the bots, whose card it becomes. Both
	// are in the one menu; a bot's task runs as the bot sets it.
	ct, toBot := s.draftBot(v)
	who := "交给 " + name
	if toBot {
		who = "交给 " + ct.Name
	}
	tip := "交给谁做这个任务；任务开始后固定"
	if toBot {
		tip = "交给「" + ct.Name + "」：它按自己的设定跑，任务开始后固定"
	}
	chip := composerChip(c, pal, "rt-pick", "运行时", false).Tooltip(tip).Shrink(0)
	chip.Children(func() {
		if toBot {
			s.botFace(c, ct, 16)
		} else {
			s.executorMark(c, curKind, 16)
		}
		if fit.executor {
			ui.Text(c, who).FontSize(12).FontWeight(600).TextColor(t.Text).SingleLine().Ellipsis("…").MaxWidth(fit.wide(180))
		}
		if fit.chevron {
			ui.Icon(c, icChevron).Size(11, 11).TextColor(pal.subtle).Shrink(0)
		}
	})
	chip.PopoverMenuButton(func(mn *ui.Menu) { s.assigneeMenu(mn, v, curKind, defKind, name, toBot) })
}

// assigneeMenu is 交给's menu: Index first, then the bots, then the runtime
// Index would run on. A bot's task runs as the bot sets it, so its runtimes
// stay out of the way.
func (s *Shell) assigneeMenu(mn *ui.Menu, v *wsView, curKind, defKind, curName string, toBot bool) {
	if mn.Item("交给「" + s.agentName() + "」").Radio(!toBot).Chosen() {
		v.draftBot = ""
	}
	for _, ct := range s.otherContacts() {
		key := ct.Home + "/" + ct.ID
		if mn.Item("交给「" + ct.Name + "」").Radio(toBot && v.draftBot == key).Chosen() {
			v.draftBot = key
		}
	}
	mn.Separator()
	if toBot {
		mn.Item("交给 bot 的任务按它的设定运行").Disabled(true)
		return
	}
	s.runtimePickMenu(mn, v, curKind, defKind, curName)
}

// runtimePickMenu lists who can run a new task: the readies, the user's own
// agents (ADR 0014「入口」), and the way to the settings.
func (s *Shell) runtimePickMenu(mn *ui.Menu, v *wsView, curKind, defKind, curName string) {
	if !s.isRuntimeReady(curKind) && !strings.HasPrefix(curKind, draftTerminal) {
		mn.Item(curName).Radio(true).Disabled(true)
	}
	for _, rt := range s.readyRuntimes() {
		itemLabel := rt.Title
		if rt.Kind == defKind {
			itemLabel += "（默认）"
		}
		if mn.Item(itemLabel).Radio(rt.Kind == curKind).Chosen() {
			if rt.Kind == defKind {
				v.draftRuntime = ""
			} else {
				v.draftRuntime = rt.Kind
			}
		}
	}
	// The user's own agents, in a terminal session (ADR 0014「入口」), on
	// this device or its resident host (sessionAgents).
	if !s.isRemote() || s.showsHost() {
		mn.Separator()
		for _, a := range s.sessionAgents() {
			k := draftTerminal + a.ID
			if mn.Item(s.runtimeTitle(k)).Radio(curKind == k).Chosen() {
				v.draftRuntime = k
			}
		}
	}
	mn.Separator()
	if mn.Item("运行时设置…").Chosen() {
		s.page, s.prefs.tab = PageSettings, tabAgents
		s.setSectionOpen("agents:runtimes", true)
	}
	if !s.isRemote() && mn.Item("管理 Agent…").Chosen() {
		s.page, s.prefs.tab = PageSettings, tabAgents
	}
}

// executorMark is the small picture of whoever runs a message: the agent's
// logo, or Index's stone. Index runs on more than one runtime (the built-in
// one, and the older 助手 kind her plugin carried), and she is one person
// everywhere: those draw her face, never the runtime's own mark.
func (s *Shell) executorMark(c *ui.Context, kind string, size float32) {
	if id, ok := strings.CutPrefix(kind, draftTerminal); ok {
		agentMark(c, id, size)
		return
	}
	switch {
	case kind == "dsh", alrt.NormalizeKind(kind) == alrt.KindIndex:
		avatar(c, s.indexFace(), size)
	default:
		agentMark(c, kind, size)
	}
}

// worktreeMark says, after 交给, that the new task runs in its own copy of
// the folder: every new task does where the workspace can grow one.
func (s *Shell) worktreeMark(c *ui.Context, pal *palette, v *wsView) {
	if !s.newTaskWorktree(v) {
		return
	}
	ui.Row(c).Key("wt-mark").Size(composerCtlH, composerCtlH).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).
		Tooltip("每个任务都在自己的独立副本里运行，改动不会直接写进当前文件夹；在任务里继续发消息补充需求，仍在同一个副本里改").Children(func() {
		ui.Icon(c, icCopy).Size(15, 15).TextColor(c.Theme().Accent)
	})
}

// worktreeReason is why the workspace cannot grow task worktrees, "" when
// it can; probed once per view.
func (s *Shell) worktreeReason(v *wsView) string {
	if !v.wtChecked {
		v.wtChecked = true
		v.wtReason = ""
		if v.ws.OwnerName() != workspace.Personal {
			v.wtReason = "挂载的工作区不能用独立副本"
		} else if _, err := worktree.Available(v.ws.Dir); err != nil {
			v.wtReason = err.Error()
		}
	}
	return v.wtReason
}

// newTaskWorktree reports whether a new task in v gets its own worktree:
// always, unless the workspace cannot grow one (not a git repository, or
// an organization workspace), where it runs in the folder as before.
func (s *Shell) newTaskWorktree(v *wsView) bool {
	return s.worktreeReason(v) == ""
}

// runModel is what the runtime knows of cr's current model (ModelInfo) and
// the context a task gets with it: the runtime's window, or the size chosen
// for it.
func (s *Shell) runModel(cr credentials.Credential) (catalog.Model, int) {
	m := s.App.ModelInfo(cr, credentials.ModelOf(cr))
	limit := m.Context
	if limit <= 0 {
		limit = catalog.DefaultContext
	}
	if n := cr.Context[m.ID]; n > 0 && n <= m.Max {
		limit = n
	}
	return m, limit
}

// effortStops are the positions of the effort slider: the service's
// default first, then the efforts m takes, least thinking first.
func effortStops(m catalog.Model) []string {
	return append([]string{""}, m.Efforts...)
}

// effortName is how the composer says effort; "" is the service's default.
func effortName(effort string) string {
	if effort == "" {
		return "默认"
	}
	return effortNames[effort]
}

// runEffort is the effort tasks run m at on credential credID: the remembered
// one for that model if m takes it, else "" (the service's default).
func (s *Shell) runEffort(credID string, m catalog.Model) string {
	want := s.settings.EffortFor(credID, m.ID)
	if m.Supports(want) {
		return want
	}
	return ""
}

// runChip shows what runs the task: the model's name and, for one that
// thinks, a meter of its effort with the effort's name. A click opens the run
// panel. The name ellipsizes to fit.modelName, and under 380 the chip is its
// mark alone.
func (s *Shell) runChip(c *ui.Context, pal *palette, cr credentials.Credential, m catalog.Model, fit composerFit) ui.Element {
	chip := composerChip(c, pal, "run", "模型与思考强度", s.runMenu).Tooltip("用什么跑：" + m.ID + " · " + effortName(s.runEffort(cr.ID, m)))
	chip.Shrink(1)
	chip.Children(func() {
		s.modelChipBody(c, pal, cr, m, fit, "", false)
	})
	return chip
}

// modelChipBody draws the inside of a composer's model chip, shared by tasks
// and bots alike: the model's name (or mark when narrow), an optional quiet
// tag (e.g. 默认), the thinking effort meter when the model supports effort,
// and the chevron (or spinner while saving).
func (s *Shell) modelChipBody(c *ui.Context, pal *palette, cr credentials.Credential, m catalog.Model, fit composerFit, tag string, busy bool) {
	t := c.Theme()
	// Under 380 the chip is one button of its parts: the mark, the effort's
	// meter and the chevron, the meter's rule left out so the three read as
	// one chip rather than as a row of things.
	mark := fit.modelName <= 0
	if mark {
		ui.Icon(c, icModel).Size(15, 15).TextColor(t.TextMuted).Shrink(0)
	} else {
		// The name the model was chosen by, which is what the settings page
		// lists it under; the catalog's bare id only when there is none.
		name := credentials.ModelOf(cr)
		if name == "" {
			name = m.ID
		}
		ui.Text(c, name).FontSize(12.5).FontWeight(500).SingleLine().Ellipsis("…").MinWidth(0).MaxWidth(fit.modelName)
		if tag != "" {
			ui.Text(c, tag).FontSize(10.5).TextColor(pal.subtle).Padding(2, 4).Radius(radS).Background(pal.hover).Shrink(0)
		}
	}
	if len(m.Efforts) > 0 {
		stops := effortStops(m)
		cur := indexOf(stops, s.runEffort(cr.ID, m))
		if !mark {
			ui.Box(c).Width(1).Height(12).Background(pal.hairline).Shrink(0)
		}
		// One bar per effort, lit up to the chosen one; none lit at
		// the service's default.
		n := len(stops) - 1
		ui.Box(c).Size(float32(n*4-1), 11).Shrink(0).Draw(func(p *ui.Painter, r ui.Rect) {
			for i := 1; i <= n; i++ {
				h := 4 + 7*float32(i)/float32(n)
				col := pal.hairline
				if i <= cur {
					col = t.Accent
				}
				p.Fill(ui.Rect{X: r.X + float32(i-1)*4, Y: r.Y + r.H - h, W: 3, H: h}, col, 1)
			}
		})
		if fit.effort {
			ui.Text(c, effortName(stops[cur])).FontSize(12).TextColor(t.TextMuted).SingleLine().Shrink(0)
		}
	}
	if busy {
		ui.Spinner(c).Size(11, 11)
	} else if fit.chevron {
		ui.Icon(c, icChevron).Size(12, 12).TextColor(pal.subtle).Shrink(0)
	}
}

// modelMenu is what the model chip opens, for a task and for a bot alike: the
// models of every service, grouped by service, the thinking effort under
// them, and 模型设置… at the bottom. A bot's adds 跟随默认 on top, and a task's
// says how much of the model's context it took.
type modelMenu struct {
	cur      credentials.Credential // the service of the model chosen
	model    catalog.Model          // and the model itself
	used     int                    // the context the task took of...
	limit    int                    // ...the model's, when showCtx
	showCtx  bool
	running  bool   // a turn is going: a model picked now reaches it next round
	bot      bool   // a bot's own model: 跟随默认 on top
	defModel string // the default's name, for 跟随默认
	follow   bool   // the bot runs on the default
	pick     func(id, model string)
	follow_  func() // the bot goes back to the default
	setup    func() // 模型设置…
}

// modelPanel draws m: the choices, then the effort, then the way to settings.
func (s *Shell) modelPanel(c *ui.Context, pal *palette, m modelMenu) {
	t := c.Theme()
	heading := func(text string) { panelHeading(c, pal, text) }
	rule := func() { ui.Box(c).Height(1).Background(pal.hairline).Margin(4, 4) }
	row := func(id, model string, on bool) bool {
		as := credentials.Credential{}
		for _, cr := range s.creds {
			if cr.ID == id {
				as = cr
			}
		}
		as.Model = model
		_, size := s.runModel(as)
		return listRow(c, pal, "m:"+id+"/"+model, model, false, func() {
			ui.Box(c).Size(14, 14).Shrink(0).Children(func() {
				if on {
					ui.Icon(c, icCheck).Size(14, 14).TextColor(t.Accent)
				}
			})
			ui.Text(c, model).FontSize(13).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			ui.Text(c, tokens(size)).FontSize(11).TextColor(pal.subtle).Shrink(0)
		})
	}

	heading("模型")
	if m.bot {
		if listRow(c, pal, "follow-default", "跟随默认", false, func() {
			ui.Box(c).Size(14, 14).Shrink(0).Children(func() {
				if m.follow {
					ui.Icon(c, icCheck).Size(14, 14).TextColor(t.Accent)
				}
			})
			ui.Text(c, "跟随默认").FontSize(13).Grow(1).MinWidth(0)
			ui.Text(c, m.defModel).FontSize(11.5).TextColor(pal.subtle).Shrink(0).SingleLine().Ellipsis("…")
		}) && !m.follow && m.follow_ != nil {
			m.follow_()
		}
	}
	if m.running {
		ui.Text(c, "这一轮还在跑：换了模型从下一轮起生效。").FontSize(11.5).TextColor(t.TextMuted).Padding(0, 8, 4)
	}
	// A service's name over its models, one service: no name, it says nothing.
	ui.Column(c).Gap(1).MaxHeight(240).Children(func() {
		ui.Scroll(c).Children(func() {
			for _, cr := range s.creds {
				models := credentials.EnabledModels(cr)
				if len(models) == 0 {
					continue
				}
				if len(s.creds) > 1 {
					ui.Text(c, cr.Label).Key("svc:"+cr.ID).FontSize(11).TextColor(pal.subtle).Padding(4, 8, 2).SingleLine()
				}
				// The check is on the model this window asks for, by the
				// name it was chosen by: the catalog's bare id is not
				// always the name the service was given.
				chosen := credentials.ModelOf(m.cur)
				for _, model := range models {
					on := !m.follow && m.cur.ID == cr.ID && model == chosen
					if row(cr.ID, model, on) && !on {
						m.pick(cr.ID, model)
					}
				}
			}
		})
	})
	rule()

	stops := effortStops(m.model)
	cur := indexOf(stops, s.runEffort(m.cur.ID, m.model))
	ui.Column(c).Padding(2, 8, 4).Gap(4).Children(func() {
		if len(m.model.Efforts) == 0 {
			panelHeading(c, pal, "思考强度")
			ui.Text(c, "这个模型不能调思考强度，按服务商默认运行。").FontSize(12).TextColor(pal.subtle)
			return
		}
		s.effortSlider(c, pal, stops, cur, func(effort string) {
			s.setEffortFor(m.cur.ID, m.model.ID, effort)
		})
	})

	if m.showCtx {
		rule()
		ui.Column(c).Padding(2, 8, 4).Gap(8).Children(func() {
			cp := s.settings.Compaction
			panelHeading(c, pal, "上下文")
			ui.Row(c).AlignItems(ui.Center).Gap(2).Children(func() {
				ui.Text(c, tokens(m.used)+" /").FontSize(12).TextColor(t.TextMuted)
				// The size itself is a menu of the sizes the model takes.
				sizes, cur := app.ContextSizes(m.cur, m.model)
				menuChip(c, pal, tokens(m.limit), "上下文大小").PopoverMenuButton(func(mn *ui.Menu) {
					for _, n := range sizes {
						if mn.Item(sizeName(m.model, n)).Radio(n == cur).Chosen() && n != cur {
							s.setContext(m.cur.ID, m.model.ID, n)
						}
					}
				})
			})
			contextBar(c, pal, m.used, m.limit, cp)
			note := fmt.Sprintf("用到 %d%% 时自动压缩，较早的内容会被总结。", threshold(cp))
			if cp.Off {
				note = "自动压缩已关闭，上下文用满时任务会失败。"
			}
			if m.used == 0 {
				note = "发出消息后显示这个任务占用了多少。" + note
			}
			ui.Text(c, note).FontSize(11.5).TextColor(pal.subtle)
		})
	}
	rule()
	if navRow(c, pal, "run:settings", icGear, "模型设置…", false) && m.setup != nil {
		m.setup()
	}
}

// threshold is how full the context gets before it is compacted, in
// percent.
func threshold(cp app.Compaction) int {
	if cp.Threshold > 0 {
		return cp.Threshold
	}
	return app.DefaultThreshold
}

// contextColor warns as a task's context nears its compaction point, and
// more as it nears the end.
func contextColor(c *ui.Context, pal *palette, frac float64, cp app.Compaction) ui.Color {
	t := c.Theme()
	switch {
	case frac >= 0.95:
		return t.Danger
	case frac >= float64(threshold(cp))/100*0.9:
		return pal.waiting
	}
	return t.Accent
}

// contextMeter is a ring filled as far as a task's context is taken, with
// the share beside it while pct says the foot has room for it; limit 0 (the
// model not known) shows the tokens alone. A click opens contextPanel.
func contextMeter(c *ui.Context, pal *palette, used, limit int, cp app.Compaction, pct bool) ui.Element {
	t := c.Theme()
	tip := fmt.Sprintf("这个任务的上下文已用 %s tokens", tokens(used))
	frac := 0.0
	if limit > 0 {
		frac = min(1, float64(used)/float64(limit))
		tip = fmt.Sprintf("上下文已用 %s / %s tokens（%.0f%%）", tokens(used), tokens(limit), frac*100)
		if cp.Off {
			tip += "，自动压缩已关闭"
		} else {
			tip += fmt.Sprintf("，用到 %d%% 时自动压缩", threshold(cp))
		}
	}
	row := composerChip(c, pal, "ctx", "上下文", false).Tooltip(tip).Shrink(1)
	row.Padding(0, t.Space(1.5))
	row.Gap(4)
	row.Children(func() {
		// The ring is drawn whatever the model is known: with no limit it
		// stays empty and the share reads 0%.
		col := contextColor(c, pal, frac, cp)
		f := float32(frac)
		// The ring is the share taken, as the mockup's: a conic gradient
		// masked to a ring by its border.
		ui.Box(c).Size(14, 14).Radius(7).BorderWidth(2).Shrink(0).BorderConicGradient(ui.ConicGradient{Stops: []ui.GradientStop{
			{Color: col, At: 0}, {Color: col, At: f}, {Color: pal.hairline, At: f}, {Color: pal.hairline, At: 1},
		}})
		// Nothing used yet says nothing: the ring stays, the 0% does not.
		// With a share taken, the number is always there, and its word while
		// the foot has room for it: a ring with no number is a stray circle.
		if used > 0 {
			if pct {
				ui.Text(c, "上下文").FontSize(11.5).TextColor(pal.subtle).Shrink(0)
			}
			ui.Text(c, fmt.Sprintf("%.0f%%", frac*100)).FontSize(12).TextColor(t.TextMuted).FontFeatures("tnum").Shrink(0)
		}
	})
	return row
}

// contextPanel says what a task's context holds: how much of the limit is
// taken and left, when it is compacted, and how the latest request split
// between the cache and new input. limit 0 is a model not known.
func (s *Shell) contextPanel(c *ui.Context, pal *palette, v *wsView, tk *taskView, used, limit int, u events.Usage, cp app.Compaction) {
	t := c.Theme()
	line := func(label, value string) {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, label).FontSize(12.5).TextColor(t.TextMuted).Grow(1)
			ui.Text(c, value).FontSize(12.5).Shrink(0)
		})
	}
	ui.Column(c).Gap(8).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "上下文").FontSize(13).FontWeight(600).Grow(1)
			if limit > 0 {
				frac := min(1, float64(used)/float64(limit))
				ui.Text(c, fmt.Sprintf("%.0f%%", frac*100)).FontSize(13).FontWeight(600).TextColor(contextColor(c, pal, frac, cp))
			}
		})
		if used == 0 {
			ui.Text(c, "发出消息后显示这个任务占用了多少。").FontSize(12).TextColor(pal.subtle)
			return
		}
		if limit > 0 {
			contextBar(c, pal, used, limit, cp)
		}
		line("已用", tokens(used)+" tokens")
		if limit > 0 {
			line("上限", tokens(limit)+" tokens")
			line("剩余", tokens(max(0, limit-used))+" tokens")
			if cp.Off {
				line("自动压缩", "已关闭")
			} else {
				at := limit * threshold(cp) / 100
				line("自动压缩", fmt.Sprintf("用到 %d%%（%s）时", threshold(cp), tokens(at)))
				if used < at {
					line("距压缩", tokens(at-used)+" tokens")
				}
			}
		}
		// Where the task runs, and how far it has got: the facts the right
		// column's 上下文 tab used to carry.
		ui.Box(c).Height(1).Background(pal.hairline).Margin(2, 0)
		line("工作目录", shortDir(taskDir(v, tk)))
		device := s.localDeviceName()
		if s.isRemote() {
			device = s.remote.activeName
		}
		line("设备", device)
		line("执行者", s.executorName(tk))
		line("步数", fmt.Sprintf("%d 步", stepsOf(tk)))
		// Tasks saved before usage was kept have none until their next request.
		if u != (events.Usage{}) {
			ui.Box(c).Height(1).Background(pal.hairline).Margin(2, 0)
			ui.Text(c, "最近一次请求").FontSize(12).FontWeight(600).TextColor(t.TextMuted)
			in := u.Input + u.CacheRead + u.CacheWrite
			line("输入", tokens(in)+" tokens")
			if in > 0 && u.CacheRead > 0 {
				line("其中缓存命中", fmt.Sprintf("%s（%.0f%%）", tokens(u.CacheRead), float64(u.CacheRead)/float64(in)*100))
			}
			line("输出", tokens(u.Output)+" tokens")
		}
		note := "上下文按最近一次请求和回复计。"
		if cp.Off {
			note += "自动压缩关闭时，用满后这一轮会失败。"
		} else {
			note += "到压缩点时较早的内容会被总结成摘要。"
		}
		ui.Text(c, note).FontSize(11.5).TextColor(pal.subtle)
	})
}

// contextBar is the run panel's measure of a task's context: filled as far
// as it is taken, with a tick where it gets compacted.
func contextBar(c *ui.Context, pal *palette, used, limit int, cp app.Compaction) {
	frac := min(1, float64(used)/float64(limit))
	col := contextColor(c, pal, frac, cp)
	ui.Box(c).Height(6).Draw(func(p *ui.Painter, r ui.Rect) {
		p.Fill(r, pal.hairline, 3)
		if frac > 0 {
			p.Fill(ui.Rect{X: r.X, Y: r.Y, W: max(6, r.W*float32(frac)), H: r.H}, col, 3)
		}
		if !cp.Off {
			x := r.X + r.W*float32(threshold(cp))/100
			p.Fill(ui.Rect{X: x - 1, Y: r.Y - 2, W: 2, H: r.H + 4}, c.Theme().TextMuted, 1)
		}
	})
}

func indexOf(list []string, v string) int {
	for i, x := range list {
		if x == v {
			return i
		}
	}
	return 0
}

// setEffort makes effort the one tasks run at for the active model; the next
// send restarts an idle runtime with it. It shows at once, before the save comes back.
func (s *Shell) setEffort(effort string) {
	if def := s.defaultCred(); def != nil {
		s.setEffortFor(def.ID, credentials.ModelOf(*def), effort)
		return
	}
	s.setEffortFor("", "", effort)
}

// setEffortFor records effort for (credID, modelID) and saves settings.
func (s *Shell) setEffortFor(credID, modelID, effort string) {
	if credID != "" && modelID != "" {
		s.settings.SetEffortFor(credID, modelID, effort)
	} else {
		s.settings.ReasoningEffort = effort
	}
	s.saveSettings(s.settings)
}

// setModelEfforts saves or clears the per-model reasoning effort override.
func (s *Shell) setModelEfforts(id, model string, efforts []string, clear bool) {
	go func() {
		err := s.App.Creds.SetEfforts(id, model, efforts, clear)
		s.reload()
		if err != nil {
			s.post(func() { s.notice = "无法保存思考强度配置：" + describe(err) })
		}
	}()
}

// setContext sets the context of model on credential id; 0 goes back to
// the runtime's window.
func (s *Shell) setContext(id, model string, n int) {
	go func() {
		err := s.App.Creds.SetContext(id, model, n)
		s.reload()
		if err != nil {
			s.post(func() { s.notice = "无法保存上下文上限：" + describe(err) })
		}
	}()
}

// modelsUI is the model and credential controls' state kept on Shell.
type modelsUI struct {
	runMenu    bool // the run panel (model, effort, context) is open
	ctxMenu    bool // the context panel (what the task's context holds) is open
	form       credForm
	formGen    int                   // the newest credential form
	picks      map[string]*modelPick // credential id → its open model picker
	modelLists map[string]bool       // credential ids whose service is being asked for its models
}

// orgModelNameW is the least room the model's name keeps in an org
// workspace's chip: enough that 组织… or 自动… still reads as a model and not
// as one letter. The card narrowed by the side column takes the room from the
// other words first.
const orgModelNameW float32 = 72

// orgResolvedModel is the model an organization's gateway runs this
// workspace with, by name: the one chosen when it is not auto, else the model
// that answered the task shown, or else the last one that answered anything in
// the workspace ("" while nothing has answered yet, so the chip does not name
// a model it cannot know).
func (s *Shell) orgResolvedModel(v *wsView, tk *taskView, choice app.OrganizationModel) string {
	if choice.Credential != "" {
		for _, cr := range s.creds {
			if cr.ID == choice.Credential {
				return credentials.ModelOf(cr)
			}
		}
		return choice.Model
	}
	if choice.Model != "" && choice.Model != "auto" {
		return choice.Model
	}
	if tk != nil {
		if m := turnModel(tk.session.Entries); m != "" {
			return m
		}
	}
	if v != nil {
		var last *taskView
		for _, t := range v.tasks {
			if m := turnModel(t.session.Entries); m != "" && (last == nil || t.meta.UpdatedAt.After(last.meta.UpdatedAt)) {
				last = t
			}
		}
		if last != nil {
			return turnModel(last.session.Entries)
		}
	}
	return ""
}

// orgModelChip is the foot of an organization workspace's composer: the model
// the gateway runs with, in the same shape as every other composer's model
// chip (the name, a quiet tag, the chevron). The gateway and how it is picked
// live in the panel, not in the foot.
func (s *Shell) orgModelChip(c *ui.Context, pal *palette, v *wsView, tk *taskView, fit composerFit) {
	t := c.Theme()
	id := v.ws.ID
	s.orgCatalogFor(id, false)
	choice := s.settings.OrganizationModel(id)
	automatic := choice.Credential == "" && (choice.Model == "" || choice.Model == "auto")
	resolved := s.orgResolvedModel(v, tk, choice)
	name := resolved
	if name == "" {
		name = "自动"
	}
	var tip string
	switch {
	case choice.Credential != "":
		tip = "个人模型在本机请求：" + name + " · " + effortName(choice.Effort) + "（本地和云会话共用）"
	case !automatic:
		tip = "组织模型按组织给的设置运行：" + name + " · " + effortName(choice.Effort)
	case resolved != "":
		tip = "组织模型自动选，这一轮用的是 " + name + " · " + effortName(choice.Effort)
	default:
		tip = "组织模型按任务自动选 · " + effortName(choice.Effort)
	}
	chip := composerChip(c, pal, "org-model", "组织工作区模型", false).Tooltip(tip)
	chip.Shrink(1)
	chip.Children(func() {
		if fit.modelName > 0 {
			ui.Text(c, name).FontSize(12.5).FontWeight(500).SingleLine().Ellipsis("…").MinWidth(min(orgModelNameW, fit.modelName)).MaxWidth(fit.modelName)
			// The tag only when the name is a resolved one: "自动" alone
			// needs no label saying it is automatic.
			if automatic && resolved != "" {
				ui.Text(c, "自动").FontSize(10.5).TextColor(pal.subtle).Padding(2, 4).Radius(radS).Background(pal.hover).Shrink(0)
			}
		} else if automatic {
			ui.Text(c, "自动").FontSize(12.5).TextColor(t.TextMuted).Shrink(0)
		} else {
			ui.Icon(c, icModel).Size(15, 15).TextColor(t.TextMuted).Shrink(0)
		}
		if fit.chevron {
			ui.Icon(c, icChevron).Size(12, 12).TextColor(pal.subtle).Shrink(0)
		}
	})
	save := func(next app.OrganizationModel) { s.saveOrganizationModel(id, next) }
	chip.PopoverMenuButton(func(m *ui.Menu) {
		m.Submenu("组织模型", func(menu *ui.Menu) {
			catalog := s.orgCatalogFor(id, false)
			models := catalog.models
			for _, model := range append([]string{"auto"}, models...) {
				if menu.Item(model).Radio(choice.Credential == "" && choice.Model == model).Chosen() {
					save(app.OrganizationModel{Model: model, Effort: s.settings.EffortFor("", model)})
				}
			}
			if menu.Item("刷新组织模型").Disabled(catalog.loading).Chosen() {
				s.orgCatalogFor(id, true)
			}
		})
		m.Submenu("个人模型 · 本机请求", func(menu *ui.Menu) {
			menu.Item("公开和内部工作区可用 · 请求先脱敏").Disabled(true)
			for _, cr := range s.creds {
				_, e := app.DeviceEndpoint(cr)
				name := cr.Label
				if name == "" {
					name = cr.Provider
				}
				if e != nil {
					menu.Item(name + " · " + e.Error()).Disabled(true)
					continue
				}
				models := credentials.EnabledModels(cr)
				if len(models) == 0 {
					models = []string{credentials.ModelOf(cr)}
				}
				for _, model := range models {
					if model != "" && menu.Item(name+" · "+model).Radio(choice.Credential == cr.ID && choice.Model == model).Chosen() {
						save(app.OrganizationModel{Credential: cr.ID, Model: model, Effort: s.runEffort(cr.ID, s.App.ModelInfo(cr, model))})
					}
				}
			}
		})
		m.Submenu("思考强度", func(menu *ui.Menu) {
			levels := []string{"", "low", "medium", "high", "xhigh", "max"}
			for _, cr := range s.creds {
				if cr.ID == choice.Credential {
					levels = append([]string{""}, s.App.ModelInfo(cr, choice.Model).Efforts...)
				}
			}
			for _, level := range levels {
				if menu.Item(effortName(level)).Radio(choice.Effort == level).Chosen() {
					next := choice
					next.Effort = level
					save(next)
				}
			}
		})
	})
}

type orgCatalog struct {
	expanded        bool
	filter, problem string
	models          []string
	loading         bool
	retryAt         time.Time
}

func (s *Shell) preloadOrgModels() {
	if s.isRemote() {
		return
	}
	for id := range s.orgModels {
		if w := s.find(id); w == nil || w.OwnerName() != cloisterPluginName {
			delete(s.orgModels, id)
		}
	}
	if !s.cloisterMember.joined() || s.cloisterMember.State != "approved" {
		return
	}
	for _, w := range s.workspaces {
		if w.OwnerName() == cloisterPluginName {
			s.orgCatalogFor(w.ID, false)
		}
	}
}

// Membership and workspace updates can arrive in either order. Keep one
// request per workspace and ignore replies from a previous membership.
func (s *Shell) orgCatalogFor(id string, manual bool) *orgCatalog {
	if s.orgModels == nil {
		s.orgModels = map[string]*orgCatalog{}
	}
	entry := s.orgModels[id]
	if entry == nil {
		entry = &orgCatalog{}
		s.orgModels[id] = entry
	}
	if entry.loading || s.App == nil || (!manual && (entry.models != nil || time.Now().Before(entry.retryAt) || s.cloisterMember.State != "approved")) {
		return entry
	}
	entry.problem = ""
	entry.loading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		ids, err := s.App.OrganizationCatalog(ctx, id)
		s.post(func() { s.finishOrgCatalog(id, entry, ids, err, manual) })
	}()
	return entry
}

func (s *Shell) finishOrgCatalog(id string, entry *orgCatalog, ids []string, err error, manual bool) {
	if s.orgModels[id] != entry {
		return
	}
	entry.loading = false
	if err != nil {
		entry.problem = describe(err)
		entry.retryAt = time.Now().Add(15 * time.Second)
		if manual {
			s.notice = describe(err)
		}
		return
	}
	entry.models = append([]string{}, ids...)
}

func (s *Shell) saveOrganizationModel(id string, next app.OrganizationModel) {
	st := s.settings
	st.OrganizationModels = maps.Clone(st.OrganizationModels)
	if st.OrganizationModels == nil {
		st.OrganizationModels = map[string]app.OrganizationModel{}
	}
	st.OrganizationModels[id] = next
	s.settings = st
	s.saveSettings(st)
}
