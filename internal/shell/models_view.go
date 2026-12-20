package shell

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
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
	{"国际", []string{credentials.ChatGPT, "openai", "anthropic", "google", "xai", "mistral", "groq"}},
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
	if len(s.creds) == 0 {
		// Nothing connected: the services to add are the page.
		add := ui.Column(c).Key("model:add")
		traceSetting("group", "model:add", tx("添加服务"))
		revealSetting(c, pal, add, "model:add")
		add.Children(func() {
			settingsGroup(c, pal, tx("添加服务"), func() { s.addServiceBody(c, pal) })
		})
	} else {
		s.defaultModelSettings(c, pal)
		s.connectedServices(c, pal)
	}
	s.webSearchSettings(c, pal)
	s.modelAdvancedSettings(c, pal)
	s.modelsDialog(c, pal)
}

func (s *Shell) modelAdvancedSettings(c *ui.Context, pal *palette) {
	cp := s.settings.Compaction
	summary := fmt.Sprintf(tx("自动压缩 %d%%"), threshold(cp))
	if cp.Off {
		summary = tx("自动压缩已关闭")
	}
	s.collapsibleGroup(c, pal, "model:advanced", tx("高级设置"), summary, false, func() {
		s.compactionRows(c, pal)
		s.effortStyleRow(c, pal)
	})
}

// effortStyleRow is how the run panel's thinking-effort control looks. It
// is a model's setting, not a font's: it sits with the models, in 高级设置.
func (s *Shell) effortStyleRow(c *ui.Context, pal *palette) {
	ap := s.settings.Appearance
	prefBlock(c, pal, tx("思考强度样式"), tx("思考强度样式"), "", func() {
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
	out := []toolChoice{{label: tx("和对话相同（默认）")}}
	for _, cr := range s.creds {
		if def != nil && app.ToolConflict(*def, cr) {
			continue
		}
		models := credentials.EnabledModels(cr)
		if cr.Provider == credentials.Custom {
			models = []string{credentials.ModelOf(cr)}
		}
		for _, m := range models {
			out = append(out, toolChoice{label: cr.Label + " · " + s.modelTitle(m), tm: app.ToolModel{Credential: cr.ID, Model: m}})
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

// defaultModelSettings are the two models work runs on, picked in one place
// whatever the number of services: what new tasks use, and what plugins'
// background work (the daily bot's tidying and learning) uses.
func (s *Shell) defaultModelSettings(c *ui.Context, pal *palette) {
	settingsGroup(c, pal, tx("默认模型"), func() {
		prefRow(c, pal, tx("新任务用的模型"), "", func() {
			curID, curModel := s.runChoice()
			text := s.credLabel(curID) + " · " + s.modelTitle(curModel)
			menuButton(c, pal, "default-model", text, tx("新任务用的模型"), func(mn *ui.Menu) {
				for _, cr := range s.orderedCreds() {
					s.serviceMenu(mn, cr, credentials.EnabledModels(cr), curID, curModel, s.switchModel)
				}
			})
		})
		s.toolModelRows(c, pal)
	})
}

// serviceMenu lists models of a service in a menu: in a submenu of the
// service's name, or straight in the menu when it is the only service.
func (s *Shell) serviceMenu(mn *ui.Menu, cr credentials.Credential, models []string, curID, curModel string, pick func(id, model string)) {
	if len(models) == 0 {
		return
	}
	infos := make(map[string]catalog.Model, len(models))
	for _, model := range models {
		infos[model] = s.App.ModelInfo(cr, model)
	}
	names := modelNames(infos)
	items := func(m *ui.Menu) {
		for _, model := range models {
			on := cr.ID == curID && model == curModel
			if m.Item(names[model]).Radio(on).Chosen() && !on {
				pick(cr.ID, model)
			}
		}
	}
	if len(s.creds) == 1 {
		items(mn)
		return
	}
	label := cr.Label
	for _, other := range s.creds {
		// Two services of one name are told apart by what they are.
		if other.ID != cr.ID && other.Label == cr.Label {
			label += "（" + s.serviceKind(cr) + "）"
			break
		}
	}
	mn.Submenu(label, items)
}

func (s *Shell) toolModelRows(c *ui.Context, pal *palette) {
	t := c.Theme()
	def := s.defaultCred()
	cur := s.settings.ToolModel
	prefRow(c, pal, tx("后台活用的模型"), "", func() {
		same := tx("和对话相同（默认）")
		text := same
		if cur.Model != "" {
			text = s.modelTitle(cur.Model)
			if label := s.credLabel(cur.Credential); label != "" {
				text = label + " · " + text
			}
		}
		pick := func(id, model string) {
			st := s.settings
			st.ToolModel = app.ToolModel{Credential: id, Model: model}
			s.saveSettings(st)
		}
		menuButton(c, pal, "tool-model", text, tx("后台活用的模型"), func(mn *ui.Menu) {
			if mn.Item(same).Radio(cur.Model == "").Chosen() && cur.Model != "" {
				pick("", "")
			}
			mn.Separator()
			for _, cr := range s.orderedCreds() {
				if def != nil && app.ToolConflict(*def, cr) {
					continue
				}
				models := credentials.EnabledModels(cr)
				if cr.Provider == credentials.Custom {
					models = []string{credentials.ModelOf(cr)}
				}
				s.serviceMenu(mn, cr, models, cur.Credential, cur.Model, pick)
			}
		})
	})
	// A choice the default credential no longer allows (it changed to
	// another credential of the same service) is kept, unused.
	if cur.Credential != "" && def != nil {
		for _, cr := range s.creds {
			if cr.ID == cur.Credential && app.ToolConflict(*def, cr) {
				ui.Text(c, tx("选的工具模型和现在对话用的服务冲突，后台活暂时改用对话的模型。")).FontSize(12).TextColor(t.Danger).Padding(8, 0)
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
		if smallButton(c, btnSecondary, tx("不删")).Key("keep:" + cr.ID).Clicked() {
			s.danger.close()
		}
		if smallButton(c, btnDanger, tx("确认删除")).Key("rm:"+cr.ID).Label(tx("确认删除服务 ")+cr.Label).Clicked() && s.danger.press(key) {
			s.removeCredential(cr.ID)
		}
		return
	}
	iconButton(c, pal, icMore, tx("更多"), false).Key("more:" + cr.ID).PopoverMenuButton(func(m *ui.Menu) {
		if m.Item(tx("删除服务…")).Chosen() {
			s.danger.press(key)
		}
	})
}

// servicesSearchable is how many connected services it takes for the list
// to get a search field.
const servicesSearchable = 6

// connectedServices lists the services connected, a line each; their models
// are in a dialog of their own (modelsDialog). Adding one starts at the list's name, in reach
// however long the list is.
func (s *Shell) connectedServices(c *ui.Context, pal *palette) {
	adding := s.form.open || s.isSectionOpen("model:add", false)
	settingsGroupWith(c, pal, tx("已连接的服务"), func() {
		traceSetting("group", "model:add", tx("添加服务"))
		label := tx("添加服务")
		if adding {
			label = tx("收起")
		}
		b := usableButton(c, btnSecondary, label, !s.form.saving).Key("model:add")
		revealSetting(c, pal, b, "model:add")
		if b.Clicked() && !s.form.saving {
			if adding {
				s.dropForm()
			}
			s.setSectionOpen("model:add", !adding)
		}
	}, func() {
		if adding {
			s.addServiceBody(c, pal)
		}
		if label := s.credLabel(s.prefs.addedCred); label != "" {
			ui.Row(c).Key("added").Padding(8, 0).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icCheck).Size(14, 14).TextColor(pal.done)
				ui.Text(c, tx("已连接「")+label+"」").FontSize(12.5).TextColor(pal.done)
			})
		}
		query := ""
		if len(s.creds) > servicesSearchable {
			ui.Column(c).Key("service-search").Padding(12, 0).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
				ui.SearchField(c, &s.prefs.serviceQuery).Label(tx("搜索服务或模型")).Placeholder(tx("搜索服务或模型"))
			})
			query = strings.ToLower(strings.TrimSpace(s.prefs.serviceQuery))
		}
		found := false
		for _, cr := range s.orderedCreds() {
			models, ok := s.serviceMatch(cr, query)
			// One asked about stays, whatever is searched.
			if !ok && !s.danger.waiting("cred:"+cr.ID) {
				continue
			}
			found = true
			ui.Column(c).Key(cr.ID).Children(func() {
				s.serviceBox(c, pal, cr, models, cr.ID == s.prefs.addedCred)
			})
		}
		if !found {
			ui.Text(c, tx("没有找到「")+strings.TrimSpace(s.prefs.serviceQuery)+tx("」")).FontSize(12.5).TextColor(c.Theme().TextMuted).Padding(16, 0)
		}
	})
}

// serviceKind is what a service is, for telling it from others: its
// provider, and where it is when that is the user's own address.
func (s *Shell) serviceKind(cr credentials.Credential) string {
	p, _ := credentials.ProviderOf(cr.Provider)
	kind := tx(p.Name)
	if cr.BaseURL != "" {
		kind += " · " + hostOf(cr.BaseURL)
	}
	return kind
}

// serviceMatch reports whether cr answers the search q, by its own name or
// by its models'; models are those the search named, nil when it named the
// service or nothing was searched.
func (s *Shell) serviceMatch(cr credentials.Credential, q string) (models []string, ok bool) {
	if q == "" || strings.Contains(strings.ToLower(cr.Label+" "+s.serviceKind(cr)), q) {
		return nil, true
	}
	for _, model := range credentials.EnabledModels(cr) {
		if strings.Contains(strings.ToLower(model+" "+s.modelTitle(model)), q) {
			models = append(models, model)
		}
	}
	return models, len(models) > 0
}

// serviceBox is one connected service: its name, what it is, how many
// models it has and how many are picked, and the way to manage them. found
// are the models a search named, said in place of the counts. lit is the
// service just added, marked with a tag.
func (s *Shell) serviceBox(c *ui.Context, pal *palette, cr credentials.Credential, found []string, lit bool) {
	t := c.Theme()
	curID, _ := s.runChoice()
	ui.Row(c).Key("head").MinHeight(52).Padding(8, 0).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).MinWidth(0).Children(func() {
				ui.Text(c, cr.Label).FontSize(13).FontWeight(600).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				if curID == cr.ID {
					tag(c, pal, tx("默认"))
				}
				if lit {
					markTag(c, pal, t.Accent, tx("刚连接"))
				}
			})
			sub := modelCounts(cr)
			if len(found) > 0 {
				names := make([]string, len(found))
				for i, model := range found {
					names[i] = s.modelTitle(model)
				}
				sub = strings.Join(names, "、")
			}
			if kind := s.serviceKind(cr); kind != cr.Label {
				sub = kind + " · " + sub
			}
			ui.Text(c, sub).FontSize(11.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…")
		})
		if button(c, btnSecondary, tx("管理模型")).Clicked() {
			s.openPick(cr)
		}
		s.credMoreMenu(c, pal, cr)
	})
}

