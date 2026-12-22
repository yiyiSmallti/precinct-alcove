package shell

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

type distribution struct {
	title, note, problem, query string
	busy, login, catalog        bool
	cancel                      context.CancelFunc
	picked                      map[int]bool
	mcp                         []app.AgentMCP
	move, reviewing             bool // importing: take the servers out of the clients; ask once more
	service                     string
	skills                      []app.AgentSkill
	targets                     []app.AgentTarget
	repo                        string
	bundles                     []*app.SkillBundle
	review                      *app.SkillBundle
	update                      *app.AgentSkill
	updates                     map[string]*app.SkillBundle // by skill directory
	removing                    string                      // the skill directory whose removal awaits a second click
}

func newDistribution(title string) *distribution {
	return &distribution{title: title, picked: map[int]bool{}}
}

func distributionHint(c *ui.Context, text string) {
	if text != "" {
		ui.Text(c, text).FontSize(12).TextColor(c.Theme().TextMuted).LineHeight(1.5).Selectable()
	}
}

func (d *distribution) dialog(c *ui.Context, pal *palette, body, footer, closeDialog func()) {
	open := true
	ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.28)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		panel.Key("distribution:"+d.title).Width(600).MaxWidthPercent(92).MaxHeightPercent(86).Radius(14).Background(pal.content).Border(1, pal.hairline).Shadow(0, 24, 60, -12, black.Alpha(0.3)).Clip().Label(tx(d.title))
		ui.Row(c).Padding(16, 20, 12).Gap(8).AlignItems(ui.Center).Children(func() {
			heading(c, tx(d.title), headingCard)
			if d.busy {
				ui.Spinner(c)
			}
		})
		ui.Scroll(c).Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(0, 20, 12).Gap(12).Children(func() {
				if d.problem != "" {
					errorNote(c, d.problem)
				}
				distributionHint(c, d.note)
				if !d.busy {
					body()
				}
			})
		})
		ui.Row(c).Gap(8).Padding(12, 20).Justify(ui.End).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
			if d.cancel != nil {
				if button(c, btnSecondary, tx("取消")).Clicked() {
					d.cancel()
				}
			} else if !d.busy {
				if button(c, btnSecondary, tx("关闭")).Clicked() {
					open = false
				}
				footer()
			}
		})
	})
	if !open && !d.busy {
		closeDialog()
	}
}

func (d *distribution) choice(c *ui.Context, pal *palette, i int, label, detail, problem string) {
	row := ui.Row(c).Key(fmt.Sprintf("target-%d", i)).Gap(12).AlignItems(ui.Center).Radius(radL).Padding(4, 8)
	if problem == "" {
		row.Cursor(ui.CursorPointer)
		if d.picked[i] {
			row.Background(pal.selected)
		} else if row.Hovered() {
			row.Background(pal.hover)
		}
	}
	row.Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
			ui.Text(c, label).FontSize(13).FontWeight(500)
			distributionHint(c, detail)
			if problem != "" {
				errorNote(c, problem)
			}
		})
		if problem == "" {
			on := d.picked[i]
			toggle(c, &on).Label(fmt.Sprintf(tx("选择 %s"), label))
			if row.Clicked() {
				on = !d.picked[i]
			}
			if on {
				d.picked[i] = true
			} else {
				delete(d.picked, i)
			}
		}
	})
}

func (d *distribution) match(text string) bool {
	return strings.Contains(strings.ToLower(text), strings.ToLower(strings.TrimSpace(d.query)))
}

func (s *Shell) openAgentMCP(name string) {
	d := newDistribution("从其他客户端导入")
	d.service = name
	if name != "" {
		d.title = fmt.Sprintf(tx("分发或撤回 · %s"), name)
	}
	s.mcp.distribution = d
	s.scanAgentMCP(d, "")
}

func (s *Shell) scanAgentMCP(d *distribution, note string) {
	d.busy, d.reviewing, d.note, d.problem = true, false, note, ""
	wsID := s.curWS
	if d.service != "" || s.isRemote() || s.find(wsID) == nil {
		wsID = "" // no files of a project to look at
	}
	go func() {
		rows, err := s.App.ScanAgentMCP(d.service)
		if err == nil && wsID != "" {
			var project []app.AgentMCP
			project, err = s.App.ScanProjectMCP(wsID)
			rows = append(project, rows...)
		}
		s.post(func() {
			d.mcp, d.busy, d.picked = rows, false, map[int]bool{}
			if err != nil {
				d.problem = tx(err.Error())
			}
		})
	}()
}

