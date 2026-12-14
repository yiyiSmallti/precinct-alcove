package shell

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

type cliDraft struct {
	termsess.Options
	open, loading bool
	models        []string
}

func (v *wsView) cliOptions(program, first string) termsess.Options {
	if d := v.cliDrafts[program]; d != nil && first != "" && v.draftRuntime == draftTerminal+program {
		return d.Options
	}
	return termsess.Options{}
}

func (s *Shell) loadCLIModels(d *cliDraft, program string) {
	d.loading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var models []string
		if program == termsess.Codex {
			var cache struct {
				Models []struct{ Slug, Visibility string }
			}
			if data, err := os.ReadFile(filepath.Join(termsess.CodexHome(), "models_cache.json")); err == nil && json.Unmarshal(data, &cache) == nil {
				for _, m := range cache.Models {
					if m.Visibility == "list" && m.Slug != "" {
						models = append(models, m.Slug)
					}
				}
			}
		} else if path := termsess.Find(ctx, termsess.Agy); path != "" {
			if out, err := exec.CommandContext(ctx, path, "models").Output(); err == nil {
				for line := range strings.Lines(string(out)) {
					if id, _, ok := strings.Cut(line, "\t"); ok && id != "" {
						models = append(models, id)
					}
				}
			}
		}
		s.post(func() { d.models = models; d.loading = false })
	}()
}

func (s *Shell) cliChip(c *ui.Context, pal *palette, v *wsView, program string, fit composerFit) {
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
	if chip.Clicked() {
		d.open = !d.open
		if d.open && (program == termsess.Agy || program == termsess.Codex) && !d.loading && len(d.models) == 0 {
			s.loadCLIModels(d, program)
		}
	}
	ui.PopoverBase(c, chip, &d.open, func(panel ui.Element) {
		floatSurface(c, pal, panel.AttachTo(chip, ui.AnchorBottomRight, ui.AnchorTopRight).Margin(4, 0, 0, 0).Width(284).Padding(12).Gap(8))
		ui.Text(c, title).FontSize(13).Bold()
		selectOne := func(label string, value *string, choices []termsess.Choice) {
			names := []string{"跟随 CLI"}
			pick := names[0]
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
		models := d.models
		if program == termsess.Claude {
			models = []string{"sonnet", "opus", "haiku"}
		}
		if len(models) > 0 {
			choices := []termsess.Choice{}
			found := false
			for _, id := range models {
				choices = append(choices, termsess.Choice{Value: id, Label: id})
				found = found || id == d.Model
			}
			if !found && d.Model != "" {
				choices = append(choices, termsess.Choice{Value: d.Model, Label: "自定义"})
			}
			selectOne("模型", &d.Model, choices)
		}
		hint := "模型 ID，留空跟随 CLI"
		if d.loading {
			hint = "正在读取模型，也可输入模型 ID"
		}
		textField(c, pal, &d.Model, btnM, true).Label("模型 ID").Placeholder(hint).Width(260)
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
