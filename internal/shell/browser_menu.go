package shell

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/browser"
)

var webSizes = []struct {
	label string
	w, h  int
}{
	{"随窗格调整", 0, 0}, {"小屏手机", 320, 568}, {"中屏手机", 375, 667}, {"大屏手机", 425, 812},
	{"平板", 768, 1024}, {"笔记本", 1024, 768}, {"大屏笔记本", 1440, 900}, {"桌面", 1920, 1080},
}

func (s *Shell) webMenu(c *ui.Context, pal *palette, v *wsView, t *browserTab) {
	page := t.view.Page()
	p := t.profile
	available := browser.SafeURL(t.url, false) != ""
	if available && iconButton(c, pal, icPencil, tx("设计模式"), t.panel == "design").Size(28, 28).Disabled(t.busy).Clicked() {
		if t.panel == "design" {
			s.showWebTool(t, "")
		} else {
			s.showWebTool(t, "design")
		}
	}
	iconButton(c, pal, icMore, tx("浏览器菜单"), t.panel != "").Size(28, 28).Disabled(t.busy).PopoverMenuButton(func(m *ui.Menu) {
		if m.Item(tx("收藏主页")).Chosen() {
			t.navigate(v, "about:blank")
		}
		label := tx("收藏此页")
		if p.Favorite(t.url) >= 0 {
			label = tx("取消收藏")
		}
		if m.Item(label).Disabled(!available).Chosen() {
			p.Toggle(t.url, t.title)
			s.saveBrowser(p)
		}
		for _, item := range []struct{ label, id string }{
			{"历史记录", "history"}, {"下载列表", "downloads"}, {"页内查找", "find"}, {"设计模式", "design"},
		} {
			if m.Item(tx(item.label)).Disabled(!available && (item.id == "find" || item.id == "design")).Chosen() {
				s.showWebTool(t, item.id)
			}
		}
		m.Separator()
		m.Submenu(fmt.Sprintf(tx("缩放 · %d%%"), t.zoom), func(sub *ui.Menu) {
			for _, z := range []int{25, 33, 50, 67, 75, 80, 90, 100, 110, 125, 150, 175, 200, 250, 300, 400, 500} {
				if sub.Item(fmt.Sprintf("%d%%", z)).Radio(t.zoom == z).Chosen() {
					t.zoom = z
					page.SetZoomFactor(float64(z) / 100)
				}
			}
		})
		m.Submenu(tx("视口与设备"), func(sub *ui.Menu) {
			for _, d := range webSizes {
				name := tx(d.label)
				if d.label == "笔记本" {
					name = txAs("笔记本", "laptop")
				}
				if d.w != 0 {
					name += fmt.Sprintf(" · %d × %d", d.w, d.h)
				}
				if sub.Item(name).Radio(t.width == d.w && t.height == d.h).Chosen() {
					t.width, t.height = d.w, d.h
					s.showWebTool(t, "")
				}
			}
			if sub.Item(tx("自定义尺寸…")).Chosen() {
				t.customW, t.customH = strconv.Itoa(max(320, t.width)), strconv.Itoa(max(568, t.height))
				s.showWebTool(t, "size")
			}
			if sub.Item(tx("旋转视口")).Disabled(t.width == 0).Chosen() {
				t.width, t.height = t.height, t.width
			}
		})
		m.Submenu(tx("搜索引擎 · ")+p.Engine, func(sub *ui.Menu) {
			for _, name := range browser.Engines {
				if sub.Item(name).Radio(p.Engine == name).Chosen() {
					p.Engine = name
					s.saveBrowser(p)
				}
			}
		})
		m.Submenu(tx("配置档 · ")+t.profileName(), func(sub *ui.Menu) {
			if sub.Item(tx("共享配置档")).Radio(t.scope == "").Chosen() {
				s.openWebProfile(v, t, tabIDBrowser(""))
			}
			if sub.Item(tx("当前工作区独立配置档")).Radio(strings.HasPrefix(t.scope, "workspace:")).Disabled(s.factory == nil).Chosen() {
				s.openWebProfile(v, t, tabIDBrowser("workspace"))
			}
			for _, name := range s.profileFor("").Profiles {
				if sub.Item(name).Radio(t.scope == "named:"+name).Chosen() {
					s.openWebProfile(v, t, tabIDBrowser("profile:"+name))
				}
			}
			if sub.Item(tx("新建配置档…")).Disabled(s.factory == nil).Chosen() {
				t.profileLabel = ""
				s.showWebTool(t, "profile")
			}
		})
		m.Separator()
		if m.Item(tx("控制台")).Disabled(!available).Chosen() {
			s.showWebTool(t, "console")
		}
		if m.Item(tx("网络记录")).Disabled(!available).Chosen() {
			s.showWebTool(t, "network")
		}
		if m.Item(tx("打开开发者工具")).Chosen() {
			go page.OpenDevTools()
		}
	})
}