// modelCounts is how many models a service has and how many of them are
// picked; only the picked while it has given no list.
func modelCounts(cr credentials.Credential) string {
	picked := len(credentials.EnabledModels(cr))
	total := cr.ReportedTotal
	if total == 0 {
		total = len(cr.ReportedModels)
	}
	if total == 0 {
		return fmt.Sprintf(tx("已选 %d 个"), picked)
	}
	// A model typed in may not be on the service's list.
	return fmt.Sprintf(tx("共 %d 个模型 · 已选 %d 个"), max(total, picked), picked)
}

// modelsDialog is 管理模型 of the service whose picker is open: its models to
// tick, each with its context cap and efforts, stored together by 保存.
func (s *Shell) modelsDialog(c *ui.Context, pal *palette) {
	var cr credentials.Credential
	var pick *modelPick
	for _, x := range s.creds {
		if m := s.picks[x.ID]; m != nil {
			cr, pick = x, m
			break
		}
	}
	if pick == nil {
		return
	}
	open := true
	title := tx("管理模型")
	ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.28)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		// One height whatever the search leaves: the panel does not jump
		// under the typing.
		floatSurface(c, pal, panel.Key("models:"+cr.ID).Width(600).MaxWidthPercent(92).Height(640).MaxHeightPercent(90)).Clip().Label(title)
		ui.Column(c).Padding(16, 20, 12).Gap(2).Shrink(0).Children(func() {
			heading(c, title, headingCard)
			sub := cr.Label
			if kind := s.serviceKind(cr); kind != cr.Label {
				sub += " · " + kind
			}
			ui.Text(c, sub).FontSize(12).TextColor(c.Theme().TextMuted).SingleLine().Ellipsis("…")
		})
		s.modelPicker(c, pal, cr, pick)
		ui.Row(c).Shrink(0).Padding(12, 20).Gap(8).AlignItems(ui.Center).Justify(ui.End).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
			if usableButton(c, btnSecondary, tx("取消"), !pick.saving).Clicked() {
				open = false
			}
			if usableButton(c, btnPrimary, tx("保存"), len(pick.picked) > 0 && !pick.saving).Clicked() {
				s.savePick(cr, pick)
			}
		})
	})
	if !open && !pick.saving && s.picks[cr.ID] == pick {
		delete(s.picks, cr.ID)
		c.Invalidate()
	}
}

// modelTuningDrawer is a model's context cap and efforts, edited in pick; cr
// is the credential as edited so far.
func (s *Shell) modelTuningDrawer(c *ui.Context, pal *palette, cr credentials.Credential, pick *modelPick, m catalog.Model) {
	t := c.Theme()
	_, customOverride := cr.Efforts[m.ID]
	_, reported := cr.ReportedEfforts[m.ID]
	source := tx("来自模型目录")
	switch {
	case customOverride:
		source = tx("已手动配置")
	case reported:
		source = tx("来自服务商上报")
	}
	ui.Column(c).Padding(8, 12, 12).Margin(0, 0, 8).Radius(radL).Gap(8).Background(pal.code.Alpha(0.55)).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx("上下文上限")).FontSize(12).TextColor(t.TextMuted).Width(78).Shrink(0)
			contextSelect(c, cr, pick, m)
		})
		ui.Row(c).Gap(8).AlignItems(ui.Start).Children(func() {
			ui.Text(c, tx("思考强度")).FontSize(12).TextColor(t.TextMuted).Width(78).Shrink(0).Padding(4, 0, 0)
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
							if pick.efforts == nil {
								pick.efforts = map[string][]string{}
							}
							pick.efforts[m.ID] = next
						}
					}
				})
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, source).FontSize(11.5).TextColor(pal.subtle)
					if customOverride {
						if smallButton(c, btnGhost, tx("恢复自动")).Key("reset-eff:" + m.ID).Clicked() {
							delete(pick.efforts, m.ID)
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
		return tx("自动（") + tokens(m.Context) + "）"
	case n > m.Max:
		return tokens(n) + tx("（大于窗口）")
	case n == m.Max:
		return tokens(n) + tx("（最大）")
	}
	return tokens(n)
}

