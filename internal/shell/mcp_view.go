package shell

// The 「MCP」 page: the servers the plugins here declare and the ones the
// user adds, one of them open beside the list. A server reaches a task
// through ALCOVE_MCP_CONFIG, written for each launch, so a change on this
// page is in effect from the next task on; a running task keeps the servers
// it started with. Values that look like credentials are kept in the system
// credential store, never in mcp.json, and are shown masked.

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

const pageMCP = "mcp"

// mcpState is the MCP page's own state.
type mcpState struct {
	distribution *distribution
	computer     *computerDialog

	list    []app.MCPServer
	loaded  bool
	loading bool
	err     string

	query string // the search field
	sel   string // the server shown, by mcpServerKey

	results map[string]app.MCPTest // by server key, the last test of each
	testing map[string]bool

	form     *mcpForm
	pasting  bool
	paste    string
	pasteErr string
	confirm  string // the server whose delete waits for a second click
}

// mcpForm is a server being added or changed.
type mcpForm struct {
	name    string
	typ     int // 0: stdio, 1: HTTP
	command string
	args    string // one per line
	url     string
	env     []mcpVarRow
	headers []mcpVarRow
	editing string // the server being changed, "" for a new one
	busy    bool
	err     string
}

// mcpVarRow is one environment variable or header in the form; a secret's
// value is never shown, only replaced.
type mcpVarRow struct {
	key    string
	value  string
	secret bool
	kept   bool // a secret already kept: an empty value leaves it be
}

// mcpServerKey names a server for the page's own bookkeeping.
func mcpServerKey(v app.MCPServer) string {
	if v.Plugin == "" {
		return v.Name
	}
	return v.Plugin + "|" + v.Name
}

// openMCP shows the MCP page.
func (s *Shell) openMCP() {
	s.page = pageMCP
	s.ensureMCP()
}

// ensureMCP reads the servers once per visit and after a change.
func (s *Shell) ensureMCP() {
	if s.mcp.loaded || s.mcp.loading {
		return
	}
	s.loadMCP()
}

func (s *Shell) loadMCP() {
	if s.App == nil || s.mcp.loading {
		return
	}
	s.mcp.loading = true
	wsID := s.curWS
	go func() {
		list, err := s.App.MCPServers(wsID)
		s.post(func() {
			s.mcp.loading, s.mcp.loaded = false, true
			if err != nil {
				s.mcp.err = tx("MCP 服务没读出来：") + describe(err)
				return
			}
			s.mcp.err = ""
			s.mcp.list = list
			if s.mcp.sel != "" && !s.hasMCPServer(s.mcp.sel) {
				s.mcp.sel = ""
			}
		})
	}()
}

func (s *Shell) refreshMCP() {
	s.mcp.loaded, s.mcp.loading = false, false
	s.loadMCP()
}

// hasMCPServer reports whether the server of key is in the list just read.
func (s *Shell) hasMCPServer(key string) bool {
	for _, v := range s.mcp.list {
		if mcpServerKey(v) == key {
			return true
		}
	}
	return false
}

// mcpView is the page: the list at the left, the chosen server's connection
// at the right.
func (s *Shell) mcpView(c *ui.Context, pal *palette) {
	s.ensureMCP()
	st := &s.mcp
	pageHeader(c, pal, head{mark: func() { headIcon(c, icPlug) }, title: "MCP", actions: func() {
		title, openComputer := s.computerAction()
		if len(st.list) > 0 || openComputer != nil {
			iconButton(c, pal, icMore, tx("更多操作"), false).PopoverMenuButton(func(m *ui.Menu) {
				if len(st.list) > 0 && m.Item(tx("全部测试")).Disabled(len(st.testing) > 0).Chosen() {
					s.testAllMCP()
				}
				if openComputer != nil && m.Item(title).Chosen() {
					openComputer()
				}
			})
		}
		menuButton(c, pal, "mcp-import", tx("导入"), tx("导入 MCP 服务"), func(m *ui.Menu) {
			if m.Item(tx("从客户端导入")).Chosen() {
				s.openAgentMCP("")
			}
			if m.Item(tx("粘贴配置")).Chosen() {
				st.pasting, st.paste, st.pasteErr = true, "", ""
			}
		})
		if button(c, btnPrimary, tx("添加")).Clicked() {
			s.openMCPForm(nil)
		}
	}})
	ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		s.mcpList(c, pal)
		s.mcpDetail(c, pal)
	})
	s.mcpFormDialog(c, pal)
	s.mcpPasteDialog(c, pal)
	s.mcpDistribution(c, pal)
	s.computerPanel(c, pal)
}

