package shell

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/browser"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/browser/cookieimport"
)

// Bringing sign-ins along from another browser: 导入登录 in the 浏览器
// settings. The user picks a file or a browser, sees which sites it has, and
// confirms. The Agent has no tool for it, and nothing is looked at before.

// cookieImport is the row's own state, under s.mu.
type cookieImport struct {
	seq     int    // of what was picked: an answer to another is dropped
	busy    string // what is going on, "" when nothing is
	listed  bool
	list    []cookieimport.Source
	name    string // of what was picked, "" when nothing is
	source  *cookieimport.Source
	file    cookieimport.Result // of a file: read already
	sites   []cookieimport.Site
	filter  string
	scope   string
	problem string
	result  string
	stop    context.CancelFunc
}

// cookieImportWait is how long the user has to answer the system's question.
const cookieImportWait = 3 * time.Minute

// cookieSeams stand in for the computer's browsers and the pages' cookies in
// tests.
type cookieSeams struct {
	cookieHost *cookieimport.System
	setCookie  func(scope string, c mygo.Cookie) error
	// PickCookies asks for a cookie file, "" when the user picks none.
	PickCookies func() (string, error)
}

func (s *Shell) cookieBrowsers() cookieimport.System {
	if s.cookieHost != nil {
		return *s.cookieHost
	}
	return cookieimport.This()
}

func cookieProblem(err error) string {
	switch {
	case errors.Is(err, cookieimport.ErrFormat):
		return tx("看不懂这个文件，请选择 JSON 或 cookies.txt。")
	case errors.Is(err, cookieimport.ErrBusy):
		return tx("请先完全退出这个浏览器，再试一次。")
	case errors.Is(err, cookieimport.ErrDenied):
		return tx("系统没有同意读取，什么都没有导入。")
	case errors.Is(err, cookieimport.ErrDiskAccess):
		return tx("请在系统设置的“隐私与安全性 > 完全磁盘访问权限”里允许 Alcove，再试一次。")
	case errors.Is(err, cookieimport.ErrLocked):
		return tx("这个浏览器不让其他应用读取登录。请在它里面导出成文件，再从文件导入。")
	case errors.Is(err, cookieimport.ErrNone):
		return tx("里面没有能导入的登录。")
	}
	return tx("读取失败：") + describe(err)
}

// startCookies begins work that ends in an answer, unless something else was
// picked by then. fn runs off the UI thread, what it returns on it.
func (s *Shell) startCookies(busy string, fn func(context.Context) func(*cookieImport)) {
	in := &s.browserUI.cookies
	in.seq++
	in.busy, in.problem, in.result = busy, "", ""
	ctx, cancel := context.WithTimeout(context.Background(), cookieImportWait)
	in.stop = cancel
	seq := in.seq
	go func() {
		defer cancel()
		done := fn(ctx)
		s.post(func() {
			if in.seq == seq {
				in.busy, in.stop = "", nil
				done(in)
			}
		})
	}()
}

func (s *Shell) leaveCookies() {
	in := &s.browserUI.cookies
	if in.stop != nil {
		in.stop()
	}
	*in = cookieImport{seq: in.seq + 1}
}

func (s *Shell) listCookieBrowsers() {
	sys := s.cookieBrowsers()
	s.startCookies(tx("正在查找浏览器"), func(context.Context) func(*cookieImport) {
		list := sys.Installed()
		return func(in *cookieImport) {
			in.listed, in.list = true, list
			if len(list) == 0 {
				in.listed, in.problem = false, tx("没有找到能导入的浏览器。")
			}
		}
	})
}

func (s *Shell) pickCookieBrowser(src cookieimport.Source) {
	sys := s.cookieBrowsers()
	s.startCookies(tx("正在读取"), func(ctx context.Context) func(*cookieImport) {
		sites, err := sys.Sites(ctx, src)
		return func(in *cookieImport) {
			if err != nil {
				in.problem = cookieProblem(err)
				return
			}
			in.name, in.source, in.sites = src.Name(), &src, sites
		}
	})
}

func (s *Shell) pickCookieFile() {
	pick := s.PickCookies
	s.startCookies(tx("正在读取"), func(context.Context) func(*cookieImport) {
		path, err := pick()
		var r cookieimport.Result
		if err == nil && path != "" {
			r, err = cookieimport.File(path, time.Now())
		}
		return func(in *cookieImport) {
			switch {
			case err != nil:
				in.problem = cookieProblem(err)
			case path == "":
			case len(r.Cookies) == 0:
				in.problem = cookieProblem(cookieimport.ErrNone)
			default:
				in.name, in.source, in.file, in.sites = filepath.Base(path), nil, r, cookieimport.Sites(r.Cookies)
			}
		}
	})
}

