package shell

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
)

const (
	PageCloister       = "cloister"
	cloisterPluginName = "@precinct/cloister"
	cloisterProjectsID = "cloister-projects"
)

type cloisterMembership struct {
	Org    string `json:"org_id"`
	Member string `json:"org_user_id"`
	Policy int64  `json:"policy_version"`
	Server string `json:"server"`
	Device string `json:"device_id"`
	State  string `json:"device_state"`
}

func readCloisterMembership(dataDir string) cloisterMembership {
	var st cloisterMembership
	if dataDir == "" {
		return st
	}
	raw, err := os.ReadFile(filepath.Join(dataDir, "cloister", "state.json"))
	if err != nil || json.Unmarshal(raw, &st) != nil {
		return cloisterMembership{}
	}
	return st
}

func (st cloisterMembership) joined() bool {
	u, err := url.Parse(strings.TrimSpace(st.Server))
	return (st.State == "approved" || st.State == "pending") && err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && u.Fragment == ""
}

func (s *Shell) refreshCloisterStateLocked() {
	if s.App == nil {
		return
	}
	next := readCloisterMembership(s.App.Layout.Root)
	previous := s.cloisterMember
	if next == previous {
		return
	}
	// Never reuse an edited project form across memberships.
	previous.Policy = next.Policy
	if previous != next {
		delete(s.forms, cloisterPluginName+"#"+cloisterProjectsID)
	}
	s.cloisterMember = next
	s.orgModels = nil
	s.preloadOrgModels()
	if !next.joined() && s.page == PageCloister {
		s.page = PageWaiting
	}
}

func (s *Shell) openCloisterPage() {
	if s.cloisterMember.joined() {
		s.page = PageCloister
	}
}

// Render the plugin's native project page with the same form and action
// handling as its settings entry. The plugin owns membership and updates.
func (s *Shell) cloisterView(c *ui.Context, pal *palette) {
	ct := s.settingsPage(cloisterPluginName, cloisterProjectsID)
	topBar(c, pal, func() {
		ui.Icon(c, icCloud).Size(17, 17).TextColor(c.Theme().TextMuted)
		ui.Text(c, "连廊").FontSize(14).Bold()
		ui.Spacer(c)
		if ct != nil && s.pluginForm(cloisterPluginName, *ct).busy {
			ui.Spinner(c)
		}
		if smallButton(c, btnGhost, "组织设置").Clicked() {
			s.page = pagePlugin + cloisterPluginName
			if s.settingsPage(cloisterPluginName, "cloister") != nil {
				s.page = pageView + cloisterPluginName + "#cloister"
			}
		}
	})
	if s.cloisterMember.State != "approved" {
		emptyState(c, icCloud, c.Theme().Accent, "设备待审批", "请邀请人在连廊的「邀请成员」页面批准这台设备。获批后会自动显示项目。", nil)
		return
	}
	if ct == nil {
		emptyState(c, icCloud, c.Theme().Accent, "正在等待连廊插件", "如果项目迟迟没有显示，请在组织设置中检查插件是否已启用。", nil)
		return
	}
	w, _ := c.Size()
	w -= railW + 3*gutter
	if s.sidebarShown(c) {
		w -= sideW + gutter
	}
	narrow := w < 820
	ui.Scroll(c).Key("cloister-projects").Grow(1).Children(func() {
		col := ui.Column(c).FillWidth().MaxWidth(wideW).Padding(20, 24, 36).Gap(16)
		if narrow {
			col.Padding(16, 12, 28)
		}
		col.Children(func() { s.settingsPageView(c, pal, cloisterPluginName, *ct, narrow, false) })
	})
}