func (s *Shell) mcpDistribution(c *ui.Context, pal *palette) {
	d := s.mcp.distribution
	if d == nil {
		return
	}
	if d.login {
		d.dialog(c, pal, func() {}, func() {}, func() { s.mcp.distribution = nil })
		return
	}
	if d.catalog {
		s.mcpCatalog(c, pal, d)
		return
	}
	if d.reviewing {
		s.mcpImportReview(c, pal, d)
		return
	}
	importing := d.service == ""
	d.dialog(c, pal, func() {
		if importing {
			s.mcpImportHead(c, pal, d)
			ui.SearchField(c, &d.query).Label(tx("搜索客户端或服务")).Placeholder(tx("搜索客户端或服务"))
		} else {
			distributionHint(c, tx("勾选要执行的操作。写入和撤回前，会在原文件旁备份已有配置。客户端通过本机 Alcove 连接，独立于工作区开关。"))
		}
		if len(d.mcp) == 0 {
			distributionHint(c, tx("没有发现可导入的服务。"))
		}
		for i, row := range d.mcp {
			label := row.Target.Name
			detail := row.Target.Config
			if importing {
				label = mcpImportLabel(row)
				if !d.match(label) {
					continue
				}
				detail = mcpImportDetail(row)
			} else if row.Stale {
				label += tx(" · Alcove 已移动，勾选修复")
			} else if row.Published {
				label += tx(" · 已分发，勾选撤回")
			} else {
				label += tx(" · 写入")
			}
			d.choice(c, pal, i, label, detail, row.Problem)
		}
	}, func() {
		if button(c, btnSecondary, tx("重新扫描")).Clicked() {
			s.scanAgentMCP(d, "")
		}
		label := tx("确认修改配置")
		if importing {
			label = tx("确认导入")
			if d.needsReview() {
				label = tx("查看并导入")
			}
		}
		if usableButton(c, btnPrimary, fmt.Sprintf(tx("%s（%d）"), label, len(d.picked)), len(d.picked) > 0).Clicked() && len(d.picked) > 0 && !d.busy {
			selected := d.selected()
			if importing && d.needsReview() {
				d.reviewing, d.problem, d.note = true, "", ""
				return
			}
			d.busy, d.problem, d.note = true, "", ""
			go func() {
				var report []string
				last := ""
				for _, r := range selected {
					var msg string
					if importing {
						var name string
						if name, msg = s.importAgentMCP(r, false); name != "" {
							last = name
						}
					} else {
						path, err := s.App.PublishAgentMCP(r)
						if err != nil {
							msg = tx(err.Error())
						} else {
							msg = tx("已写入")
							if r.Stale {
								msg = tx("已修复")
							}
							if r.Published {
								msg = tx("已撤回")
							}
							if path != "" {
								msg += tx(" · 备份在 ") + path
							}
						}
					}
					report = append(report, r.Target.Name+" · "+msg)
				}
				s.post(func() {
					if last != "" {
						s.mcp.sel = last
					}
					s.refreshMCP()
					s.scanAgentMCP(d, strings.Join(report, "\n"))
				})
			}()
		}
	}, func() { s.mcp.distribution = nil })
}

func (s *Shell) distributionActions(c *ui.Context, pal *palette, v app.MCPServer) {
	if v.Plugin != "" {
		return
	}
	ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
		if smallButton(c, btnSecondary, tx("分发或撤回")).Clicked() {
			s.openAgentMCP(v.Name)
		}
		if v.Type != app.MCPHTTP {
			return
		}
		if v.OAuth {
			tag(c, pal, tx("已授权"))
		}
		if smallButton(c, btnSecondary, tx("浏览器登录")).Clicked() {
			s.loginMCP(v, false)
		}
		if v.OAuth && smallButton(c, btnGhost, tx("退出登录")).Clicked() {
			s.loginMCP(v, true)
		}
	})
}

func (s *Shell) loginMCP(v app.MCPServer, logout bool) {
	d := newDistribution(fmt.Sprintf(tx("登录 %s"), v.Name))
	d.login = true
	d.note = tx("请在浏览器中核对服务地址并授权。\n") + v.URL
	var open func(string) error = mygo.Shell.OpenExternal
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	d.cancel = cancel
	if logout {
		open = nil
		d.cancel = nil
		d.title = tx("退出登录")
		d.note = v.Name
	}
	d.busy = true
	s.mcp.distribution = d
	go func() {
		defer cancel()
		err := s.App.MCPLogin(ctx, v, open)
		s.post(func() {
			d.cancel, d.busy, d.note = nil, false, ""
			if err != nil {
				d.problem = tx(err.Error())
				return
			}
			s.mcp.distribution = nil
			delete(s.mcp.results, v.Name)
			s.refreshMCP()
		})
	}()
}

