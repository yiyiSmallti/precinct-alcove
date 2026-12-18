package shell

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

func (s *Shell) organizationServices(c *ui.Context, pal *palette) {
	if s.isRemote() || !s.cloisterMember.joined() {
		return
	}
	settingsGroup(c, pal, tx("组织模型"), func() {
		if s.cloisterMember.State != "approved" {
			ui.Text(c, tx("设备正在等待组织管理员批准，获批后会自动加载模型。")).Padding(12, 16).FontSize(12).TextColor(c.Theme().TextMuted)
			return
		}
		found := false
		for _, w := range s.workspaces {
			if w.OwnerName() != cloisterPluginName {
				continue
			}
			found = true
			ui.Column(c).Key("org:"+w.ID).Padding(12, 16).Gap(8).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() { s.organizationService(c, pal, w) })
		}
		if !found {
			ui.Column(c).Key("org:preview").Padding(12, 16).Gap(8).Children(func() {
				s.memberModelPreview(c, pal)
			})
		}
	})
}

func (s *Shell) memberModelPreview(c *ui.Context, pal *palette) {
	entry := s.orgCatalogFor(memberPreviewID, false)
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tx("成员预览 · 内部级")).FontSize(13).Bold().Grow(1)
		s.refreshCatalogButton(c, pal, memberPreviewID, entry)
	})
	if catalogReady(c, entry) {
		if len(entry.models) == 0 {
			ui.Text(c, tx("当前成员在此级别没有可用模型。")).FontSize(12).TextColor(c.Theme().TextMuted)
		} else {
			modelList(c, pal, entry, entry.models, func(id, label string) {
				if id == "auto" {
					label = tx("自动（默认）")
				}
				ui.Text(c, label).FontSize(12).Padding(4, 8).Radius(radS).Background(pal.hover).Selectable()
			})
		}
	}
	ui.Text(c, tx("有了组织工作区或组织备份文件夹，就能为它选择组织模型。可用范围取决于工作区权限和数据分级。")).FontSize(12).TextColor(c.Theme().TextMuted)
	if s.PickFolder != nil && s.backupOrg() != "" && smallButton(c, btnSecondary, tx(addOrgFolder)).Tooltip(orgBackupOnly()).Clicked() {
		s.pickTeamFolder()
	}
}

func (s *Shell) refreshCatalogButton(c *ui.Context, pal *palette, id string, entry *orgCatalog) {
	if entry.loading {
		ui.Spinner(c)
	}
	if usableButton(c, btnSecondary, tx("刷新模型"), !entry.loading).Clicked() {
		s.orgCatalogFor(id, true)
	}
}

func catalogReady(c *ui.Context, entry *orgCatalog) bool {
	if entry.problem != "" {
		ui.Text(c, entry.problem).FontSize(12).TextColor(c.Theme().Danger)
	}
	if entry.models == nil && entry.loading {
		ui.Text(c, tx("正在加载组织模型…")).FontSize(12).TextColor(c.Theme().TextMuted)
	}
	return entry.models != nil
}

func (s *Shell) organizationService(c *ui.Context, pal *palette, w workspace.Workspace) {
	entry := s.orgCatalogFor(w.ID, false)
	choice := s.settings.OrganizationModel(w.ID)
	current := choice.Model
	if current == "" || current == "auto" {
		current = tx("自动")
	}
	if choice.Credential != "" {
		current = tx("个人模型 · ") + s.modelTitle(choice.Model)
	}
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, s.wsName(w)).FontSize(13).Bold().SingleLine().Ellipsis("…")
			ui.Text(c, tx("仅此工作区 · 当前使用 ")+current).FontSize(12).TextColor(c.Theme().TextMuted).SingleLine().Ellipsis("…")
		})
		s.refreshCatalogButton(c, pal, w.ID, entry)
	})
	if !catalogReady(c, entry) {
		return
	}
	modelList(c, pal, entry, append([]string{"auto"}, entry.models...), func(id, label string) {
		on := choice.Credential == "" && (choice.Model == id || choice.Model == "" && id == "auto")
		if pickChip(c, pal, label, on) && !on {
			s.saveOrganizationModel(w.ID, app.OrganizationModel{Model: id, Effort: s.settings.EffortFor("", id)})
		}
	})
}

func modelList(c *ui.Context, pal *palette, entry *orgCatalog, models []string, item func(id, label string)) {
	if len(entry.models) > 6 || entry.filter != "" {
		textField(c, pal, &entry.filter, btnM, true).Placeholder(txn("搜索 %d 个组织模型", len(entry.models)))
	}
	query := strings.ToLower(strings.TrimSpace(entry.filter))
	shown, total := 0, 0
	ui.Row(c).Gap(4).Wrap().Children(func() {
		for _, id := range models {
			label := id
			if id == "auto" {
				label = tx("自动")
			}
			if !strings.Contains(strings.ToLower(label+" "+id), query) {
				continue
			}
			total++
			if shown >= 12 && !entry.expanded {
				continue
			}
			shown++
			item(id, label)
		}
	})
	if total == 0 {
		ui.Text(c, tx("没有匹配的组织模型")).FontSize(12).TextColor(c.Theme().TextMuted)
	} else if total > shown {
		if smallButton(c, btnGhost, txn("展开其余 %d 个模型", total-shown)).Clicked() {
			entry.expanded = true
		}
	} else if entry.expanded && total > 12 {
		if smallButton(c, btnGhost, tx("收起列表")).Clicked() {
			entry.expanded = false
		}
	} else if len(entry.models) == 0 {
		ui.Text(c, tx("组织当前仅提供自动选择。")).FontSize(12).TextColor(c.Theme().TextMuted)
	}
}
