package shell

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

// The MCP settings (设置 › MCP 服务): the servers plugins declare, and the
// ones the user adds, stdio or HTTP. A server reaches a task through
// ALCOVE_MCP_CONFIG, which is written for each launch, so a change here is
// in effect from the next task on; a running task keeps the servers it
// started with. Values that look like credentials are kept in the system
// credential store (App.SetMCPSecret's side), never in mcp.json.

// mcpState is the MCP settings' own state.
type mcpState struct {
	list    []app.MCPServer
	loaded  bool
	loading bool
	err     string

	results map[string]app.MCPTest // by server key
	testing map[string]bool

	form     *mcpForm
	import_  bool
	paste    string
	pasteErr string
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

// mcpSettings is the MCP tab of the settings.
func (s *Shell) mcpSettings(c *ui.Context, pal *palette) {
	t := c.Theme()
	s.ensureMCP()
	st := &s.mcp
	ws := s.curWorkspaceName()
	ui.Column(c).Gap(6).Padding(0, 2).Children(func() {
		ui.Text(c, "插件带来的和你在「"+ws+"」里加的服务，都会给这个工作区的任务用；改动从下一个任务开始生效。").FontSize(12.5).TextColor(t.TextMuted).LineHeight(1.5)
		ui.Text(c, "带 token、key 之类的值存在系统钥匙串里，不写进配置文件。").FontSize(12).TextColor(pal.subtle)
	})
	if st.err != "" {
		errorNote(c, st.err)
	}
	if st.loading && !st.loaded {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(8, 2).Children(func() {
			ui.Spinner(c)
			ui.Text(c, "正在读取服务…").FontSize(12.5).TextColor(t.TextMuted)
		})
		return
	}
	var plugin, mine []app.MCPServer
	for _, v := range st.list {
		if v.Plugin != "" {
			plugin = append(plugin, v)
		} else {
			mine = append(mine, v)
		}
	}
	ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(6, 0).Children(func() {
		ui.Spacer(c)
		if smallButton(c, btnSecondary, "从 JSON 导入").Clicked() {
			st.import_, st.paste, st.pasteErr = true, "", ""
		}
		if smallButton(c, btnPrimary, "添加服务").Clicked() {
			s.openMCPForm(nil)
		}
	})
	if len(mine) == 0 && len(plugin) == 0 {
		emptyState(c, icPuzzle, t.Accent, "还没有 MCP 服务", "MCP 服务给任务里加工具：自己加一个，或粘一段 mcpServers 的 JSON 配置进来。", func() {
			if button(c, btnPrimary, "添加服务").Clicked() {
				s.openMCPForm(nil)
			}
		})
	}
	if len(mine) > 0 {
		settingsGroup(c, pal, "你加的 · "+fmt.Sprint(len(mine)), func() {
			for _, v := range mine {
				s.mcpRow(c, pal, v)
			}
		})
	}
	if len(plugin) > 0 {
		settingsGroup(c, pal, "插件带来的 · "+fmt.Sprint(len(plugin)), func() {
			for _, v := range plugin {
				s.mcpRow(c, pal, v)
			}
		})
	}
	s.mcpFormDialog(c, pal)
	s.mcpImportDialog(c, pal)
}

// curWorkspaceName is the workspace the settings' MCP tab speaks of.
func (s *Shell) curWorkspaceName() string {
	if w := s.find(s.curWS); w != nil {
		return w.Name
	}
	return "当前工作区"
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
				s.mcp.err = "MCP 服务没读出来：" + describe(err)
				return
			}
			s.mcp.err = ""
			s.mcp.list = list
		})
	}()
}

func (s *Shell) refreshMCP() {
	s.mcp.loaded, s.mcp.loading = false, false
	s.loadMCP()
}