// importCookies gives the profile picked the cookies of the sites typed.
func (s *Shell) importCookies() {
	in := &s.browserUI.cookies
	sites, scope, src, file := cookieimport.SiteList(in.filter), in.scope, in.source, in.file
	sys, set := s.cookieBrowsers(), s.setCookie
	if set == nil {
		set = func(scope string, c mygo.Cookie) error {
			return mygo.NewSession(browser.ProfileID(scope)).Cookies.Set(c)
		}
	}
	s.startCookies(tx("正在导入"), func(ctx context.Context) func(*cookieImport) {
		r := file
		var err error
		if src != nil {
			r, err = sys.Read(ctx, *src, sites)
		}
		if err == nil {
			err = ctx.Err()
		}
		done, skipped := 0, r.Skipped+r.Locked
		if err == nil {
			for _, c := range r.Cookies {
				if !cookieimport.Wanted(c.Domain, sites) {
					continue
				}
				if ctx.Err() != nil {
					break
				}
				if set(scope, mygo.Cookie{Name: c.Name, Value: c.Value, Domain: c.Domain, Path: c.Path, Expires: c.Expires,
					Secure: c.Secure, HTTPOnly: c.HTTPOnly, SameSite: mygo.CookieSameSite(c.SameSite)}) != nil {
					skipped++
					continue
				}
				done++
			}
		}
		return func(in *cookieImport) {
			if err != nil {
				in.problem = cookieProblem(err)
				return
			}
			*in = cookieImport{seq: in.seq}
			if done == 0 {
				in.problem = cookieProblem(cookieimport.ErrNone)
				return
			}
			in.result = fmt.Sprintf(tx("已导入 %d 条。重新加载网页就能用上。"), done)
			if skipped > 0 {
				in.result += fmt.Sprintf(tx("另有 %d 条已过期或不能带走。"), skipped)
			}
		}
	})
}

// chosenSites counts what the filter leaves of the sites.
func (in *cookieImport) chosenSites() (sites, cookies int) {
	want := cookieimport.SiteList(in.filter)
	for _, site := range in.sites {
		if cookieimport.Wanted(site.Domain, want) {
			sites, cookies = sites+1, cookies+site.Count
		}
	}
	return sites, cookies
}

func (s *Shell) cookieImportRow(c *ui.Context, pal *palette) {
	in := &s.browserUI.cookies
	muted := func(text string) { ui.Text(c, text).FontSize(12).TextColor(c.Theme().TextMuted) }
	prefRow(c, pal, tx("导入登录"), tx("把别的浏览器里的登录带过来。只能由你在这里导入，Agent 不能。"), func() {
		ui.Column(c).Gap(8).Grow(1).MinWidth(0).Children(func() {
			switch {
			case in.busy != "":
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Spinner(c).Size(16, 16)
					muted(in.busy)
					ui.Spacer(c)
					if smallButton(c, btnGhost, tx("取消")).Label(tx("取消导入")).Clicked() {
						s.leaveCookies()
					}
				})
			case in.name != "":
				s.cookieImportConfirm(c, pal, in, muted)
			case in.listed:
				for i, src := range in.list {
					ui.Row(c).Key(fmt.Sprintf("cookie-source:%d", i)).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, src.Name()).FontSize(13).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						if smallButton(c, btnSecondary, tx("选择")).Label(tx("选择") + " " + src.Name()).Clicked() {
							s.pickCookieBrowser(src)
						}
					})
				}
				ui.Row(c).Children(func() {
					if smallButton(c, btnGhost, tx("取消")).Label(tx("取消导入")).Clicked() {
						s.leaveCookies()
					}
				})
			default:
				ui.Row(c).Gap(8).Children(func() {
					if smallButton(c, btnSecondary, tx("从浏览器…")).Label(tx("从浏览器导入登录")).Clicked() {
						s.listCookieBrowsers()
					}
					if s.PickCookies != nil && smallButton(c, btnSecondary, tx("从文件…")).Label(tx("从文件导入登录")).Clicked() {
						s.pickCookieFile()
					}
				})
			}
			if in.problem != "" {
				ui.Text(c, in.problem).FontSize(12).TextColor(c.Theme().Danger)
			}
			if in.result != "" {
				muted(in.result)
			}
		})
	})
}

func (s *Shell) cookieImportConfirm(c *ui.Context, pal *palette, in *cookieImport, muted func(string)) {
	ui.Text(c, in.name).FontSize(13).FontWeight(600).SingleLine().Ellipsis("…")
	textField(c, pal, &in.filter, btnS, true).Label(tx("只导入这些网站")).Placeholder(tx("只导入这些网站，留空是全部")).MinWidth(0)
	sites, cookies := in.chosenSites()
	if sites == 0 {
		muted(tx("没有符合的网站"))
	} else {
		var names []string
		want := cookieimport.SiteList(in.filter)
		for _, site := range in.sites {
			if cookieimport.Wanted(site.Domain, want) && len(names) < 5 {
				names = append(names, site.Domain)
			}
		}
		text := strings.Join(names, "、")
		if sites > len(names) {
			text += "…"
		}
		muted(fmt.Sprintf(tx("%d 个网站，共 %d 条："), sites, cookies) + text)
	}
	scopes := s.webScopes()
	target := scopes[0]
	for _, p := range scopes {
		if p.scope == in.scope {
			target = p
		}
	}
	in.scope = target.scope
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		muted(tx("导入到"))
		settingMenu(c, tx("导入到"), target.name, func(m *ui.Menu) {
			for _, p := range scopes {
				if m.Item(p.name).Radio(p.scope == in.scope).Chosen() {
					in.scope = p.scope
				}
			}
		})
	})
	if in.scope == "" {
		muted(tx("Agent 操作网页时也会用到共享配置档里的登录。"))
	}
	if in.source != nil && runtime.GOOS == "darwin" && in.source.Browser != "Safari" && in.source.Browser != "Firefox" {
		muted(tx("系统可能会弹窗问你是否允许读取。"))
	}
	ui.Row(c).Gap(8).Children(func() {
		if smallButton(c, btnGhost, tx("取消")).Label(tx("取消导入")).Clicked() {
			s.leaveCookies()
		}
		if smallUsableButton(c, btnPrimary, tx("导入"), sites > 0).Label(tx("确认导入登录")).Clicked() && sites > 0 {
			s.importCookies()
		}
	})
}