// mcpList is the left column: the servers by who declared them, searched.
func (s *Shell) mcpList(c *ui.Context, pal *palette) {
	t := c.Theme()
	st := &s.mcp
	q := strings.ToLower(strings.TrimSpace(st.query))
	shown := make([]app.MCPServer, 0, len(st.list))
	for _, v := range st.list {
		if q != "" && !strings.Contains(strings.ToLower(v.Name+" "+v.Plugin), q) {
			continue
		}
		shown = append(shown, v)
	}
	ui.Column(c).Width(320).Shrink(0).BorderWidth(0, 1, 0, 0).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Padding(8, 12, 8).Children(func() {
			ui.SearchField(c, &st.query).Label(tx("搜索服务")).Placeholder(tx("搜索服务")).Grow(1)
		})
		if st.err != "" {
			ui.Row(c).Padding(4, 12).Children(func() { errorNote(c, st.err) })
			return
		}
		if st.loading && !st.loaded {
			ui.Row(c).Padding(12, 12).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Spinner(c)
				ui.Text(c, tx("正在读取服务…")).FontSize(12.5).TextColor(t.TextMuted)
			})
			return
		}
		if len(shown) == 0 {
			ui.Column(c).Padding(20, 16).Gap(4).Children(func() {
				title := tx("还没有 MCP 服务")
				if q != "" {
					title = tx("没有找到「") + strings.TrimSpace(st.query) + tx("」")
				}
				ui.Text(c, title).FontSize(13).TextColor(t.TextMuted)
				ui.Text(c, tx("MCP 服务给任务里加工具：自己加一个，或粘一段 mcpServers 配置进来。")).FontSize(12).TextColor(pal.subtle).LineHeight(1.5)
			})
			return
		}
		ui.Scroll(c).Grow(1).Children(func() {
			ui.Column(c).Padding(4, 8, 12).Gap(1).Children(func() {
				group := "\x00"
				for _, v := range shown {
					g := "我添加的"
					if v.Plugin != "" {
						g = "插件声明的"
					}
					if g != group {
						sectionLabel(c, tx(g)+" · "+fmt.Sprint(countMCPGroup(shown, g)))
						group = g
					}
					if s.mcpRow(c, pal, v, st.sel == mcpServerKey(v)) {
						st.sel = mcpServerKey(v)
					}
				}
			})
		})
	})
}

// countMCPGroup is how many of shown are of group.
func countMCPGroup(shown []app.MCPServer, group string) int {
	n := 0
	for _, v := range shown {
		if (v.Plugin != "") == (group != "我添加的") {
			n++
		}
	}
	return n
}

