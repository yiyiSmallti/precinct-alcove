package shell

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

func (s *Shell) organizationServices(c *ui.Context, pal *palette) {
	if s.isRemote() || !s.cloisterMember.joined() {
		return
	}
	settingsGroup(c, pal, "组织模型", func() {
		hint := "暂无组织工作区。加入项目并同步工作区后，这里会显示可用模型。"
		if s.cloisterMember.State == "approved" {
			found := false
			for _, w := range s.workspaces {
				if w.OwnerName() != cloisterPluginName {
					continue
				}
				found = true
				ui.Column(c).Key("org:"+w.ID).Padding(12, 16).Gap(8).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() { s.organizationService(c, pal, w) })
			}
			if found {
				return
			}
		} else {
			hint = "设备正在等待组织批准，获批后会自动加载模型。"
		}
		ui.Text(c, hint).Padding(12, 16).FontSize(12).TextColor(c.Theme().TextMuted)
	})
}

func (s *Shell) organizationService(c *ui.Context, pal *palette, w workspace.Workspace) {
	entry := s.orgCatalogFor(w.ID, false)
	choice := s.settings.OrganizationModel(w.ID)
	current := choice.Model
	if current == "" || current == "auto" {
		current = "自动"
	}
	if choice.Credential != "" {
		current = "个人模型 · " + choice.Model
	}
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, s.wsName(w)).FontSize(13).Bold().SingleLine().Ellipsis("…")
			ui.Text(c, "仅此工作区 · 当前使用 "+current).FontSize(12).TextColor(c.Theme().TextMuted).SingleLine().Ellipsis("…")
		})
		if entry.loading {
			ui.Spinner(c)
		}
		if usableButton(c, btnSecondary, "刷新模型", !entry.loading).Clicked() {
			s.orgCatalogFor(w.ID, true)
		}
	})
	if entry.problem != "" {
		ui.Text(c, entry.problem).FontSize(12).TextColor(c.Theme().Danger)
	}
	if entry.models == nil {
		if entry.loading {
			ui.Text(c, "正在加载组织模型…").FontSize(12).TextColor(c.Theme().TextMuted)
		}
		return
	}
	if len(entry.models) > 6 || entry.filter != "" {
		textField(c, pal, &entry.filter, btnM, true).Placeholder(fmt.Sprintf("搜索 %d 个组织模型", len(entry.models)))
	}
	query := strings.ToLower(strings.TrimSpace(entry.filter))
	shown, total := 0, 0
	ui.Row(c).Gap(4).Wrap().Children(func() {
		for _, id := range append([]string{"auto"}, entry.models...) {
			label := id
			if id == "auto" {
				label = "自动"
			}
			if !strings.Contains(strings.ToLower(label+" "+id), query) {
				continue
			}
			total++
			if shown >= 12 && !entry.expanded {
				continue
			}
			shown++
			on := choice.Credential == "" && (choice.Model == id || choice.Model == "" && id == "auto")
			if pickChip(c, pal, label, on) && !on {
				s.saveOrganizationModel(w.ID, app.OrganizationModel{Model: id, Effort: s.settings.EffortFor("", id)})
			}
		}
	})
	if total == 0 {
		ui.Text(c, "没有匹配的组织模型").FontSize(12).TextColor(c.Theme().TextMuted)
	} else if total > shown {
		if smallButton(c, btnGhost, fmt.Sprintf("展开其余 %d 个模型", total-shown)).Clicked() {
			entry.expanded = true
		}
	} else if entry.expanded && total > 12 {
		if smallButton(c, btnGhost, "收起列表").Clicked() {
			entry.expanded = false
		}
	} else if len(entry.models) == 0 {
		ui.Text(c, "组织当前仅提供自动选择。").FontSize(12).TextColor(c.Theme().TextMuted)
	}
}