// contextSelect sets how much context a conversation of m gets before it
// is compacted (app.ContextSizes).
func contextSelect(c *ui.Context, cr credentials.Credential, pick *modelPick, m catalog.Model) {
	sizes, cur := app.ContextSizes(cr, m)
	var options []string
	for _, n := range sizes {
		options = append(options, sizeName(m, n))
	}
	name := sizeName(m, cur)
	if ui.Select(c, &name, options).Label(tx("上下文上限")).Width(132).Shrink(0).Changed() {
		for _, n := range sizes {
			if sizeName(m, n) == name {
				if pick.context == nil {
					pick.context = map[string]int{}
				}
				pick.context[m.ID] = n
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

// addServiceBody lists the services to connect, or the form of the one
// picked.
func (s *Shell) addServiceBody(c *ui.Context, pal *palette) {
	t := c.Theme()
	f := &s.form
	// The service comes first, then its fields. With one picked, the
	// service chips fold into that one line, so the fields and the
	// form's buttons stay in view under it.
	if p, ok := providerNamed(f.provider); f.open && ok {
		ui.Column(c).Key("form:" + p.ID).Children(func() {
			ui.Row(c).Padding(12, 0, 4).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx("连接 ")+tx(p.Name)).FontSize(13).FontWeight(600).TextColor(t.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				if smallUsableButton(c, btnSecondary, tx("换服务商"), !f.saving).Clicked() && !f.saving {
					s.dropForm()
				}
			})
			s.credentialForm(c, pal, p)
		})
		return
	}
	ui.Column(c).Padding(12, 0, 16).Gap(8).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		for _, g := range providerGroups {
			ui.Row(c).Key(g.title).Gap(8).AlignItems(ui.Start).Children(func() {
				ui.Text(c, tx(g.title)).FontSize(11.5).TextColor(pal.subtle).Width(72).Shrink(0).Padding(4, 0, 0)
				ui.Row(c).Gap(4).Wrap().Grow(1).MinWidth(0).Children(func() {
					for _, id := range g.ids {
						if id == credentials.ChatGPT && s.isRemote() {
							continue
						}
						p, ok := credentials.ProviderOf(id)
						if !ok {
							continue
						}
						if serviceChip(c, pal, tx(p.Name), false) {
							s.dropForm()
							s.formGen++
							s.form = credForm{provider: p.Name, open: true, protocol: credentials.Protocols[0].Name, gen: s.formGen}
						}
					}
				})
			})
		}
	})
}

// serviceChip is one service to connect.
func serviceChip(c *ui.Context, pal *palette, name string, on bool) bool {
	t := c.Theme()
	chip := chipButton(c, pal, "svc:"+name, name, on)
	// One width for the chips that fit in it: services in ragged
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
	prefRowKey(c, pal, "model:add:name", tx("名称"), "", func() {
		name := tx(p.Name) + tx(" 个人")
		if custom {
			name = tx("公司网关")
		}
		textField(c, pal, &f.label, btnM, usable).Placeholder(tx("例如：") + name).Width(prefFieldW).Shrink(1).MinWidth(0)
	})
	if p.ID == credentials.ChatGPT {
		s.chatGPTForm(c, pal)
		return
	}
	if custom {
		prefRowKey(c, pal, "model:add:url", tx("接口地址"), "", func() {
			textField(c, pal, &f.baseURL, btnM, usable).Placeholder("https://api.example.com/v1").Width(prefFieldW).Shrink(1).MinWidth(0)
		})
		prefRowKey(c, pal, "model:add:protocol", tx("协议"), "", func() { languageSelect(c, &f.protocol, protocolNames(), f.saving) })
	}
	keyPlaceholder := tx("粘贴 ") + tx(p.Name) + tx(" 的 API 密钥")
	if custom {
		keyPlaceholder = tx("本地网关可留空")
	}
	prefRowKey(c, pal, "model:add:key", tx("API 密钥"), "", func() {
		in := textField(c, pal, &f.key, btnM, usable).Password().Width(prefFieldW).Shrink(1).MinWidth(0)
		if keyPlaceholder != "" {
			in.Placeholder(keyPlaceholder)
		}
		if zcode {
			chip := chipButton(c, pal, "zcode-login", tx("ZCode 登录"), false).Shrink(0)
			chip.Children(func() {
				ui.Text(c, tx("ZCode 登录")).FontSize(12).TextColor(t.Text).SingleLine()
			})
			if usable {
				chip.PopoverMenuButton(func(mn *ui.Menu) {
					for _, l := range credentials.ZCodeLogins {
						if mn.Item(tx(l.Name) + "（" + l.Host + "）").Radio(false).Chosen() {
							s.startZCode(l)
						}
					}
				})
			}
		}
	})
	if custom {
		prefRowKey(c, pal, "model:add:model", tx("模型"), "", func() {
			textField(c, pal, &f.model, btnM, usable).Placeholder(tx("例如：qwen3-coder")).Width(prefFieldW).Shrink(1).MinWidth(0)
		})
	} else if p.BaseEnv != "" {
		prefRowKey(c, pal, "model:add:url", tx("接口地址"), "", func() {
			textField(c, pal, &f.baseURL, btnM, usable).Placeholder(tx("可选，默认地址")).Width(prefFieldW).Shrink(1).MinWidth(0)
		})
	}
	missing := f.missing(custom)
	ui.Row(c).Padding(12, 0).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		switch {
		case f.zcode != nil && f.zcode.err != "":
			ui.Text(c, tx("ZCode 登录失败：")+f.zcode.err).FontSize(12.5).TextColor(t.Danger).Grow(1).MinWidth(0).Selectable()
		case f.zcode != nil && f.zcode.flow != nil:
			ui.Text(c, tx("已在浏览器打开 ZCode 的登录页，完成授权后这里自动保存。")).FontSize(12).TextColor(pal.subtle).Grow(1).MinWidth(0).Selectable()
		case f.zcode != nil:
			ui.Text(c, tx("正在打开 ZCode 的登录页，完成授权后这里自动保存。")).FontSize(12).TextColor(pal.subtle).Grow(1).MinWidth(0).Selectable()
		case f.err != "":
			ui.Text(c, f.err).FontSize(12.5).TextColor(t.Danger).Grow(1).MinWidth(0)
		case len(missing) > 0 && f.touched():
			// Only once something is typed: a fresh form is not wrong yet.
			ui.Text(c, tx("还要填：")+strings.Join(missing, "、")).FontSize(12).TextColor(pal.subtle).Grow(1).MinWidth(0)
		default:
			ui.Spacer(c)
		}
		if f.saving || (f.zcode != nil && f.zcode.err == "") {
			ui.Spinner(c)
		}
		if button(c, btnSecondary, tx("取消")).Clicked() && !f.saving {
			s.dropForm()
		}
		if usableButton(c, btnPrimary, tx("保存"), len(missing) == 0 && !f.saving).Clicked() && !f.saving {
			f.saving = true
			s.saveCredential(nil)
		}
	})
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
	if auth.Session == nil {
		s.form.key = auth.Key
	}
	s.form.zcode = nil
	cancel()
	f := &s.form
	f.saving = true
	if auth.Session != nil {
		s.saveZCodeCredential(auth)
	} else {
		s.saveCredential(nil)
	}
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

// dropForm closes the credential form and cancels any browser sign-in.
func (s *Shell) dropForm() {
	if s.form.chatGPT != nil {
		s.form.chatGPT.cancel()
	}
	s.cancelZCode()
	s.form = credForm{}
}

// missing names the form's empty required fields, in the order shown. A
// custom endpoint's key is optional: a local gateway may check none.
// touched reports whether anything has been typed into the form.
func (f *credForm) touched() bool {
	return strings.TrimSpace(f.label+f.baseURL+f.key+f.model) != ""
}

func (f *credForm) missing(custom bool) []string {
	var out []string
	need := func(v, name string) {
		if strings.TrimSpace(v) == "" {
			out = append(out, name)
		}
	}
	need(f.label, tx("名称"))
	if custom {
		need(f.baseURL, tx("接口地址"))
		need(f.model, tx("模型"))
	} else {
		need(f.key, tx("API 密钥"))
	}
	return out
}