// mcpRow is one server in the list: its state, its name, what it is; it
// reports a click.
func (s *Shell) mcpRow(c *ui.Context, pal *palette, v app.MCPServer, sel bool) bool {
	t := c.Theme()
	st := &s.mcp
	key := mcpServerKey(v)
	res, tried := st.results[key]
	r := ui.Row(c).Key("mcp:"+key).Height(46).Padding(4, 8).Gap(8).AlignItems(ui.Center).Radius(radL).Cursor(ui.CursorPointer).Focusable().Label(v.Name).Transition(fade)
	if sel {
		r.Background(pal.selected)
	} else if r.Hovered() {
		r.Background(pal.hover)
	}
	r.Children(func() {
		ui.Row(c).Width(14).Shrink(0).Justify(ui.Center).Children(func() {
			switch {
			case st.testing[key]:
				ui.Spinner(c).Size(11, 11)
			case tried && res.OK:
				stateMark(c, pal, markDone)
			case tried:
				stateMark(c, pal, markFail)
			case !v.Enabled:
				stateMark(c, pal, markRest)
			default:
				dot(c, pal.subtle)
			}
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Text(c, v.Name).FontSize(13).FontWeight(500).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				if v.Plugin != "" {
					tag(c, pal, tx("只读"))
				}
			})
			ui.Text(c, mcpSubtitle(v, res, tried, st.testing[key])).FontSize(11.5).TextColor(pal.subtle).SingleLine().Ellipsis("…")
		})
		if !v.Enabled {
			tag(c, pal, tx("停用"))
		} else if tried && !res.OK {
			ui.Text(c, tx("出错")).FontSize(11).TextColor(t.Danger).Shrink(0)
		}
	})
	return r.Clicked()
}

// mcpSubtitle is a row's second line: what it is, and how it went.
func mcpSubtitle(v app.MCPServer, res app.MCPTest, tried, testing bool) string {
	kind := "stdio"
	if v.Type == app.MCPHTTP {
		kind = "HTTP"
	}
	if v.Plugin != "" {
		kind = knownPluginTitle(v.Plugin) + " · " + kind
	}
	switch {
	case testing:
		return kind + tx(" · 正在连接…")
	case tried && res.OK:
		return kind + " · " + txn("%d 个工具", len(res.Tools))
	case tried:
		return kind + tx(" · 出错：") + clipText(res.Reason, 40)
	}
	return kind
}

