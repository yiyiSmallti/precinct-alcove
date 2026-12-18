package shell

import (
	"github.com/egoist/mygo/ui"
)

// joinOrganizationSettings is the way into an organization from Alcove's own
// settings, for one who has not joined: the organization plugin's join page
// when it is installed, else the plugin market to install it. Once joined,
// the organization's own pages take over (the sidebar's board, its settings).
func (s *Shell) joinOrganizationSettings(c *ui.Context, pal *palette) {
	if s.isRemote() || s.cloisterMember.joined() {
		return
	}
	settingsGroup(c, pal, tx("组织"), func() {
		if page := s.orgSettingsPage(); page != "" {
			prefRow(c, pal, tx("加入组织"), tx("组织插件已经装好，打开它的页面加入组织。"), func() {
				if button(c, btnSecondary, tx("加入组织…")).Clicked() {
					s.page = page
				}
			})
			return
		}
		prefRow(c, pal, tx("加入组织"), tx("要加入组织，先在插件市场安装「组织」插件。"), func() {
			if button(c, btnSecondary, tx("去插件市场")).Clicked() {
				s.openPlugins()
				s.pluginFilter = 2 // 未安装
			}
		})
	})
}