func (t *browserTab) profileName() string {
	if name, ok := strings.CutPrefix(t.scope, "named:"); ok {
		return name
	}
	if t.scope != "" {
		return tx("工作区独立")
	}
	return tx("共享")
}

func (s *Shell) showWebTool(t *browserTab, panel string) {
	if t.busy || t.panel == panel {
		return
	}
	if t.panel == "find" {
		t.view.Page().StopFindInPage()
	}
	suspending := t.panel == "design"
	network := t.panel == "network" || panel == "network"
	t.resetPanel()
	t.panel = panel
	if network {
		go s.followNetwork(t)
	}
	if suspending {
		s.designAction(t, "pause")
	}
	if panel == "design" {
		if t.designStarted {
			s.designAction(t, "resume")
		} else {
			s.designAction(t, "start")
		}
	}
}

func (s *Shell) webBody(c *ui.Context, pal *palette, v *wsView, t *browserTab) {
	if (t.url == "" || t.url == "about:blank") && !t.view.Page().IsLoading() {
		ui.Column(c).Key("web-home").Grow(1).MinHeight(0).Padding(16).Gap(12).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Icon(c, icGlobe).Size(20, 20).TextColor(c.Theme().TextMuted)
				ui.Text(c, tx("收藏主页")).FontSize(16).FontWeight(600)
				ui.Spacer(c)
				ui.Text(c, t.profileName()+" · "+t.profile.Engine).FontSize(12).TextColor(pal.subtle).SingleLine().MinWidth(0).Ellipsis("…")
			})
			if len(t.profile.Favorites) == 0 {
				ui.Text(c, tx("在地址栏输入网址或搜索。打开网页后，从浏览器菜单选择“收藏此页”。")).FontSize(13).TextColor(c.Theme().TextMuted)
			}
			ui.Scroll(c).Grow(1).MinHeight(0).Children(func() { s.webLinks(c, pal, v, t, false) })
		})
		return
	}
	t.shown = s.nowTime()
	if t.width == 0 {
		ui.WebView(c, t.view).Grow(1)
		return
	}
	ui.ScrollBoth(c).Key("web-viewport").Grow(1).MinHeight(0).MinWidth(0).Background(pal.code).Children(func() {
		ui.WebView(c, t.view).Size(float32(t.width), float32(t.height)).Shrink(0)
	})
}