// mcpRow is one server: what it is, how it went last time, and what can be
// done with it.
func (s *Shell) mcpRow(c *ui.Context, pal *palette, v app.MCPServer) {
	t := c.Theme()
	st := &s.mcp
	key := mcpServerKey(v)
	ui.Column(c).Key("mcp:"+key).Padding(12, 16).Gap(8).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
			m := markRest
			word := "还没试过"
			res, tried := st.results[key]
			switch {
			case st.testing[key]:
				m, word = markRun, "正在连接…"
			case tried && res.OK:
				m, word = markDone, fmt.Sprintf("已连接 · %d 个工具", len(res.Tools))
			case tried:
				m, word = markFail, "出错"
			}
			ui.Row(c).Width(14).Shrink(0).Justify(ui.Center).Children(func() {
				if st.testing[key] {
					ui.Spinner(c).Size(12, 12)
				} else {
					stateMark(c, pal, m)
				}
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
					ui.Text(c, v.Name).FontSize(13).FontWeight(500).SingleLine()
					tag(c, pal, map[bool]string{true: "HTTP", false: "stdio"}[v.Type == app.MCPHTTP])
					if v.Plugin != "" {
						tag(c, pal, displayName(v.Plugin))
					}
					if !v.Enabled {
						tag(c, pal, "已停用")
					}
				})
				line := word
				if len(res.Tools) > 0 && res.OK {
					line = fmt.Sprintf("已连接 · %d 个工具：%s", len(res.Tools), strings.Join(clipList(res.Tools, 4), "、"))
				}
				if tried && !res.OK && res.Reason != "" {
					line = "出错：" + res.Reason
				}
				col := t.TextMuted
				if tried && !res.OK {
					col = t.Danger
				}
				ui.Text(c, line).FontSize(11.5).TextColor(col).SingleLine().Ellipsis("…")
			})
			ui.Row(c).Gap(6).Shrink(0).AlignItems(ui.Center).Children(func() {
				if smallUsableButton(c, btnSecondary, "测试连接", !st.testing[key]).Label("测试 "+v.Name).Clicked() && !st.testing[key] {
					s.testMCP(v)
				}
				if v.Plugin == "" {
					if smallButton(c, btnGhost, "编辑").Label("编辑 " + v.Name).Clicked() {
						s.openMCPForm(&v)
					}
					if removalButtonIf(c, "删除", true).Label("删除 " + v.Name).Clicked() {
						s.deleteMCP(v)
					}
				}
				on := v.Enabled
				sw := toggle(c, &on).Label("在" + s.curWorkspaceName() + "里启用 " + v.Name)
				sw.Tooltip("在「" + s.curWorkspaceName() + "」里启用")
				if on != v.Enabled {
					s.setMCPEnabled(v, on)
				}
			})
		})
		// What the server runs, as a line one can copy.
		detail := v.Command
		if len(v.Args) > 0 {
			detail += " " + strings.Join(v.Args, " ")
		}
		if v.Type == app.MCPHTTP {
			detail = v.URL
		}
		if detail != "" {
			ui.Text(c, detail).FontSize(11).Font(pal.mono).TextColor(pal.subtle).SingleLine().Ellipsis("…").Selectable().Padding(0, 0, 0, 26)
		}
	})
}

// clipList is list as a line, cut after n items.
func clipList(list []string, n int) []string {
	if len(list) <= n {
		return list
	}
	out := append([]string(nil), list[:n]...)
	return append(out, fmt.Sprintf("等 %d 个", len(list)))
}