// modelPicker lists a credential's models to tick: the service's list
// when it gives one, and any model name typed in. The list scrolls under
// its search.
func (s *Shell) modelPicker(c *ui.Context, pal *palette, cr credentials.Credential, m *modelPick) {
	t := c.Theme()
	ui.Column(c).Padding(0, 20, 12).Gap(8).Shrink(0).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).MinHeight(28).Gap(8).AlignItems(ui.Center).Children(func() {
			status, col := fmt.Sprintf(tx("已选 %d 个"), len(m.picked)), t.TextMuted
			switch {
			case m.fetching:
				status = tx("正在获取模型列表…")
			case m.saveErr != "":
				status, col = tx("保存失败：")+m.saveErr, t.Danger
			case cr.Provider == credentials.ChatGPT && m.err != "":
				source := tx("内置列表")
				if len(cr.ReportedModels) > 0 {
					source = tx("上次获取的列表")
				}
				status, col = m.err+tx("，当前显示")+source, t.Danger
			case m.err != "":
				if modelsUnsupported(m.err) {
					status = tx("这个服务不支持列出模型，直接输入模型名添加。")
				} else {
					status, col = tx("获取失败：")+m.err, t.Danger
				}
			case cr.Provider == credentials.ChatGPT:
				status = fmt.Sprintf(tx("账号可见 %d 个 · 已选 %d 个"), len(m.remote), len(m.picked))
				if s.isRemote() {
					status = tx("请在运行 Alcove 的电脑上刷新 ChatGPT 模型")
				}
			case m.remote != nil:
				status = fmt.Sprintf(tx("%d 个可用 · 已选 %d 个"), len(m.remote), len(m.picked))
			}
			ui.Text(c, status).FontSize(12).TextColor(col).Grow(1).MinWidth(0).Selectable()
			if (cr.Provider == credentials.ChatGPT || credentials.CanList(cr)) && !m.fetching && !m.saving && !s.isRemote() && smallButton(c, btnGhost, tx("刷新列表")).Clicked() {
				s.fetchModels(cr)
			}
			if m.fetching || m.saving {
				ui.Spinner(c)
			}
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			in := textField(c, pal, &m.filter, btnM, !m.saving).Grow(1).MinWidth(0).Placeholder(tx("搜索模型，或填写完整模型名"))
			name := strings.TrimSpace(m.filter)
			add := usableButton(c, btnSecondary, tx("添加模型"), name != "" && !m.has(name)).Clicked()
			if (in.Submitted() || add) && name != "" {
				if !m.has(name) {
					m.toggle(name)
				}
				if !slices.Contains(m.first, name) && !slices.Contains(m.remote, name) {
					m.first = append([]string{name}, m.first...)
				}
				m.filter = ""
			}
		})
	})
	typed := strings.TrimSpace(m.filter)
	// The ones in use first, then the service's, in places a tick does not
	// change.
	var shown []string
	listed := map[string]bool{}
	for _, list := range [][]string{m.first, m.picked, m.remote} {
		for _, id := range list {
			if listed[id] {
				continue
			}
			listed[id] = true
			if typed == "" || strings.Contains(strings.ToLower(id+" "+s.modelTitle(id)), strings.ToLower(typed)) {
				shown = append(shown, id)
			}
		}
	}
	const most = 120
	more := 0
	if len(shown) > most {
		more, shown = len(shown)-most, shown[:most]
	}
	// The credential as it would be saved, for what the rows say.
	cr.Context, cr.Efforts = m.context, m.efforts
	curID, curModel := s.runChoice()
	ui.Scroll(c).Key("models").Grow(1).Basis(0).MinHeight(0).Children(func() {
		ui.Column(c).Padding(0, 20, 12).Children(func() {
			for _, id := range shown {
				s.modelPickRow(c, pal, cr, m, id, curID == cr.ID && curModel == id)
			}
			if len(shown) == 0 && typed != "" {
				ui.Text(c, tx("没有匹配项，可添加完整模型名后保存。")).FontSize(12).TextColor(t.TextMuted).Padding(16, 0)
			}
			if more > 0 {
				ui.Text(c, fmt.Sprintf(tx("还有 %d 个，输入关键词筛选。"), more)).FontSize(11.5).TextColor(pal.subtle).Padding(12, 0)
			}
		})
	})
}

// modelPickRow is one model of the picker: a click ticks it, and a ticked
// one has its context cap and efforts behind a gear. current is the model
// new tasks use.
func (s *Shell) modelPickRow(c *ui.Context, pal *palette, cr credentials.Credential, pick *modelPick, id string, current bool) {
	t := c.Theme()
	on := pick.has(id)
	m := s.App.ModelInfo(cr, id)
	cfgKey := "mcfg:" + cr.ID + "/" + id
	cfgOpen := on && s.isSectionOpen(cfgKey, false)
	ui.Column(c).Key("m:"+id).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		row := ui.Row(c).Key("pick").MinHeight(48).Padding(8, 0).Gap(12).AlignItems(ui.Center).Focusable().Label(id).Checked(on).Transition(fade)
		if !pick.saving {
			row.Cursor(ui.CursorPointer)
		}
		cfgClicked := false
		row.Children(func() {
			box := ui.Row(c).Size(16, 16).Radius(radS).AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
			if on {
				f := accentFill(t)
				box.Background(f.bg).Children(func() { ui.Icon(c, icCheck).Size(12, 12).TextColor(f.fg) })
			} else {
				box.Border(1, t.Border)
			}
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(2).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).MinWidth(0).Children(func() {
					name := ui.Text(c, id).FontSize(13).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
					if row.Hovered() || row.FocusVisible() {
						name.TextColor(pal.link)
					}
					if current {
						tag(c, pal, tx("默认"))
					}
				})
				size := m.Context
				if n := cr.Context[id]; n > 0 {
					size = n
				}
				meta := tx("上下文 ") + tokens(size)
				if len(m.Efforts) > 0 {
					var names []string
					for _, e := range m.Efforts {
						names = append(names, effortName(e))
					}
					meta += tx(" · 思考：") + strings.Join(names, "/")
				}
				ui.Text(c, meta).FontSize(11.5).TextColor(pal.subtle).SingleLine().Ellipsis("…")
			})
			if on && iconButton(c, pal, icGear, tx("调整上下文与思考强度"), cfgOpen).Key("cfg:"+id).Clicked() {
				cfgClicked = true
				s.setSectionOpen(cfgKey, !cfgOpen)
			}
		})
		if row.Clicked() && !cfgClicked && !pick.saving {
			pick.toggle(id)
		}
		if cfgOpen && !pick.saving {
			s.modelTuningDrawer(c, pal, cr, pick, m)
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
	settingsGroup(c, pal, tx("上下文与压缩"), func() {
		s.compactionRows(c, pal)
	})
}