func clipText(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// mcpDetail is the right column: the chosen server's connection, its secrets
// masked, and its tools.
func (s *Shell) mcpDetail(c *ui.Context, pal *palette) {
	t := c.Theme()
	st := &s.mcp
	var v *app.MCPServer
	for i := range st.list {
		if mcpServerKey(st.list[i]) == st.sel {
			v = &st.list[i]
		}
	}
	if v == nil {
		emptyPage(c, icPlug, t.Accent, tx("选一个 MCP 服务"), fmt.Sprintf(tx("左边列出插件声明的和你在「%s」里加的服务；点开一个可以测试连接、改它，或停用它。"), s.curWorkspaceName()), func() {
			if button(c, btnSecondary, tx("添加服务")).Clicked() {
				s.openMCPForm(nil)
			}
		})
		return
	}
	res, tried := st.results[mcpServerKey(*v)]
	ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
		s.mcpHeader(c, pal, *v)
		ui.Scroll(c).Grow(1).Children(func() {
			ui.Column(c).Padding(20, 24, 40).MaxWidth(colW).Gap(16).Children(func() {
				s.distributionActions(c, pal, *v)
				// How it went the last time it was tried.
				ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
					switch {
					case st.testing[mcpServerKey(*v)]:
						ui.Spinner(c)
						ui.Text(c, tx("正在连接…")).FontSize(12.5).TextColor(t.TextMuted)
					case tried && res.OK:
						ui.Text(c, tx("已连接")).FontSize(12.5).FontWeight(500).TextColor(tagInk(t, pal, pal.done))
						ui.Text(c, txn("· %d 个工具", len(res.Tools))).FontSize(12.5).TextColor(t.TextMuted)
					case tried:
						ui.Text(c, tx("出错")).FontSize(12.5).FontWeight(500).TextColor(t.Danger)
						ui.Text(c, "· "+res.Reason).FontSize(12.5).TextColor(t.TextMuted).Shrink(1).MinWidth(0)
					default:
						ui.Text(c, tx("还没试过：点「测试连接」起一次服务，看它列出哪些工具。")).FontSize(12.5).TextColor(t.TextMuted)
					}
				})
				settingsGroup(c, pal, tx("连接"), func() {
					mcpInfoRow(c, pal, tx("类型"), map[bool]string{true: "HTTP", false: "stdio"}[v.Type == app.MCPHTTP])
					if v.Plugin != "" {
						mcpInfoRow(c, pal, tx("声明它的插件"), s.packageTitle(v.Plugin))
					} else if v.Type == app.MCPHTTP {
						mcpInfoRow(c, pal, tx("地址"), v.URL)
					} else {
						line := v.Command
						if len(v.Args) > 0 {
							line += " " + strings.Join(v.Args, " ")
						}
						mcpInfoRow(c, pal, tx("命令"), line)
					}
					for _, kv := range v.Env {
						s.mcpVarLine(c, pal, kv)
					}
					for _, kv := range v.Headers {
						s.mcpVarLine(c, pal, kv)
					}
					ui.Row(c).Padding(pal.rowPadV, 16).Gap(24).AlignItems(ui.Center).Children(func() {
						on := v.Enabled
						ui.Text(c, tx("启用的工作区")).FontSize(13).Width(180).Shrink(0)
						toggle(c, &on).Label(fmt.Sprintf(tx("在%s里启用 %s"), s.curWorkspaceName(), v.Name))
						ui.Text(c, s.curWorkspaceName()).FontSize(13).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						if on != v.Enabled {
							s.setMCPEnabled(*v, on)
						}
					})
				})
				settingsGroup(c, pal, mcpToolsTitle(*v, res, tried, st.testing[mcpServerKey(*v)]), func() {
					if !tried || !res.OK || len(res.Tools) == 0 {
						ui.Row(c).Padding(12, 16).Children(func() {
							ui.Text(c, tx("测试连接后这里列出这个服务给任务的工具。")).FontSize(12.5).TextColor(t.TextMuted)
						})
						return
					}
					ui.Row(c).Padding(12, 16).Gap(4).Wrap().Children(func() {
						for i, name := range res.Tools {
							if i >= 20 {
								ui.Text(c, txn("另 %d 个", len(res.Tools)-i)).FontSize(11.5).TextColor(pal.subtle)
								break
							}
							ui.Text(c, name).FontSize(11.5).Font(pal.mono).TextColor(t.TextMuted).Padding(2, 8).Radius(radS).Border(1, pal.hairline)
						}
					})
				})
				if v.Plugin != "" {
					ui.Text(c, tx("这个服务由插件声明，内容跟随插件；可以停用，不能在这里改。")).FontSize(12).TextColor(pal.subtle).LineHeight(1.5)
				}
			})
		})
	})
}

// mcpToolsTitle is the tools group's title, with what is known of them.
func mcpToolsTitle(v app.MCPServer, res app.MCPTest, tried, testing bool) string {
	if testing || !tried || !res.OK {
		return tx("工具")
	}
	return txn("工具 · %d", len(res.Tools))
}

// mcpInfoRow is one line of the connection card: a label and its value, the
// value in the code font when it is a command or an address.
func mcpInfoRow(c *ui.Context, pal *palette, label, value string) {
	t := c.Theme()
	mono := strings.HasPrefix(value, "http") || strings.Contains(value, " ") || strings.HasPrefix(value, "/")
	ui.Row(c).Padding(12, 16).Gap(24).AlignItems(ui.Start).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Column(c).Width(180).Shrink(0).Padding(2, 0, 0).Children(func() {
			ui.Text(c, label).FontSize(13)
		})
		txt := ui.Text(c, value).FontSize(12.5).Selectable().Grow(1).MinWidth(0)
		if mono {
			txt.Font(pal.mono).FontSize(12)
		} else {
			txt.TextColor(t.Text)
		}
	})
}