func (s *Shell) openMCPCatalog() {
	s.mcp.form = nil
	s.mcp.distribution = newDistribution("常用服务")
	s.mcp.distribution.catalog = true
}

func (s *Shell) mcpCatalog(c *ui.Context, pal *palette, d *distribution) {
	d.dialog(c, pal, func() {
		distributionHint(c, tx("这些都是服务商自己提供的远程服务。添加后会打开浏览器登录，登录凭据存进系统凭据库。"))
		ui.SearchField(c, &d.query).Label(tx("搜索常用服务")).Placeholder(tx("搜索常用服务"))
		category, shown := "", 0
		for _, item := range app.MCPCatalog {
			if !d.match(item.Title + " " + tx(item.Line) + " " + tx(item.Category)) {
				continue
			}
			shown++
			if item.Category != category {
				category = item.Category
				sectionLabel(c, tx(category))
			}
			ui.Row(c).Key("catalog-"+item.Name).Gap(12).Padding(4, 8).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
					ui.Text(c, item.Title).FontSize(13).FontWeight(500)
					distributionHint(c, tx(item.Line))
				})
				s.catalogAction(c, pal, d, item)
			})
		}
		if shown == 0 {
			distributionHint(c, tx("没有找到相符的服务，可以手动填写地址。"))
		}
	}, func() {
		if button(c, btnSecondary, tx("手动填写")).Clicked() {
			s.mcp.distribution = nil
			s.openMCPForm(nil)
		}
	}, func() { s.mcp.distribution = nil })
}

func (s *Shell) catalogAction(c *ui.Context, pal *palette, d *distribution, item app.MCPCatalogEntry) {
	if s.hasMCPServer(item.Name) {
		tag(c, pal, tx("已添加"))
		return
	}
	label := tx("添加")
	if item.Login {
		label = tx("添加并登录")
	}
	b := smallButton(c, btnSecondary, label).Label(label + " " + item.Title)
	if len(item.Sites) == 0 && !item.Hosted {
		if b.Clicked() {
			s.addFromCatalog(d, item, item.URL)
		}
		return
	}
	b.PopoverMenuButton(func(m *ui.Menu) {
		for _, site := range item.Sites {
			if m.Item(tx(site.Name)).Chosen() {
				s.addFromCatalog(d, item, site.URL)
			}
		}
		if item.Hosted {
			if m.Item(tx("官方站点")).Chosen() {
				s.addFromCatalog(d, item, item.URL)
			}
			if m.Item(tx("自建地址…")).Chosen() {
				s.mcp.distribution = nil
				s.mcp.form = &mcpForm{name: item.Name, typ: 1, url: strings.Replace(item.URL, "gitlab.com", "gitlab.example.com", 1)}
			}
		}
	})
}

func (s *Shell) addFromCatalog(d *distribution, item app.MCPCatalogEntry, url string) {
	if item.Header != "" { // needs a token first
		s.mcp.distribution = nil
		s.mcp.form = &mcpForm{name: item.Name, typ: 1, url: url, headers: []mcpVarRow{{key: item.Header, value: "Bearer ", secret: true}}}
		return
	}
	d.busy, d.problem = true, ""
	v := app.MCPServer{Name: item.Name, Type: app.MCPHTTP, URL: url}
	go func() {
		err := s.App.AddMCPServer(v)
		s.post(func() {
			d.busy = false
			if err != nil {
				d.problem = tx(err.Error())
				return
			}
			s.mcp.sel = v.Name
			s.refreshMCP()
			if item.Login {
				s.loginMCP(v, false)
				return
			}
			s.mcp.distribution = nil
			s.testMCP(v)
		})
	}()
}

// testAllMCP checks every server that is on, a few at a time.
func (s *Shell) testAllMCP() {
	st := &s.mcp
	if st.testing == nil {
		st.testing = map[string]bool{}
	}
	var due []app.MCPServer
	for _, v := range st.list {
		if v.Enabled && !st.testing[mcpServerKey(v)] {
			st.testing[mcpServerKey(v)] = true
			due = append(due, v)
		}
	}
	wsID := s.curWS
	queue := make(chan app.MCPServer, len(due))
	for _, v := range due {
		queue <- v
	}
	close(queue)
	for range min(4, len(due)) {
		go func() {
			for v := range queue {
				res := s.App.TestMCPServer(context.Background(), wsID, v.Plugin, v.Name)
				s.post(func() {
					delete(st.testing, mcpServerKey(v))
					if st.results == nil {
						st.results = map[string]app.MCPTest{}
					}
					st.results[mcpServerKey(v)] = res
				})
			}
		}()
	}
}
