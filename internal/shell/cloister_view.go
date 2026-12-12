package shell

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// PageCloister is the sidebar's 连廊 page, shown once the user has joined an
// organization via @precinct/cloister. It opens Cloister's web board directly
// inside Alcove in an embedded WebView.
const (
	PageCloister       = "cloister"
	cloisterPluginName = "@precinct/cloister"
)

// cloisterViewState is the embedded Cloister board's state kept on Shell.
type cloisterViewState struct {
	cloisterURL  string      // <server>/board/ when joined, "" otherwise
	cloisterTab  *browserTab // embedded WebView for the Cloister web board
	cloisterErr  string      // why opening the embedded WebView failed
	cloisterOpen bool        // NewWebView creation is currently in flight
}

// readCloisterBoardURL reads <DataDir>/cloister/state.json and returns
// <server>/board/ when the user has joined Cloister, or "" otherwise.
func readCloisterBoardURL(dataDir string) string {
	if dataDir == "" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(dataDir, "cloister", "state.json"))
	if err != nil {
		return ""
	}
	var st struct {
		Server      string `json:"server"`
		DeviceState string `json:"device_state"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return ""
	}
	if strings.TrimSpace(st.DeviceState) == "" {
		return ""
	}
	server := strings.TrimSpace(st.Server)
	u, err := url.Parse(server)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return strings.TrimRight(server, "/") + "/board/"
}

// refreshCloisterStateLocked updates the cached Cloister board URL from
// <DataDir>/cloister/state.json. The caller holds s.mu.
func (s *Shell) refreshCloisterStateLocked() {
	if s.App == nil {
		return
	}
	next := readCloisterBoardURL(s.App.Layout.Root)
	if next == s.cloisterURL {
		return
	}
	s.cloisterURL = next
	if next == "" {
		s.closeCloisterTabLocked()
		if s.page == PageCloister {
			s.page = PageWaiting
		}
		return
	}
	if s.cloisterTab != nil {
		s.cloisterTab.failed = ""
		go s.cloisterTab.view.Page().LoadURL(next)
	}
}

func (s *Shell) closeCloisterTabLocked() {
	tab := s.cloisterTab
	s.cloisterTab = nil
	s.cloisterErr = ""
	s.cloisterOpen = false
	if tab != nil && tab.view != nil {
		go tab.view.Destroy()
	}
}

// openCloisterPage switches to the embedded Cloister board page and creates
// its WebView on first open. The caller holds s.mu.
func (s *Shell) openCloisterPage() {
	s.page = PageCloister
	if s.cloisterURL == "" || s.cloisterTab != nil || s.cloisterOpen {
		return
	}
	s.cloisterErr = ""
	s.cloisterOpen = true
	target := s.cloisterURL
	go s.ensureCloisterTab(target)
}

func (s *Shell) ensureCloisterTab(target string) {
	if s.NewWebView == nil {
		s.post(func() {
			s.cloisterOpen = false
			s.cloisterErr = errNoBrowser.Error()
		})
		return
	}
	view, err := s.NewWebView()
	if err != nil {
		s.post(func() {
			s.cloisterOpen = false
			s.cloisterErr = errNoBrowser.Error() + ": " + err.Error()
		})
		return
	}
	tab := &browserTab{view: view, address: target, url: target}
	s.wireCloisterTab(tab)
	s.post(func() {
		s.cloisterOpen = false
		if s.cloisterURL == "" {
			go view.Destroy()
			return
		}
		if s.cloisterTab != nil {
			go view.Destroy()
			return
		}
		s.cloisterTab = tab
		s.cloisterErr = ""
		go view.Page().LoadURL(s.cloisterURL)
	})
}

func (s *Shell) wireCloisterTab(tab *browserTab) {
	page := tab.view.Page()
	page.OnDidNavigate(func(u string) {
		s.post(func() {
			tab.address, tab.failed, tab.url = shownURL(u), "", u
		})
	})
	page.OnPageTitleUpdated(func(e *mygo.TitleEvent) {
		s.post(func() { tab.title = e.Title })
	})
	page.OnDidFailLoad(func(e *mygo.LoadError) {
		s.post(func() { tab.failed = e.Description })
	})
	page.OnWillNavigate(func(*mygo.NavigateEvent) { s.post(func() {}) })
	page.OnDidFinishLoad(func() { s.post(func() {}) })
	page.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
		if web(req.URL) {
			go page.LoadURL(req.URL)
		} else if strings.HasPrefix(req.URL, "alcove://") {
			go func(u string) { _ = mygo.Shell.OpenExternal(u) }(req.URL)
		}
		return nil
	})
	page.SetPermissionHandler(func(mygo.PermissionRequest) bool { return false })
}

// cloisterView renders the embedded Cloister web board inside Alcove.
func (s *Shell) cloisterView(c *ui.Context, pal *palette) {
	t := c.Theme()
	tab := s.cloisterTab
	ui.Column(c).Key("cloister-view").Grow(1).MinHeight(0).Background(pal.content).Children(func() {
		r := ui.Row(c).Height(52).Shrink(0).Padding(0, 8).Gap(4).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
		if c.TitleBar().Height > 0 {
			r.DragWindow()
		}
		r.Children(func() {
			var page *mygo.Page
			if tab != nil {
				page = tab.view.Page()
			}
			nav := func(ic *ui.SVG, label string, ok bool, fn func(*mygo.Page)) {
				b := iconButton(c, pal, ic, label, false)
				if !ok {
					b.Opacity(0.4)
				}
				if b.Clicked() && ok {
					go fn(page)
				}
			}
			nav(icBack, "后退", page != nil && page.CanGoBack(), (*mygo.Page).GoBack)
			nav(icForward, "前进", page != nil && page.CanGoForward(), (*mygo.Page).GoForward)
			if page != nil && page.IsLoading() {
				nav(icClose, "停止加载", true, (*mygo.Page).Stop)
			} else {
				nav(icReload, "重新加载", page != nil, (*mygo.Page).Reload)
			}
			if s.cloisterURL != "" {
				homeURL := s.cloisterURL
				nav(icHome, "回到连廊首页", page != nil, func(p *mygo.Page) { p.LoadURL(homeURL) })
			}
			title := "连廊"
			if tab != nil && strings.TrimSpace(tab.title) != "" {
				title = tab.title
			}
			ui.Text(c, title).FontSize(13).FontWeight(550).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Padding(0, 4)
			if s.cloisterURL != "" {
				openTarget := s.cloisterURL
				if tab != nil && web(tab.url) {
					openTarget = tab.url
				}
				if smallButton(c, btnSecondary, "在浏览器中打开").Clicked() {
					go func(u string) { _ = mygo.Shell.OpenExternal(u) }(openTarget)
				}
			}
		})
		if tab != nil && tab.failed != "" {
			ui.Row(c).Padding(4, 12).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
				ui.Icon(c, icAlert).Size(14, 14).TextColor(t.Danger)
				ui.Text(c, "打不开连廊页面："+tab.failed).FontSize(12).TextColor(t.Danger).Grow(1).Selectable()
			})
		}
		bar := ui.Row(c).Height(2).Shrink(0)
		if tab != nil && tab.view.Page().IsLoading() {
			bar.Background(pal.running.Alpha(0.8))
		}
		ui.Column(c).Grow(1).MinHeight(0).Children(func() {
			switch {
			case s.cloisterURL == "":
				emptyState(c, icCloud, t.Accent, "尚未加入连廊", "先在设置里通过连廊插件加入组织，之后即可在这里直接使用连廊。", nil)
			case s.cloisterErr != "":
				emptyState(c, icAlert, t.Danger, "无法内嵌打开连廊", s.cloisterErr, func() {
					ui.Row(c).Gap(8).Children(func() {
						if button(c, btnPrimary, "重试").Clicked() {
							s.openCloisterPage()
						}
						target := s.cloisterURL
						if button(c, btnSecondary, "在浏览器中打开").Clicked() {
							go func(u string) { _ = mygo.Shell.OpenExternal(u) }(target)
						}
					})
				})
			case tab != nil:
				ui.WebView(c, tab.view).Grow(1)
			default:
				ui.Column(c).Grow(1).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					ui.Spinner(c).Size(18, 18)
					ui.Text(c, "正在打开连廊…").FontSize(13).TextColor(t.TextMuted)
				})
			}
		})
	})
}