// mcpVarLine is one environment variable or header of the connection card:
// a secret's value is masked, with where it is kept beside it.
func (s *Shell) mcpVarLine(c *ui.Context, pal *palette, kv app.MCPVar) {
	t := c.Theme()
	ui.Row(c).Padding(12, 16).Gap(24).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Column(c).Width(180).Shrink(0).Children(func() {
			ui.Text(c, kv.Key).FontSize(13).SingleLine().Ellipsis("…")
		})
		if kv.Secret {
			ui.Text(c, "••••••••").FontSize(12.5).Font(pal.mono).TextColor(t.TextMuted).Shrink(0)
			ui.Text(c, tx("在钥匙串")).FontSize(11.5).TextColor(pal.subtle).Grow(1)
			return
		}
		ui.Text(c, kv.Value).FontSize(12.5).Font(pal.mono).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Selectable()
	})
}

// mcpHeader is the server's name and what can be done with it.
func (s *Shell) mcpHeader(c *ui.Context, pal *palette, v app.MCPServer) {
	st := &s.mcp
	crumb := tx("我添加的 · ") + s.curWorkspaceName()
	if v.Plugin != "" {
		crumb = tx("插件声明的 · ") + s.packageTitle(v.Plugin)
	}
	ui.Column(c).Shrink(0).Gap(8).Padding(20, 24, 12).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				ui.Text(c, crumb).FontSize(11.5).TextColor(pal.subtle)
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					heading(c, v.Name, headingDetail)
					tag(c, pal, map[bool]string{true: "HTTP", false: "stdio"}[v.Type == app.MCPHTTP])
					if !v.Enabled {
						tag(c, pal, tx("已停用"))
					}
				})
			})
			ui.Row(c).Gap(8).Shrink(0).AlignItems(ui.Center).Children(func() {
				key := mcpServerKey(v)
				if smallUsableButton(c, btnSecondary, tx("测试连接"), !st.testing[key]).Label(tx("测试 ")+v.Name).Clicked() && !st.testing[key] {
					s.testMCP(v)
				}
				if v.Plugin == "" {
					if smallButton(c, btnSecondary, tx("编辑")).Label(tx("编辑 ") + v.Name).Clicked() {
						s.openMCPForm(&v)
					}
					s.mcpMoreMenu(c, pal, v)
				}
			})
		})
	})
}

// curWorkspaceName is the workspace the pages speak of: 技能 scope, MCP
// servers turned on or off, and what a change takes effect for.
func (s *Shell) curWorkspaceName() string {
	if w := s.find(s.curWS); w != nil {
		return s.wsName(*w)
	}
	return tx("当前工作区")
}

// mcpMoreMenu is 更多: 删除, asking once more before the server goes.
func (s *Shell) mcpMoreMenu(c *ui.Context, pal *palette, v app.MCPServer) {
	st := &s.mcp
	if st.confirm == v.Name {
		if smallButton(c, btnSecondary, tx("不删")).Clicked() {
			st.confirm = ""
		}
		if smallButton(c, btnDanger, tx("确认删除")).Label(tx("确认删除服务 ") + v.Name).Clicked() {
			st.confirm = ""
			s.deleteMCP(v)
		}
		return
	}
	iconButton(c, pal, icMore, tx("更多"), false).PopoverMenuButton(func(m *ui.Menu) {
		if m.Item(tx("删除服务…")).Chosen() {
			st.confirm = v.Name
		}
	})
}

// testMCP runs the server once and lists its tools.
func (s *Shell) testMCP(v app.MCPServer) {
	st := &s.mcp
	key := mcpServerKey(v)
	if st.testing == nil {
		st.testing = map[string]bool{}
	}
	st.testing[key] = true
	plugin, name, wsID := v.Plugin, v.Name, s.curWS
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		res := s.App.TestMCPServer(ctx, wsID, plugin, name)
		s.post(func() {
			delete(st.testing, key)
			if st.results == nil {
				st.results = map[string]app.MCPTest{}
			}
			st.results[key] = res
		})
	}()
}

