package shell

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

type cliDraft struct {
	termsess.Options
	open, loading, failed, custom bool
	models                        []cliModel
}

func (v *wsView) cliOptions(program, first string) termsess.Options {
	if d := v.cliDrafts[program]; d != nil && first != "" && v.draftRuntime == draftTerminal+program {
		o := d.Options
		if m := d.selected(); m != nil && m.variants != nil {
			if id := m.variants[o.Effort]; id != "" {
				o.Model = id
			}
			o.Effort = ""
		}
		return o
	}
	return termsess.Options{}
}

func (s *Shell) cliChip(c *ui.Context, pal *palette, v *wsView, program string, fit composerFit) {
	if !s.isRemote() && s.agents.report != nil {
		if st, ok := s.agents.report.Find(program); ok && usesACP(st.Agent, st.Pref) {
			tag(c, pal, "原生对话")
			return
		}
	}
	controls := termsess.StartupControls(program)
	if !controls.Model {
		return
	}
	if v.cliDrafts == nil {
		v.cliDrafts = map[string]*cliDraft{}
	}
	d := v.cliDrafts[program]
	if d == nil {
		d = &cliDraft{}
		v.cliDrafts[program] = d
	}
	summary := strings.TrimSpace(d.Model)
	if m := d.selected(); m != nil {
		summary = m.label
	}
	if summary == "" {
		summary = "默认模型"
	}
	for _, m := range controls.Modes {
		if d.Mode == m.Value {
			summary += " · " + m.Label
		}
	}
	if d.Effort != "" {
		summary += " · " + cliEffortName(d.Effort)
	}
	if d.Sandbox {
		summary += " · 沙箱"
	}
	title := termsess.Title(program) + " 启动设置"
	chip := composerChip(c, pal, "cli-options", title, d.open).Tooltip(title + " · " + summary).Shrink(1)
	chip.Children(func() {
		ui.Icon(c, icGear).Size(14, 14).TextColor(c.Theme().TextMuted)
		if fit.modelName > 0 {
			ui.Text(c, summary).FontSize(12).FontWeight(500).SingleLine().Ellipsis("…").MaxWidth(fit.modelName)
		}
		if fit.chevron {
			ui.Icon(c, icChevron).Size(10, 10).TextColor(pal.subtle)
		}
	})
	discover := !s.isRemote() && (program == termsess.Agy || program == termsess.Codex || program == termsess.Claude)
	if chip.Clicked() {
		d.open = !d.open
		if d.open && discover && !d.loading && len(d.models) == 0 {
			s.loadCLIModels(d, program)
		}
	}
	ui.PopoverBase(c, chip, &d.open, func(panel ui.Element) {
		floatSurface(c, pal, panel.AttachTo(chip, ui.AnchorBottomRight, ui.AnchorTopRight).Margin(4, 0, 0, 0).Width(284).Padding(12).Gap(8))
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			ui.Text(c, title).FontSize(13).Bold()
			ui.Spacer(c)
			if discover && !d.loading && smallButton(c, btnGhost, "刷新").Clicked() {
				s.loadCLIModels(d, program)
			}
		})
		if d.loading {
			ui.Text(c, "正在读取模型…").FontSize(11)
		} else if d.failed {
			ui.Text(c, "读取失败，可刷新重试或输入模型 ID").FontSize(11)
		}
		selectOne := func(label string, value *string, choices []termsess.Choice) {
			names := []string{"跟随 CLI"}
			if m := d.selected(); label == "思考强度" && m != nil && m.variants != nil {
				names = nil
			}
			pick := "跟随 CLI"
			for _, item := range choices {
				names = append(names, item.Label)
				if item.Value == *value {
					pick = item.Label
				}
			}
			ui.Row(c).AlignItems(ui.Center).Children(func() {
				ui.Text(c, label).FontSize(12)
				ui.Spacer(c)
				if ui.Select(c, &pick, names).Label("选择" + label).Width(182).Changed() {
					*value = ""
					for _, item := range choices {
						if item.Label == pick {
							*value = item.Value
						}
					}
				}
			})
		}
		if len(d.models) > 0 {
			choices := []termsess.Choice{}
			for _, m := range d.models {
				choices = append(choices, termsess.Choice{Value: m.id, Label: m.label})
			}
			const custom = "\x00custom"
			choices = append(choices, termsess.Choice{Value: custom, Label: "自定义模型…"})
			pick := d.Model
			if d.custom || (pick != "" && d.selected() == nil) {
				pick = custom
			}
			before := pick
			selectOne("模型", &pick, choices)
			if pick != before {
				d.custom = pick == custom
				d.Model = pick
				d.Effort = ""
				if d.custom {
					d.Model = ""
				}
			}
		}
		if len(d.models) == 0 || d.custom || (d.Model != "" && d.selected() == nil) {
			textField(c, pal, &d.Model, btnM, true).Label("模型 ID").Placeholder("模型 ID，留空跟随 CLI").Width(260)
		}
		if m := d.selected(); m != nil {
			controls.Efforts = m.efforts
			if !slices.Contains(m.efforts, d.Effort) {
				d.Effort = ""
			}
			if m.variants != nil && d.Effort == "" {
				d.Effort = m.efforts[0]
			}
		}
		if len(controls.Modes) > 0 {
			label := "权限模式"
			if program == termsess.Codex {
				label = "沙箱权限"
			}
			selectOne(label, &d.Mode, controls.Modes)
		}
		if len(controls.Efforts) > 0 {
			choices := []termsess.Choice{}
			for _, e := range controls.Efforts {
				choices = append(choices, termsess.Choice{Value: e, Label: cliEffortName(e) + " (" + e + ")"})
			}
			selectOne("思考强度", &d.Effort, choices)
		}
		if program == termsess.Agy {
			sandbox := ""
			if d.Sandbox {
				sandbox = "on"
			}
			selectOne("终端沙箱", &sandbox, []termsess.Choice{{Value: "on", Label: "开启"}})
			d.Sandbox = sandbox == "on"
		}
		ui.Text(c, "仅用于此工作区新建的 CLI 会话").FontSize(11).TextColor(c.Theme().TextMuted)
	})
}

func cliEffortName(e string) string {
	if e == "none" {
		return "关闭"
	}
	return effortName(e)
}
