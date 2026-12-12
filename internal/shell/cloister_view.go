package shell

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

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
	cloisterMember     cloisterMembership
	cloisterGeneration uint64
	cloisterUntil      time.Time
	cloisterURL        string      // <server>/board/ when joined, "" otherwise
	cloisterTab        *browserTab // embedded WebView for the Cloister web board
	cloisterErr        string      // why opening the embedded WebView failed
	cloisterOpen       bool        // NewWebView creation is currently in flight
}

type cloisterMembership struct {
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

func (st cloisterMembership) boardURL() string {
	server := strings.TrimSpace(st.Server)
	u, err := url.Parse(server)
	if (st.State != "approved" && st.State != "pending") || err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	return strings.TrimRight(server, "/") + "/board/"
}

func (s *Shell) refreshCloisterStateLocked() {
	if s.App == nil {
		return
	}
	next := readCloisterMembership(s.App.Layout.Root)
	if next == s.cloisterMember {
		return
	}
	s.closeCloisterTabLocked()
	s.cloisterMember = next
	s.cloisterURL = next.boardURL()
	if s.page == PageCloister {
		if s.cloisterURL == "" {
			s.page = PageWaiting
		} else {
			s.openCloisterPage()
		}
	}
}

func (s *Shell) closeCloisterTabLocked() {
	s.cloisterGeneration++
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
	if s.cloisterURL == "" || s.cloisterOpen {
		return
	}
	if s.cloisterTab != nil {
		if time.Now().Before(s.cloisterUntil) {
			return
		}
		s.closeCloisterTabLocked()
	}
	if s.cloisterMember.State != "approved" {
		s.cloisterErr = "本设备正在等待组织审批，审批通过后即可打开看板。"
		return
	}
	s.cloisterErr = ""
	s.cloisterOpen = true
	go s.ensureCloisterTab(s.cloisterMember, s.cloisterGeneration)
}

func (s *Shell) ensureCloisterTab(member cloisterMembership, generation uint64) {
	fail := func(message string) {
		s.post(func() {
			if generation == s.cloisterGeneration {
				s.cloisterOpen = false
				s.cloisterErr = message
			}
		})
	}
	if s.NewCloisterView == nil {
		fail(errNoBrowser.Error())
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	value, err := s.App.Sidecars.CloisterBoardSession(ctx, member.Server, member.Device)
	if err != nil || value == "" {
		fail("无法使用组织身份打开看板，请重试或检查连廊插件和服务是否已更新。")
		return
	}
	session := mygo.NewEphemeralSession()
	view, err := s.NewCloisterView(session)
	if err != nil {
		fail(errNoBrowser.Error() + ": " + err.Error())
		return
	}
	target := member.boardURL()
	u, _ := url.Parse(target)
	err = session.Cookies.Set(mygo.Cookie{Name: "cloister_board", Value: value, Domain: u.Hostname(), Path: "/", HTTPOnly: true, Secure: u.Scheme == "https", SameSite: mygo.CookieSameSiteLax})
	if err != nil {
		go view.Destroy()
		fail("无法设置连廊登录状态，请重试。")
		return
	}
	tab := &browserTab{view: view, address: target, url: target}
	s.wireCloisterTab(tab)
	s.post(func() {
		if generation != s.cloisterGeneration {
			go view.Destroy()
			return
		}
		s.cloisterOpen = false
		s.cloisterTab = tab
		s.cloisterUntil = time.Now().Add(11 * time.Hour)
		go view.Page().LoadURL(target)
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