// setMCPEnabled turns a server on or off for the current workspace.
func (s *Shell) setMCPEnabled(v app.MCPServer, on bool) {
	plugin, name, wsID := v.Plugin, v.Name, s.curWS
	go func() {
		err := s.App.SetMCPServerEnabled(plugin, name, wsID, on)
		s.post(func() {
			if err != nil {
				s.notice = tx("没能改这个服务的开关：") + describe(err)
				return
			}
			s.refreshMCP()
		})
	}()
}

// deleteMCP removes one of the user's servers.
func (s *Shell) deleteMCP(v app.MCPServer) {
	name := v.Name
	go func() {
		err := s.App.DeleteMCPServer(name)
		s.post(func() {
			if err != nil {
				s.notice = tx("没能删除这个服务：") + describe(err)
				return
			}
			if s.mcp.sel == name {
				s.mcp.sel = ""
			}
			s.refreshMCP()
		})
	}()
}

// openMCPForm opens the add or edit form, filled from v when changing one.
func (s *Shell) openMCPForm(v *app.MCPServer) {
	f := &mcpForm{}
	if v != nil {
		f.editing, f.name, f.command, f.url = v.Name, v.Name, v.Command, v.URL
		f.args = strings.Join(v.Args, "\n")
		if v.Type == app.MCPHTTP {
			f.typ = 1
		}
		for _, kv := range v.Env {
			f.env = append(f.env, mcpVarRow{key: kv.Key, value: kv.Value, secret: kv.Secret, kept: kv.Secret})
		}
		for _, kv := range v.Headers {
			f.headers = append(f.headers, mcpVarRow{key: kv.Key, value: kv.Value, secret: kv.Secret, kept: kv.Secret})
		}
	}
	s.mcp.form = f
}

// mcpFormDialog is the add or edit form.
func (s *Shell) mcpFormDialog(c *ui.Context, pal *palette) {
	f := s.mcp.form
	if f == nil {
		return
	}
	t := c.Theme()
	open := true
	title := tx("添加 MCP 服务")
	if f.editing != "" {
		title = tx("编辑 ") + f.editing
	}
	ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.28)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		panel.Key("mcp-form").Width(560).MaxWidthPercent(92).MaxHeightPercent(86).Radius(14).
			Background(pal.content).Border(1, pal.hairline).
			Shadow(0, 24, 60, -12, black.Alpha(0.3)).Clip().Label(title)
		ui.Row(c).Padding(16, 20, 12).Children(func() {
			heading(c, title, headingCard)
			if f.editing == "" {
				ui.Spacer(c)
				if button(c, btnSecondary, tx("常用服务")).Clicked() {
					s.openMCPCatalog()
				}
			}
		})
		ui.Scroll(c).Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(0, 20, 12).Gap(12).Children(func() {
				ui.Column(c).Gap(4).Children(func() {
					ui.Text(c, tx("名字")).FontSize(12).TextColor(t.TextMuted)
					textField(c, pal, &f.name, btnM, !f.busy).Label(tx("服务名")).Placeholder("github").Disabled(f.editing != "")
				})
				ui.Column(c).Gap(4).Children(func() {
					ui.Text(c, tx("类型")).FontSize(12).TextColor(t.TextMuted)
					ui.Segmented(c, &f.typ, tx("stdio（本地命令）"), tx("HTTP（地址）")).Label(tx("服务类型")).Width(280).Disabled(f.busy)
				})
				if f.typ == 0 {
					ui.Column(c).Gap(4).Children(func() {
						ui.Text(c, tx("命令")).FontSize(12).TextColor(t.TextMuted)
						textField(c, pal, &f.command, btnM, !f.busy).Label(tx("启动命令")).Placeholder("npx -y @modelcontextprotocol/server-github")
					})
					ui.Column(c).Gap(4).Children(func() {
						ui.Text(c, tx("参数（一行一个）")).FontSize(12).TextColor(t.TextMuted)
						areaField(c, pal, &f.args, btnM, !f.busy).Label(tx("参数")).Lines(2, 10)
					})
					s.mcpVarsEditor(c, pal, f, "环境变量", &f.env)
				} else {
					ui.Column(c).Gap(4).Children(func() {
						ui.Text(c, tx("地址")).FontSize(12).TextColor(t.TextMuted)
						textField(c, pal, &f.url, btnM, !f.busy).Label(tx("服务地址")).Placeholder("https://example.com/mcp")
					})
					s.mcpVarsEditor(c, pal, f, "请求头", &f.headers)
				}
				if f.err != "" {
					errorNote(c, f.err)
				}
			})
		})
		ui.Row(c).Gap(8).Padding(12, 20).Justify(ui.End).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
			if f.busy {
				ui.Spinner(c)
			}
			if usableButton(c, btnSecondary, tx("取消"), !f.busy).Clicked() && !f.busy {
				s.mcp.form = nil
			}
			if usableButton(c, btnPrimary, tx("保存"), !f.busy).Clicked() && !f.busy {
				s.saveMCPForm()
			}
		})
	})
	if !open && f == s.mcp.form && !f.busy {
		s.mcp.form = nil
	}
}

