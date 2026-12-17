package shell

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// Inspect the device's folders independently of the session filter.
// Only the new-task composer changes the draft's workspace.
func (s *Shell) workspaceFoldersDialog(c *ui.Context, pal *palette) {
	if !s.foldersOpen {
		return
	}
	t := c.Theme()
	ui.DialogBase(c, &s.foldersOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.28)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		panel.Key("workspace-folders").Width(504).MaxWidthPercent(92).MaxHeightPercent(80).Radius(radL).Background(pal.content).Border(1, pal.hairline).Clip()
		ui.Row(c).Padding(12, 20, 8).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				heading(c, tx("工作区目录"), headingCard)
				device := s.activeDeviceLabel()
				ui.Text(c, fmt.Sprintf(tx("%s · %d 个目录"), device, len(s.workspaces))).FontSize(12).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Tooltip(device)
			})
			if iconButton(c, pal, icClose, tx("关闭目录列表"), false).Clicked() {
				s.foldersOpen = false
			}
		})
		s.spaceEntry(c)
		ui.Scroll(c).Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(0, 20, 16).Gap(4).Children(func() {
				if len(s.workspaces) == 0 {
					ui.Text(c, tx("当前设备还没有可用目录")).FontSize(13).TextColor(t.TextMuted)
				}
				for _, group := range []struct {
					scope sidebarScope
					title string
				}{{scopePersonal, tx("个人")}, {scopeOrg, tx("组织")}} {
					count := 0
					for _, w := range s.workspaces {
						if group.scope.includes(w) {
							count++
						}
					}
					if count == 0 {
						continue
					}
					ui.Text(c, fmt.Sprintf("%s  %d", group.title, count)).FontSize(12).FontWeight(600).TextColor(t.TextMuted).Margin(8, 0, 0)
					for _, w := range s.workspaces {
						if !group.scope.includes(w) {
							continue
						}
						ui.Row(c).Key("directory:"+w.ID).AlignItems(ui.Center).Gap(8).Padding(4, 0).Children(func() {
							ui.Icon(c, s.wsIcon(w)).Size(16, 16).TextColor(t.TextMuted).Shrink(0)
							ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
								ui.Text(c, s.wsName(w)).FontSize(13).FontWeight(500)
								ui.Text(c, w.Dir).FontSize(12).TextColor(t.TextMuted).Selectable()
							})
							if w.ID == s.curWS {
								ui.Text(c, tx("当前")).FontSize(12).TextColor(t.Accent).Shrink(0)
							}
						})
					}
				}
			})
		})
		ui.Row(c).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Padding(12, 20).Children(func() {
			if s.isRemote() && s.remote.activeRole == mesh.RoleReadOnly {
				ui.Text(c, tx("当前设备为只读")).FontSize(12).TextColor(t.TextMuted)
				return
			}
			ui.Spacer(c)
			if button(c, btnPrimary, tx("添加文件夹")).Clicked() {
				s.foldersOpen = false
				s.addWorkspaceFolder(false)
			}
		})
	})
}