// testMCP runs the server once and lists its tools.
func (s *Shell) testMCP(v app.MCPServer) {
	st := &s.mcp
	key := mcpServerKey(v)
	if st.testing == nil {
		st.testing = map[string]bool{}
	}
	st.testing[key] = true
	plugin, name := v.Plugin, v.Name
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		res := s.App.TestMCPServer(ctx, plugin, name)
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
				s.notice = "没能改这个服务的开关：" + describe(err)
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
				s.notice = "没能删除这个服务：" + describe(err)
				return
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
	title := "添加 MCP 服务"
	if f.editing != "" {
		title = "编辑 " + f.editing
	}
	ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.28)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		panel.Key("mcp-form").Width(560).MaxWidthPercent(92).MaxHeightPercent(86).Radius(14).
			Background(pal.content).Border(1, pal.hairline).
			Shadow(0, 24, 60, -12, ui.RGBA(0, 0, 0, 0.3)).Clip().Label(title)
		ui.Row(c).Padding(18, 20, 12).Children(func() {
			ui.Text(c, title).Font(pal.display).FontSize(17).FontWeight(600)
		})
		ui.Scroll(c).Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(0, 20, 12).Gap(12).Children(func() {
				ui.Column(c).Gap(5).Children(func() {
					ui.Text(c, "名字").FontSize(12).TextColor(t.TextMuted)
					textField(c, pal, &f.name, btnM, f.editing == "" || !f.busy).Label("服务名").Placeholder("github").Disabled(f.editing != "")
				})
				ui.Column(c).Gap(5).Children(func() {
					ui.Text(c, "类型").FontSize(12).TextColor(t.TextMuted)
					ui.Segmented(c, &f.typ, "stdio（本地命令）", "HTTP（地址）").Label("服务类型").Width(280).Disabled(f.busy)
				})
				if f.typ == 0 {
					ui.Column(c).Gap(5).Children(func() {
						ui.Text(c, "命令").FontSize(12).TextColor(t.TextMuted)
						textField(c, pal, &f.command, btnM, !f.busy).Label("启动命令").Placeholder("npx -y @modelcontextprotocol/server-github")
					})
					ui.Column(c).Gap(5).Children(func() {
						ui.Text(c, "参数（一行一个）").FontSize(12).TextColor(t.TextMuted)
						areaField(c, pal, &f.args, btnM, !f.busy).Label("参数").Lines(2, 10)
					})
					s.mcpVarsEditor(c, pal, f, "环境变量", &f.env)
				} else {
					ui.Column(c).Gap(5).Children(func() {
						ui.Text(c, "地址").FontSize(12).TextColor(t.TextMuted)
						textField(c, pal, &f.url, btnM, !f.busy).Label("服务地址").Placeholder("https://example.com/mcp")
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
			if usableButton(c, btnSecondary, "取消", !f.busy).Clicked() && !f.busy {
				s.mcp.form = nil
			}
			if usableButton(c, btnPrimary, "保存", !f.busy).Clicked() && !f.busy {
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
	ui.Column(c).Gap(6).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, title).FontSize(12).TextColor(t.TextMuted).Grow(1)
			if smallButton(c, btnGhost, "+ 加一行").Clicked() && !f.busy {
				*rows = append(*rows, mcpVarRow{})
			}
		})
		if len(*rows) == 0 {
			ui.Text(c, "没有").FontSize(11.5).TextColor(pal.subtle)
			return
		}
		drop := -1
		for i := range *rows {
			row := &(*rows)[i]
			ui.Row(c).Key(fmt.Sprintf("mcp-var:%s:%d", title, i)).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Width(170).Shrink(0).Children(func() { textField(c, pal, &row.key, btnS, !f.busy).Label(title + "名").Placeholder("KEY") })
				ph := "值"
				if row.secret {
					ph = "已存进钥匙串（留空则不改）"
				}
				ui.Column(c).Grow(1).MinWidth(0).Children(func() { textField(c, pal, &row.value, btnS, !f.busy).Label(title + "值").Placeholder(ph) })
				on := row.secret
				sw := toggle(c, &on).Label("这一行是机密")
				sw.Tooltip("是机密：存进钥匙串，不写进配置文件")
				if on != row.secret {
					row.secret = on
				}
				if smallIconButton(c, pal, icX, "删掉这一行").Clicked() && !f.busy {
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
		f.err = "先给它起个名字，例如 github"
		return
	}
	f.busy, f.err = true, ""
	go func() {
		err := s.App.SaveMCPServer(v)
		s.post(func() {
			f.busy = false
			if err != nil {
				f.err = mcpSaveError(err)
				return
			}
			s.mcp.form = nil
			s.refreshMCP()
		})
	}()
}

// mcpSaveError says what went wrong with a server in words.
func mcpSaveError(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "名字"):
		return "名字只能用小写字母、数字和连字符，例如 github"
	case strings.Contains(msg, "启动命令"):
		return "stdio 服务要填启动命令"
	case strings.Contains(msg, "http"):
		return "HTTP 服务要填以 http:// 或 https:// 开头的地址"
	}
	return describe(err)
}

// mcpImportDialog pastes an mcpServers document in.
func (s *Shell) mcpImportDialog(c *ui.Context, pal *palette) {
	st := &s.mcp
	if !st.import_ {
		return
	}
	t := c.Theme()
	open := true
	ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.28)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		panel.Key("mcp-import").Width(560).MaxWidthPercent(92).Radius(14).
			Background(pal.content).Border(1, pal.hairline).
			Shadow(0, 24, 60, -12, ui.RGBA(0, 0, 0, 0.3)).Clip().Label("从 JSON 导入")
		ui.Column(c).Padding(18, 20, 14).Gap(10).Children(func() {
			ui.Text(c, "从 JSON 导入").Font(pal.display).FontSize(17).FontWeight(600)
			ui.Text(c, "粘一段 mcpServers 的配置，例如别的 MCP 客户端里的那段。").FontSize(12).TextColor(t.TextMuted)
			areaField(c, pal, &st.paste, btnM, true).Label("mcpServers JSON").Lines(10, 12)
			if st.pasteErr != "" {
				errorNote(c, st.pasteErr)
			}
		})
		ui.Row(c).Gap(8).Padding(12, 20).Justify(ui.End).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
			if usableButton(c, btnSecondary, "取消", true).Clicked() {
				st.import_ = false
			}
			if usableButton(c, btnPrimary, "导入", true).Clicked() {
				s.importMCP()
			}
		})
	})
	if !open {
		st.import_ = false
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
			st.import_ = false
			s.notice = fmt.Sprintf("导入好了：%s", strings.Join(added, "、"))
			s.refreshMCP()
		})
	}()
}