// mcpVarsEditor edits one list of key/value pairs: the environment of a
// stdio server, or the headers of an HTTP one.
func (s *Shell) mcpVarsEditor(c *ui.Context, pal *palette, f *mcpForm, title string, rows *[]mcpVarRow) {
	t := c.Theme()
	ui.Column(c).Gap(4).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx(title)).FontSize(12).TextColor(t.TextMuted).Grow(1)
			if smallButton(c, btnGhost, tx("+ 加一行")).Clicked() && !f.busy {
				*rows = append(*rows, mcpVarRow{})
			}
		})
		if len(*rows) == 0 {
			ui.Text(c, tx("没有")).FontSize(11.5).TextColor(pal.subtle)
			return
		}
		drop := -1
		for i := range *rows {
			row := &(*rows)[i]
			ui.Row(c).Key(fmt.Sprintf("mcp-var:%s:%d", title, i)).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Width(170).Shrink(0).Children(func() {
					textField(c, pal, &row.key, btnS, !f.busy).Label(fmt.Sprintf(tx("%s名"), tx(title))).Placeholder("KEY")
				})
				ph := tx("值")
				if row.secret {
					ph = tx("已存进钥匙串（留空则不改）")
				}
				ui.Column(c).Grow(1).MinWidth(0).Children(func() {
					textField(c, pal, &row.value, btnS, !f.busy).Label(fmt.Sprintf(tx("%s值"), tx(title))).Placeholder(ph)
				})
				on := row.secret
				sw := toggle(c, &on).Label(tx("这一行是机密"))
				sw.Tooltip(tx("是机密：存进钥匙串，不写进配置文件"))
				if on != row.secret {
					row.secret = on
				}
				if row.secret {
					ui.Text(c, tx("存在钥匙串")).FontSize(11).TextColor(t.TextMuted).Shrink(0)
				}
				if smallIconButton(c, pal, icX, tx("删掉这一行")).Clicked() && !f.busy {
					drop = i
				}
			})
		}
		if drop >= 0 {
			*rows = append((*rows)[:drop], (*rows)[drop+1:]...)
		}
	})
}