func (s *Shell) compactionRows(c *ui.Context, pal *palette) {
	cp := s.settings.Compaction
	prefRow(c, pal, tx("自动压缩"), "", func() {
		on := !cp.Off
		if toggle(c, &on).Label(tx("自动压缩")).Changed() {
			st := s.settings
			st.Compaction.Off = !on
			s.saveSettings(st)
		}
	})
	s.idlePreferenceRow(c, pal)
	prefRow(c, pal, tx("压缩时机"), "", func() {
		cur := cp.Threshold
		if cur <= 0 || cur >= 100 {
			cur = app.DefaultThreshold
		}
		var options []string
		pick := ""
		for _, n := range thresholds {
			o := fmt.Sprintf("%d%%", n)
			if n == app.DefaultThreshold {
				o += tx("（默认）")
			}
			if n == cur {
				pick = o
			}
			options = append(options, o)
		}
		if ui.Select(c, &pick, options).Label(tx("压缩时机")).Width(140).Disabled(cp.Off).Changed() {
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

// modelTitle is how the window names a model: the catalog's friendly name
// (friendlyModel), or the id itself for one no provider file names.
func (s *Shell) modelTitle(model string) string {
	if s.App != nil {
		if n := s.App.Catalog.NameOf(model); n != "" {
			return friendlyModel(n)
		}
	}
	return model
}

// modelRelease is a model's name with its release kept, for where two would
// read alike without it (the model that answered beside the one asked for).
func (s *Shell) modelRelease(model string) string {
	if s.App != nil {
		if n := s.App.Catalog.NameOf(model); n != "" {
			return serviceless(n)
		}
	}
	return model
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
	// The ring opens what the context holds. It stands in the foot once it
	// matters, past half of the model's context: before that it would only
	// come in mid-run and push the model aside. The model's panel says it
	// at any time.
	meter := func(limit int) {
		if used <= 0 || limit > 0 && float64(used) < float64(limit)*ctxShownFrom {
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
	if s.nativeModel(v, tk) {
		if tk != nil && tk.meta.GitAction != "" && tk.meta.GitModel != "" && tk.meta.GitCredential == "" {
			ui.Text(c, tk.meta.GitModel).FontSize(12).TextColor(pal.subtle).SingleLine().MinWidth(0).Ellipsis("…").Tooltip(tx("Git 动作指定的本机模型"))
			meter(0)
			return
		}
		ui.Text(c, tx("跟随本机配置")).FontSize(12).TextColor(pal.subtle).SingleLine().MinWidth(0).Ellipsis("…").Tooltip(tx("使用本机 CLI 的账号和模型。要使用 Alcove 中选择的模型，请选择托管模式。"))
		meter(0)
		return
	}
	if v.ws.OwnerName() == cloisterPluginName && !s.isRemote() {
		s.orgModelChip(c, pal, v, tk, fit)
		meter(0)
		return
	}
	if picked, effort, ok := s.pickedModel(tk); ok && def != nil {
		s.pickedModelLabel(c, pal, picked, effort)
		meter(picked.Context)
		return
	}
	if def == nil {
		// An org's workspace runs with what the org gives it: no model to
		// pick here, but the ring still says how full the context is.
		meter(0)
		return
	}
	if tk != nil && tk.meta.GitCredential != "" && !s.isRemote() {
		meter(s.gitActionModel(c, pal, tk, fit))
		return
	}
	m, limit := s.runModel(*def)
	chip := s.runChip(c, pal, *def, m, fit)
	if chip.Clicked() {
		s.runMenu = !s.runMenu
	}
	running := tk != nil && tk.session.Running()
	ui.PopoverBase(c, chip, &s.runMenu, func(panel ui.Element) {
		p := panel.AttachTo(chip, ui.AnchorBottomRight, ui.AnchorTopRight).Margin(4, 0, 0, 0).Width(312).Padding(4)
		if tk == nil {
			// The new task's box stands under the page's question: the
			// panel drops under its chip, its list of models giving way to
			// fit above the window's foot, rather than turning up over the
			// question and cutting it through.
			_, h := c.Size()
			r := chip.LayoutBounds()
			p.MaxHeight(max(modelPanelMin, h-r.Y-r.H-4-gutter))
		}
		floatSurface(c, pal, p)
		s.modelPanel(c, pal, modelMenu{
			cur: *def, model: m, used: used, limit: limit, showCtx: true, running: running,
			pick:  func(id, model string) { s.switchModel(id, model) },
			setup: func() { s.runMenu = false; s.page, s.prefs.tab = PageSettings, tabModel },
		})
	})
	meter(limit)
}

// ctxShownFrom is the share of the model's context past which the composer's
// foot shows the ring.
const ctxShownFrom = 0.5

// executorChip is who runs this message. A task not started yet picks among
// the readies (the user's picker in every workspace, org ones included, ADR
// 0008 决定 8); a task that started says who runs it, in small words, and
// offers only a hand-over to another agent.
func (s *Shell) executorChip(c *ui.Context, pal *palette, v *wsView, tk *taskView, fit composerFit) {
	t := c.Theme()
	if tk != nil {
		// The same chip in every state of the task, with the words a new
		// task's has (交给 …): one whose hand-over is blocked now is the
		// same chip, dimmed, with no menu to open.
		kind := tk.meta.RuntimeKind()
		who := tx("交给 ") + s.runtimeTitle(kind)
		blocked := s.switchBlocked(tk)
		// A hand-over blocked now is the same chip at the same weight: the
		// words do not grey out mid-run; only the ⌄ goes, and the tooltip
		// says why there is no menu. A launch or a stop under way blocks it
		// for a moment only: the chip keeps its ⌄ through it, so the foot
		// does not change from the send to the run.
		passing := tk.starting || tk.stopping
		chip := composerChip(c, pal, "rt-locked", tx("运行时"), false).Shrink(0)
		chip.Children(func() {
			s.executorMark(c, kind, 16)
			if fit.executor {
				ui.Text(c, who).FontSize(12).FontWeight(600).TextColor(t.Text).SingleLine().Ellipsis("…").MaxWidth(fit.wide(180))
			}
			if fit.chevron && (blocked == "" || passing) {
				ui.Icon(c, icChevron).Size(11, 11).TextColor(pal.subtle).Shrink(0)
			}
		})
		if blocked != "" {
			tip := tx("任务开始后固定交给它")
			if blocked != "-" {
				tip = blocked
			}
			chip.Background(ui.Color{}).Cursor(ui.CursorDefault).Tooltip(tip)
			return
		}
		chip.Tooltip(tx("任务开始后固定交给它；点这里可以切换给别的 Agent 接着做"))
		chip.PopoverMenuButton(func(mn *ui.Menu) { s.switchMenu(mn, v, tk) })
		return
	}
	defKind := s.settings.ProjectRuntime(v.ws.ID)
	curKind := v.draftRuntime
	if curKind == "" {
		curKind = defKind
	}
	if !strings.HasPrefix(curKind, draftTerminal) {
		curKind = alrt.NormalizeKind(curKind)
	}
	name := s.runtimeTitle(curKind)
	if !s.isRuntimeReady(curKind) && !strings.HasPrefix(curKind, draftTerminal) {
		name = s.runtimeGoneTitle(curKind)
	}
	// 交给 is who takes the task: Index, who runs it here on a runtime of
	// the user's choosing, or one of the bots, whose card it becomes. Both
	// are in the one menu; a bot's task runs as the bot sets it.
	ct, toBot := s.draftBot(v)
	who := tx("交给 ") + name
	if toBot {
		who = tx("交给 ") + ct.Name
	}
	tip := tx("交给谁做这个任务；任务开始后固定")
	if toBot {
		tip = tx("交给「") + ct.Name + tx("」：它按自己的设定跑，任务开始后固定")
	}
	chip := composerChip(c, pal, "rt-pick", tx("运行时"), false).Tooltip(tip).Shrink(0)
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
// Index would run on. Selecting a runtime also leaves bot assignment.
func (s *Shell) assigneeMenu(mn *ui.Menu, v *wsView, curKind, defKind, curName string, toBot bool) {
	if mn.Item(tx("交给「") + s.agentName() + "」").Radio(!toBot && curKind == alrt.KindIndex).Chosen() {
		v.draftBot, v.draftRuntime = "", alrt.KindIndex
		if defKind == alrt.KindIndex {
			v.draftRuntime = ""
		}
	}
	var sessions []agents.Agent
	device := s.remote.activeID
	if !s.isRemote() && s.App != nil && s.App.Identity != nil {
		device = s.App.Identity.ID
	}
	if s.canControlDesktop() {
		sessions = s.sessionAgents()
	}
	for _, ct := range s.otherContacts() {
		// Only the automatically registered contact for this same CLI on
		// this device duplicates a terminal choice. Names are not unique.
		if ct.Source == bots.SourceLocalAgent && ct.Home == device &&
			slices.ContainsFunc(sessions, func(a agents.Agent) bool { return a.ID == ct.ID }) {
			continue
		}
		key := ct.Home + "/" + ct.ID
		if mn.Item(tx("交给「") + ct.Name + "」").Radio(toBot && v.draftBot == key).Chosen() {
			v.draftBot = key
		}
	}
	mn.Separator()
	if toBot {
		curKind = "" // choosing any runtime returns the task to the workspace
	}
	s.runtimePickMenu(mn, v, curKind, defKind, curName, sessions)
}

// runtimePickMenu lists who can run a new task: the readies, the user's own
// agents (ADR 0014「入口」), and the way to the settings.
func (s *Shell) runtimePickMenu(mn *ui.Menu, v *wsView, curKind, defKind, curName string, sessions []agents.Agent) {
	if curKind != "" && !s.isRuntimeReady(curKind) && !strings.HasPrefix(curKind, draftTerminal) {
		mn.Item(curName).Radio(true).Disabled(true)
	}
	// An organization workspace refuses what the launch would refuse,
	// with the reason on the item rather than after the first prompt.
	org := v.ws.OwnerName() == cloisterPluginName
	orgReadOnly := org && s.orgReadOnlyFor(v.ws.ID)
	for _, rt := range s.readyRuntimes() {
		itemLabel := s.runtimeTitle(rt.Kind)
		if rt.Kind == defKind {
			itemLabel += tx("（默认）")
		}
		why := ""
		switch {
		case org && (rt.Mode == "native" || strings.HasSuffix(rt.Kind, "-native")):
			why = tx("组织工作区的模型调用要经过组织网关，本机模式不支持")
		case orgReadOnly && !rt.ReadOnly:
			why = tx("组织工作区现在只读（写入权在别处），这个执行者做不到只读")
		}
		if why != "" {
			mn.Item(itemLabel + " · " + why).Radio(rt.Kind == curKind).Disabled(true)
			continue
		}
		if mn.Item(itemLabel).Radio(rt.Kind == curKind).Chosen() {
			v.draftBot = ""
			if rt.Kind == defKind {
				v.draftRuntime = ""
			} else {
				v.draftRuntime = rt.Kind
			}
		}
	}
	// The user's own agents, in a terminal session (ADR 0014「入口」), on
	// this device or its resident host (sessionAgents).
	if len(sessions) > 0 {
		mn.Separator()
		for _, a := range sessions {
			k := draftTerminal + a.ID
			if mn.Item(s.runtimeTitle(k)).Radio(curKind == k).Chosen() {
				v.draftBot, v.draftRuntime = "", k
			}
		}
	}
	mn.Separator()
	if mn.Item(tx("运行时设置…")).Chosen() {
		s.page, s.prefs.tab = PageSettings, tabAgents
		s.setSectionOpen("agents:runtimes", true)
	}
	if !s.isRemote() && mn.Item(tx("管理 Agent…")).Chosen() {
		s.page, s.prefs.tab = PageSettings, tabAgents
	}
}

// executorMark is the small picture of whoever runs a message: the agent's
// one picture (agentFace), or Index's stone. Index runs on more than one
// runtime (the built-in one, and the older 助手 kind her plugin carried), and
// she is one person everywhere: those draw her face, never the runtime's own
// mark.
func (s *Shell) executorMark(c *ui.Context, kind string, size float32) {
	if id, ok := strings.CutPrefix(kind, draftTerminal); ok {
		s.agentFace(c, id, size)
		return
	}
	switch {
	case kind == "dsh", alrt.NormalizeKind(kind) == alrt.KindIndex:
		s.indexPicture(c, size)
	default:
		s.agentFace(c, kind, size)
	}
}

// worktreeReason is why the workspace cannot grow task worktrees, "" when
// it can; probed once per view.
func (s *Shell) worktreeReason(v *wsView) string {
	if s.isRemote() {
		return tx("在目标设备的工作区中运行")
	}
	if !v.wtChecked {
		v.wtChecked = true
		v.wtReason = ""
		if v.ws.OwnerName() == cloisterPluginName {
			v.wtReason = tx("组织工作区的文件由组织同步管理")
		} else if v.ws.OwnerName() != workspace.Personal {
			v.wtReason = tx("挂载的工作区不能用独立副本")
		} else if root, err := worktree.Available(v.ws.Dir); err != nil {
			v.wtReason = err.Error()
		} else {
			s.loadProjectOptions(v, root)
		}
	}
	return v.wtReason
}

// newTaskWorktree reports whether a new task in v gets its own worktree:
// eligible personal repositories default to isolation unless disabled.
func (s *Shell) newTaskWorktree(v *wsView) bool {
	return s.worktreeReason(v) == "" && (v.wtOptions.auto || v.wtOptions.draft.Once)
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

// modelTitle is how the window names m, wherever it names a model to the
// user: its friendly name (friendlyModel).
func modelTitle(m catalog.Model) string { return friendlyModel(m.Title()) }

// friendlyModel is a catalog's name for a model as the window says it:
// without the service some catalogs put in front of it (「DeepSeek: DeepSeek
// V4 Flash」), which the chip's menu already groups by, and without the
// release stamp after it (DeepSeek V4 Flash 0423 is DeepSeek V4 Flash): when
// the service released it is its bookkeeping, not the model's name.
func friendlyModel(name string) string {
	name = serviceless(name)
	if at := releaseStamp.FindStringIndex(name); at != nil && at[0] > 0 {
		return name[:at[0]]
	}
	return name
}

// serviceless is a catalog's name for a model without the service in front.
func serviceless(name string) string {
	if i := strings.Index(name, ": "); i > 0 && i+2 < len(name) {
		return name[i+2:]
	}
	return name
}

// releaseStamp is a release date at the end of a model's name: 0423,
// 20250514, 2024-08-06 or 05-20, in brackets or not.
var releaseStamp = regexp.MustCompile(`\s+\(?(\d{4}|\d{6}|\d{8}|\d{4}-\d{2}-\d{2}|\d{2}-\d{2})\)?$`)

// modelNames names a service's models in a list as modelTitle does, but
// keeps the release of the ones that would read alike without it (V4 Flash
// 0423 beside V4 Flash 0731).
func modelNames(infos map[string]catalog.Model) map[string]string {
	seen := map[string]int{}
	for _, m := range infos {
		seen[modelTitle(m)]++
	}
	out := make(map[string]string, len(infos))
	for id, m := range infos {
		out[id] = modelTitle(m)
		if seen[out[id]] > 1 {
			out[id] = serviceless(m.Title())
		}
	}
	return out
}

// effortStops are the positions of the effort slider: the service's
// default first, then the efforts m takes, least thinking first.
func effortStops(m catalog.Model) []string {
	return append([]string{""}, m.Efforts...)
}

// effortName is how the composer says effort; "" is the service's default.
func effortName(effort string) string {
	if effort == "" {
		return tx("默认")
	}
	return tx(effortNames[effort])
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
// thinks, its effort in words (思考 高). A click opens the run
// panel. The name ellipsizes to fit.modelName, and under 380 the chip is its
// mark alone.
func (s *Shell) runChip(c *ui.Context, pal *palette, cr credentials.Credential, m catalog.Model, fit composerFit) ui.Element {
	chip := composerChip(c, pal, "run", tx("模型与思考强度"), s.runMenu).Tooltip(tx("用什么跑：") + modelTitle(m) + " · " + effortName(s.runEffort(cr.ID, m)))
	chip.Shrink(1)
	chip.Children(func() {
		s.modelChipBody(c, pal, cr, m, fit, false)
	})
	return chip
}

// modelChipBody draws the inside of a composer's model chip, shared by tasks
// and bots alike: the model's name (or mark when narrow), the thinking effort
// in words when the model supports effort and the chip has room, and the chevron (or spinner while
// saving). One rule on every page: the chip names the model and nothing
// else; how it was chosen (跟随默认, 自动选) is the tooltip's and the menu's.
func (s *Shell) modelChipBody(c *ui.Context, pal *palette, cr credentials.Credential, m catalog.Model, fit composerFit, busy bool) {
	t := c.Theme()
	// Under 380 the chip is one button of its parts: the mark and the
	// chevron; the effort is the tooltip's.
	mark := fit.modelName <= 0
	if mark {
		ui.Icon(c, icModel).Size(15, 15).TextColor(t.TextMuted).Shrink(0)
	} else {
		// The model's friendly name, as the settings page lists it; the id
		// it was chosen by only when the catalog names it none.
		name := ""
		if m.Name != "" {
			name = modelTitle(m)
		}
		if name == "" {
			name = credentials.ModelOf(cr)
		}
		if name == "" {
			name = m.ID
		}
		ui.Text(c, name).FontSize(12.5).FontWeight(500).SingleLine().Ellipsis("…").MinWidth(0).MaxWidth(fit.modelName)
	}
	if len(m.Efforts) > 0 && fit.effort {
		stops := effortStops(m)
		cur := indexOf(stops, s.runEffort(cr.ID, m))
		ui.Text(c, "·").FontSize(12).TextColor(pal.subtle).Shrink(0)
		ui.Text(c, tx("思考 ")+effortName(stops[cur])).FontSize(12).TextColor(t.TextMuted).SingleLine().Shrink(0)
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

// modelPanelMin is the least height the model panel is held to: its list
// keeps a couple of rows beside the effort and the context.
const modelPanelMin float32 = 260

// modelPanel draws m: the choices, then the effort, then the way to settings.
func (s *Shell) modelPanel(c *ui.Context, pal *palette, m modelMenu) {
	t := c.Theme()
	heading := func(text string) { panelHeading(c, pal, text) }
	rule := func() { ui.Box(c).Height(1).Background(pal.hairline).Margin(4, 4) }
	// names are the models of the service being listed, as modelNames says
	// them.
	var names map[string]string
	row := func(id, model string, on bool) bool {
		as := credentials.Credential{}
		for _, cr := range s.creds {
			if cr.ID == id {
				as = cr
			}
		}
		as.Model = model
		mi, size := s.runModel(as)
		name := modelTitle(mi)
		if n := names[model]; n != "" {
			name = n
		}
		return listRow(c, pal, "m:"+id+"/"+model, name, false, func() {
			ui.Box(c).Size(14, 14).Shrink(0).Children(func() {
				if on {
					ui.Icon(c, icCheck).Size(14, 14).TextColor(t.Accent)
				}
			})
			ui.Text(c, name).FontSize(13).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			ui.Text(c, tx("上下文 ")+tokens(size)).FontSize(11).TextColor(pal.subtle).Shrink(0)
		})
	}

	heading(tx("模型"))
	if m.bot {
		if listRow(c, pal, "follow-default", tx("跟随默认"), false, func() {
			ui.Box(c).Size(14, 14).Shrink(0).Children(func() {
				if m.follow {
					ui.Icon(c, icCheck).Size(14, 14).TextColor(t.Accent)
				}
			})
			ui.Text(c, tx("跟随默认")).FontSize(13).Grow(1).MinWidth(0)
			ui.Text(c, s.modelTitle(m.defModel)).FontSize(11.5).TextColor(pal.subtle).Shrink(0).SingleLine().Ellipsis("…")
		}) && !m.follow && m.follow_ != nil {
			m.follow_()
		}
	}
	if m.running {
		ui.Text(c, tx("这一轮还在跑：换了模型从下一轮起生效。")).FontSize(11.5).TextColor(t.TextMuted).Padding(0, 8, 4)
	}
	// A service's name over its models, one service: no name, it says nothing.
	// In a panel held to a height (under the new task's box) the list is
	// what gives way.
	ui.Column(c).Gap(1).MaxHeight(240).MinHeight(0).Children(func() {
		ui.Scroll(c).Children(func() {
			for _, cr := range s.creds {
				models := credentials.EnabledModels(cr)
				if len(models) == 0 {
					continue
				}
				infos := make(map[string]catalog.Model, len(models))
				for _, model := range models {
					as := cr
					as.Model = model
					infos[model], _ = s.runModel(as)
				}
				names = modelNames(infos)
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
	// The effort only for a model that takes one, and the context as one
	// row: the panel is the list of models first, short enough to open
	// below the chip, away from the page's heading.
	if len(m.model.Efforts) > 0 {
		rule()
		stops := effortStops(m.model)
		cur := indexOf(stops, s.runEffort(m.cur.ID, m.model))
		ui.Column(c).Padding(2, 8, 4).Gap(4).Children(func() {
			s.effortSlider(c, pal, stops, cur, func(effort string) {
				s.setEffortFor(m.cur.ID, m.model.ID, effort)
			})
		})
	}

	if m.showCtx {
		rule()
		ui.Row(c).Padding(2, 8).Gap(4).AlignItems(ui.Center).Children(func() {
			cp := s.settings.Compaction
			note := fmt.Sprintf(tx("用到 %d%% 时自动压缩，较早的内容会被总结。"), threshold(cp))
			if cp.Off {
				note = tx("自动压缩已关闭，上下文用满时任务会失败。")
			}
			ui.Text(c, tx("上下文")).FontSize(12.5).TextColor(t.TextMuted).Grow(1).Tooltip(note)
			if m.used > 0 {
				ui.Text(c, tokens(m.used)+" /").FontSize(12).TextColor(t.TextMuted)
			}
			// The size itself is a menu of the sizes the model takes.
			sizes, cur := app.ContextSizes(m.cur, m.model)
			menuChip(c, pal, tx("上限 ")+tokens(m.limit), tx("上下文上限")).PopoverMenuButton(func(mn *ui.Menu) {
				for _, n := range sizes {
					if mn.Item(sizeName(m.model, n)).Radio(n == cur).Chosen() && n != cur {
						s.setContext(m.cur.ID, m.model.ID, n)
					}
				}
			})
		})
	}
	rule()
	if navRow(c, pal, "run:settings", icGear, tx("模型设置…"), false) && m.setup != nil {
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
	tip := fmt.Sprintf(tx("这个任务的上下文已用 %s tokens"), tokens(used))
	frac := 0.0
	if limit > 0 {
		frac = min(1, float64(used)/float64(limit))
		tip = fmt.Sprintf(tx("上下文已用 %s / %s tokens（%.0f%%）"), tokens(used), tokens(limit), frac*100)
		if cp.Off {
			tip += tx("，自动压缩已关闭")
		} else {
			tip += fmt.Sprintf(tx("，用到 %d%% 时自动压缩"), threshold(cp))
		}
	}
	row := composerChip(c, pal, "ctx", tx("上下文"), false).Tooltip(tip).Shrink(1)
	row.Padding(0, t.Space(1.5))
	row.Gap(4)
	row.Children(func() {
		// An unknown limit gives an absolute count, never a fictitious 0%.
		if limit <= 0 {
			ui.Text(c, tokens(used)+" tokens").FontSize(12).TextColor(t.TextMuted).SingleLine().Shrink(0)
			return
		}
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
				ui.Text(c, tx("上下文")).FontSize(11.5).TextColor(pal.subtle).Shrink(0)
			}
			// A share under 1% is not 0%: it says so.
			share := fmt.Sprintf("%.0f%%", frac*100)
			if frac < 0.01 {
				share = "<1%"
			}
			ui.Text(c, share).FontSize(12).TextColor(t.TextMuted).FontFeatures("tnum").Shrink(0)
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
			ui.Text(c, tx("上下文")).FontSize(13).FontWeight(600).Grow(1)
			if limit > 0 {
				frac := min(1, float64(used)/float64(limit))
				ui.Text(c, fmt.Sprintf("%.0f%%", frac*100)).FontSize(13).FontWeight(600).TextColor(contextColor(c, pal, frac, cp))
			}
		})
		if used == 0 {
			ui.Text(c, tx("发出消息后显示这个任务占用了多少。")).FontSize(12).TextColor(pal.subtle)
			return
		}
		if limit > 0 {
			contextBar(c, pal, used, limit, cp)
		}
		line(tx("已用"), tokens(used)+" tokens")
		if limit > 0 {
			line(tx("上限"), tokens(limit)+" tokens")
			line(tx("剩余"), tokens(max(0, limit-used))+" tokens")
			if cp.Off {
				line(tx("自动压缩"), tx("已关闭"))
			} else {
				at := limit * threshold(cp) / 100
				line(tx("自动压缩"), fmt.Sprintf(tx("用到 %d%%（%s）时"), threshold(cp), tokens(at)))
				if used < at {
					line(tx("距压缩"), tokens(at-used)+" tokens")
				}
			}
		}
		// Where the task runs, and how far it has got: the facts the right
		// column's 上下文 tab used to carry.
		ui.Box(c).Height(1).Background(pal.hairline).Margin(2, 0)
		line(tx("工作目录"), shortDir(taskDir(v, tk)))
		device := s.localDeviceName()
		if s.isRemote() {
			device = s.remote.activeName
		}
		line(tx("设备"), device)
		line(tx("执行者"), s.executorName(tk))
		line(tx("步数"), txn("%d 步", stepsOf(tk)))
		// Tasks saved before usage was kept have none until their next request.
		if u != (events.Usage{}) {
			ui.Box(c).Height(1).Background(pal.hairline).Margin(2, 0)
			ui.Text(c, tx("最近一次请求")).FontSize(12).FontWeight(600).TextColor(t.TextMuted)
			in := u.Input + u.CacheRead + u.CacheWrite
			line(tx("输入"), tokens(in)+" tokens")
			if in > 0 && u.CacheRead > 0 {
				line(tx("其中缓存命中"), fmt.Sprintf("%s（%.0f%%）", tokens(u.CacheRead), float64(u.CacheRead)/float64(in)*100))
			}
			line(tx("输出"), tokens(u.Output)+" tokens")
		}
		note := tx("上下文按最近一次请求和回复计。")
		if cp.Off {
			note += tx("自动压缩关闭时，用满后这一轮会失败。")
		} else {
			note += tx("到压缩点时较早的内容会被总结成摘要。")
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

// setContext sets the context of model on credential id; 0 goes back to
// the runtime's window.
func (s *Shell) setContext(id, model string, n int) {
	go func() {
		err := s.App.Creds.SetContext(id, model, n)
		s.reload()
		if err != nil {
			s.post(func() { s.notice = tx("无法保存上下文上限：") + describe(err) })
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
// chip (the name and the chevron; that it was picked automatically is the
// tooltip's, as a bot's 跟随默认 is). The gateway and how it is picked
// live in the panel, not in the foot.
func (s *Shell) orgModelChip(c *ui.Context, pal *palette, v *wsView, tk *taskView, fit composerFit) {
	t := c.Theme()
	id := v.ws.ID
	s.orgCatalogFor(id, false)
	s.orgReadOnlyFor(id) // kept fresh for the runtime picker
	choice := s.settings.OrganizationModel(id)
	automatic := choice.Credential == "" && (choice.Model == "" || choice.Model == "auto")
	resolved := s.orgResolvedModel(v, tk, choice)
	name := s.modelTitle(resolved)
	if resolved == "" {
		name = tx("自动")
	}
	var tip string
	switch {
	case choice.Credential != "":
		tip = tx("个人模型在本机请求：") + name + " · " + effortName(choice.Effort) + tx("（本地和云会话共用）")
	case !automatic:
		tip = tx("组织模型按组织给的设置运行：") + name + " · " + effortName(choice.Effort)
	case resolved != "":
		tip = tx("组织模型自动选，这一轮用的是 ") + name + " · " + effortName(choice.Effort)
	default:
		tip = tx("组织模型按任务自动选 · ") + effortName(choice.Effort)
	}
	chip := composerChip(c, pal, "org-model", tx("组织工作区模型"), false).Tooltip(tip)
	chip.Shrink(1)
	chip.Children(func() {
		if fit.modelName > 0 {
			ui.Text(c, name).FontSize(12.5).FontWeight(500).SingleLine().Ellipsis("…").MinWidth(min(orgModelNameW, fit.modelName)).MaxWidth(fit.modelName)
		} else if automatic {
			ui.Text(c, tx("自动")).FontSize(12.5).TextColor(t.TextMuted).Shrink(0)
		} else {
			ui.Icon(c, icModel).Size(15, 15).TextColor(t.TextMuted).Shrink(0)
		}
		if fit.chevron {
			ui.Icon(c, icChevron).Size(12, 12).TextColor(pal.subtle).Shrink(0)
		}
	})
	save := func(next app.OrganizationModel) { s.saveOrganizationModel(id, next) }
	chip.PopoverMenuButton(func(m *ui.Menu) {
		m.Submenu(tx("组织模型"), func(menu *ui.Menu) {
			catalog := s.orgCatalogFor(id, false)
			models := catalog.models
			for _, model := range append([]string{"auto"}, models...) {
				label := s.modelTitle(model)
				if model == "auto" {
					label = tx("自动")
				}
				if menu.Item(label).Radio(choice.Credential == "" && choice.Model == model).Chosen() {
					save(app.OrganizationModel{Model: model, Effort: s.settings.EffortFor("", model)})
				}
			}
			if menu.Item(tx("刷新组织模型")).Disabled(catalog.loading).Chosen() {
				s.orgCatalogFor(id, true)
			}
		})
		m.Submenu(tx("个人模型 · 本机请求"), func(menu *ui.Menu) {
			menu.Item(tx("公开和内部工作区可用 · 请求先脱敏")).Disabled(true)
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
					if model != "" && menu.Item(name+" · "+s.modelTitle(model)).Radio(choice.Credential == cr.ID && choice.Model == model).Chosen() {
						save(app.OrganizationModel{Credential: cr.ID, Model: model, Effort: s.runEffort(cr.ID, s.App.ModelInfo(cr, model))})
					}
				}
			}
		})
		m.Submenu(tx("思考强度"), func(menu *ui.Menu) {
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

// The preview has no workspace ID and cannot be saved as a model choice.
const memberPreviewID = ""

type orgCatalog struct {
	expanded        bool
	filter, problem string
	models          []string
	loading         bool
	retryAt         time.Time
	// readOnly is whether executors started now must keep to read-only
	// (OrgReadOnlyPeriod), as of readOnlyAt.
	readOnly        bool
	readOnlyLoading bool
	readOnlyAt      time.Time
}

// orgReadOnlyEvery is how often an open organization workspace asks again
// whether it is in a read-only period.
const orgReadOnlyEvery = 30 * time.Second

// orgReadOnlyFor is the last known read-only period of organization
// workspace id, asking again in the background once it is stale.
func (s *Shell) orgReadOnlyFor(id string) bool {
	if s.App == nil || s.isRemote() {
		return false
	}
	entry := s.orgCatalogFor(id, false)
	if entry.readOnlyLoading || time.Since(entry.readOnlyAt) < orgReadOnlyEvery {
		return entry.readOnly
	}
	entry.readOnlyLoading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		ro := s.App.OrgReadOnlyPeriod(ctx, id)
		s.post(func() {
			entry.readOnlyLoading = false
			entry.readOnlyAt = time.Now()
			if s.orgModels[id] == entry {
				entry.readOnly = ro
			}
		})
	}()
	return entry.readOnly
}

func (s *Shell) preloadOrgModels() {
	if s.isRemote() {
		return
	}
	for id := range s.orgModels {
		if id == memberPreviewID {
			continue
		}
		if w := s.find(id); w == nil || w.OwnerName() != cloisterPluginName {
			delete(s.orgModels, id)
		}
	}
	if !s.cloisterMember.joined() || s.cloisterMember.State != "approved" {
		return
	}
	for _, w := range s.workspaces {
		if w.OwnerName() == cloisterPluginName {
			delete(s.orgModels, memberPreviewID)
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
	if entry.loading || s.App == nil || s.cloisterMember.State != "approved" || (!manual && (entry.models != nil || time.Now().Before(entry.retryAt))) {
		return entry
	}
	entry.problem = ""
	entry.loading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var ids []string
		var err error
		if id == memberPreviewID {
			ids, err = s.App.MemberModelCatalog(ctx)
		} else {
			ids, err = s.App.OrganizationCatalog(ctx, id)
		}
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
		if id == memberPreviewID {
			entry.models = nil
		}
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