func (s *Shell) webPanel(c *ui.Context, pal *palette, v *wsView, t *browserTab) {
	if t.panel == "" {
		return
	}
	ui.Column(c).Key("web-"+t.panel).Shrink(0).Padding(8).Gap(4).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		if t.panel == "design" {
			s.designBar(c, pal, v, t)
			return
		}
		ui.Row(c).AlignItems(ui.Center).Gap(4).Children(func() {
			switch t.panel {
			case "find":
				in := textField(c, pal, &t.query, btnS, true).Placeholder(tx("页内查找")).Label(tx("页内查找")).Grow(1).MinWidth(0).AutoFocus()
				if in.Changed() {
					s.findPage(t, false, false)
				}
				ui.Text(c, fmt.Sprintf("%d/%d", t.matches.Active, t.matches.Matches)).FontSize(12).TextColor(pal.subtle)
				if smallIconButton(c, pal, icBack, tx("上一个匹配")).Clicked() {
					s.findPage(t, true, true)
				}
				if smallIconButton(c, pal, icForward, tx("下一个匹配")).Clicked() || in.Submitted() {
					s.findPage(t, true, false)
				}
			case "profile":
				field := textField(c, pal, &t.profileLabel, btnS, true).Label(tx("配置档名称")).Placeholder(tx("配置档名称")).Grow(1).MinWidth(0).AutoFocus()
				if smallButton(c, btnSecondary, tx("创建并打开")).Clicked() || field.Submitted() {
					name := strings.TrimSpace(t.profileLabel)
					shared := s.profileFor("")
					if err := shared.AddProfile(name); err != nil {
						s.notice = tx(err.Error())
					} else {
						s.saveBrowser(shared)
						s.showWebTool(t, "")
						s.openWebProfile(v, t, tabIDBrowser("profile:"+name))
					}
				}
			case "size":
				textField(c, pal, &t.customW, btnS, true).Label(tx("视口宽度")).Grow(1).MinWidth(0)
				ui.Text(c, "×")
				textField(c, pal, &t.customH, btnS, true).Label(tx("视口高度")).Grow(1).MinWidth(0)
				if smallButton(c, btnSecondary, tx("应用")).Clicked() {
					w, ew := strconv.Atoi(t.customW)
					h, eh := strconv.Atoi(t.customH)
					if ew != nil || eh != nil || min(w, h) < 100 || max(w, h) > 4096 {
						s.notice = tx("宽高须在 100 到 4096 之间")
					} else {
						t.width, t.height = w, h
						s.showWebTool(t, "")
					}
				}
			case "history":
				textField(c, pal, &t.filter, btnS, true).Placeholder(tx("搜索历史记录")).Label(tx("搜索历史记录")).Grow(1).MinWidth(0).AutoFocus()
				s.historyActions(c, t)
			case "downloads":
				ui.Text(c, tx("下载列表 · 本次运行")).FontSize(13).FontWeight(600).Grow(1)
			case "console", "network":
				for _, option := range []struct{ label, id string }{{"控制台", "console"}, {"网络", "network"}} {
					style := btnGhost
					if t.panel == option.id {
						style = btnSecondary
					}
					if smallButton(c, style, tx(option.label)).Clicked() {
						s.showWebTool(t, option.id)
					}
				}
				ui.Spacer(c)
				if smallButton(c, btnGhost, tx("清空")).Disabled(t.reading).Clicked() {
					if t.panel == "network" {
						s.clearNetwork(t)
					}
					s.readRecords(t, true)
				}
			}
			if smallIconButton(c, pal, icClose, tx("关闭浏览器工具")).Clicked() {
				s.showWebTool(t, "")
			}
		})
		if t.panel == "" || t.panel == "find" || t.panel == "size" || t.panel == "profile" {
			return
		}
		if t.panel == "history" && t.pendingClear != "" {
			s.confirmHistoryClear(c, t)
		}
		height := float32(164)
		if t.panel == "network" && t.net.open != "" {
			height = 320
		}
		ui.Scroll(c).Height(height).Children(func() {
			switch t.panel {
			case "history":
				s.webLinks(c, pal, v, t, true)
			case "downloads":
				s.downloadRows(c, pal, t)
			case "network":
				s.networkRows(c, pal, t)
			case "console":
				if !t.reading && time.Now().After(t.refresh) {
					s.readRecords(t, false)
				}
				c.After(time.Second)
				if len(t.entries) == 0 {
					ui.Text(c, tx("暂无记录")).FontSize(12).TextColor(pal.subtle)
				}
				for _, line := range t.entries {
					ui.Text(c, line).FontSize(12).Selectable().Padding(4, 0)
				}
			}
		})
	})
}

func (s *Shell) webLinks(c *ui.Context, pal *palette, v *wsView, t *browserTab, history bool) {
	p := t.profile
	links := p.Favorites
	if history {
		links = p.History
	}
	shown := 0
	for i, e := range links {
		if history && !strings.Contains(strings.ToLower(e.Title+" "+e.URL), strings.ToLower(t.filter)) {
			continue
		}
		shown++
		label := e.Title
		if label == "" {
			label = e.URL
		}
		detail := e.URL
		if history {
			detail = e.At.Format("01-02 15:04") + " · " + detail
		}
		remove := false
		ui.Row(c).Key(e.URL).AlignItems(ui.Center).Gap(4).Children(func() {
			item := ui.Column(c).Grow(1).MinWidth(0).Gap(2).Padding(8).Radius(radM).Cursor(ui.CursorPointer).Focusable().Label(label).Tooltip(e.URL)
			if item.Hovered() {
				item.Background(pal.hover)
			}
			item.Children(func() {
				ui.Text(c, label).FontSize(13).FontWeight(500).SingleLine().Ellipsis("…")
				ui.Text(c, detail).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…")
			})
			if item.Clicked() {
				t.navigate(v, e.URL)
			}
			name := tx("取消收藏")
			if history {
				name = tx("移除历史记录")
			}
			remove = smallIconButton(c, pal, icClose, name).Clicked()
		})
		if remove {
			if history {
				t.removed = []browser.Entry{e}
				p.History = slices.Delete(p.History, i, i+1)
			} else {
				p.Favorites = slices.Delete(p.Favorites, i, i+1)
			}
			s.saveBrowser(p)
			break
		}
	}
	if history && shown == 0 {
		ui.Text(c, tx("没有符合条件的历史记录")).FontSize(12).TextColor(pal.subtle)
	}
}