// saveMCPForm saves the form as a server.
func (s *Shell) saveMCPForm() {
	f := s.mcp.form
	if f == nil {
		return
	}
	v := app.MCPServer{Name: strings.TrimSpace(f.name), Type: app.MCPStdio}
	if f.typ == 1 {
		v.Type = app.MCPHTTP
	}
	if f.typ == 0 {
		fields := strings.Fields(strings.TrimSpace(f.command))
		if len(fields) > 0 {
			v.Command = fields[0]
		}
		if len(fields) > 1 {
			// The rest of the command line is arguments, unless the form has
			// its own.
			v.Args = append(v.Args, fields[1:]...)
		}
		for _, line := range strings.Split(f.args, "\n") {
			if line = strings.TrimSpace(line); line != "" {
				v.Args = append(v.Args, line)
			}
		}
		for _, row := range f.env {
			if strings.TrimSpace(row.key) == "" {
				continue
			}
			v.Env = append(v.Env, app.MCPVar{Key: strings.TrimSpace(row.key), Value: row.value, Secret: row.secret})
		}
	} else {
		v.URL = strings.TrimSpace(f.url)
		for _, row := range f.headers {
			if strings.TrimSpace(row.key) == "" {
				continue
			}
			v.Headers = append(v.Headers, app.MCPVar{Key: strings.TrimSpace(row.key), Value: row.value, Secret: row.secret})
		}
	}
	if v.Name == "" {
		f.err = tx("先给它起个名字，例如 github")
		return
	}
	f.busy, f.err = true, ""
	go func() {
		var err error
		if f.editing == "" {
			err = s.App.AddMCPServer(v)
		} else {
			err = s.App.SaveMCPServer(v)
		}
		s.post(func() {
			f.busy = false
			if err != nil {
				f.err = mcpSaveError(err)
				return
			}
			s.mcp.form, s.mcp.sel = nil, strings.ToLower(v.Name)
			delete(s.mcp.results, s.mcp.sel)
			s.refreshMCP()
		})
	}()
}

// mcpSaveError says what went wrong with a server in words.
func mcpSaveError(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "名字"):
		return tx("名字只能用小写字母、数字和连字符，例如 github")
	case strings.Contains(msg, "启动命令"):
		return tx("stdio 服务要填启动命令")
	case strings.Contains(msg, "http"):
		return tx("HTTP 服务要填以 http:// 或 https:// 开头的地址")
	}
	return describe(err)
}

// mcpPasteDialog pastes an mcpServers document in.
func (s *Shell) mcpPasteDialog(c *ui.Context, pal *palette) {
	st := &s.mcp
	if !st.pasting {
		return
	}
	t := c.Theme()
	open := true
	ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.28)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		panel.Key("mcp-paste").Width(560).MaxWidthPercent(92).Radius(14).
			Background(pal.content).Border(1, pal.hairline).
			Shadow(0, 24, 60, -12, black.Alpha(0.3)).Clip().Label(tx("粘贴配置"))
		ui.Column(c).Padding(16, 20, 12).Gap(8).Children(func() {
			heading(c, tx("粘贴一段配置或命令"), headingCard)
			ui.Text(c, tx("可以粘贴 mcpServers 配置，也可以粘贴 claude mcp add 或 codex mcp add 命令，一行一条。命令只会被读取，不会运行。密钥会存进钥匙串。")).FontSize(12).TextColor(t.TextMuted).LineHeight(1.5)
			areaField(c, pal, &st.paste, btnM, true).Label(tx("配置或命令")).Lines(10, 12)
			s.mcpPastePreview(c, pal)
			if st.pasteErr != "" {
				errorNote(c, st.pasteErr)
			}
		})
		ui.Row(c).Gap(8).Padding(12, 20).Justify(ui.End).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
			if usableButton(c, btnSecondary, tx("取消"), true).Clicked() {
				st.pasting = false
			}
			if usableButton(c, btnPrimary, tx("导入配置"), true).Clicked() {
				s.importMCP()
			}
		})
	})
	if !open {
		st.pasting = false
	}
}

// importMCP adds the servers the pasted document lists.
func (s *Shell) importMCP() {
	st := &s.mcp
	text := st.paste
	st.pasteErr = ""
	go func() {
		added, err := s.App.ImportMCPServers(text)
		s.post(func() {
			if err != nil {
				st.pasteErr = describe(err)
				return
			}
			st.pasting = false
			if len(added) > 0 {
				st.sel = added[0]
			}
			s.notice = fmt.Sprintf(tx("导入好了：%s"), strings.Join(added, "、"))
			s.refreshMCP()
		})
	}()
}
