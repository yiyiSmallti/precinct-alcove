package shell

import (
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

// mcpPastePreview shows what pasted commands would add, before they are.
func (s *Shell) mcpPastePreview(c *ui.Context, pal *palette) {
	st := &s.mcp
	if !app.IsMCPCommand(st.paste) {
		return
	}
	list, err := app.ReadMCPCommands(st.paste)
	if err != nil {
		if st.pasteErr == "" {
			distributionHint(c, tx(err.Error()))
		}
		return
	}
	ui.Column(c).Gap(8).Children(func() {
		for i, v := range list {
			ui.Column(c).Key(fmt.Sprintf("paste-%d", i)).Gap(4).Children(func() {
				ui.Text(c, fmt.Sprintf(tx("将添加 %s"), v.Name)).FontSize(13).FontWeight(500)
				mcpRunLine(c, pal, app.MCPCommandLine(v), app.MCPVarNames(v))
			})
		}
	})
}

// mcpRunLine is what a server runs or connects to, whole, and the names of
// the values it is given.
func mcpRunLine(c *ui.Context, pal *palette, line string, vars []string) {
	ui.Text(c, line).FontSize(12).Font(pal.mono).TextColor(c.Theme().TextMuted).LineHeight(1.5).Selectable()
	if len(vars) > 0 {
		distributionHint(c, fmt.Sprintf(tx("带有的值：%s"), strings.Join(vars, tx("、"))))
	}
}

func mcpImportLabel(row app.AgentMCP) string {
	if row.Project != "" {
		return fmt.Sprintf(tx("当前项目 · %s · %s"), row.Target.Name, row.Name)
	}
	return row.Target.Name + " · " + row.Name
}

func mcpImportDetail(row app.AgentMCP) string {
	lines := []string{row.Summary}
	if len(row.Vars) > 0 {
		lines = append(lines, fmt.Sprintf(tx("带有的值：%s"), strings.Join(row.Vars, tx("、"))))
	}
	lines = append(lines, row.Target.Config)
	if row.Summary == "" {
		lines = lines[1:]
	}
	return strings.Join(lines, "\n")
}

// mcpImportHead is the top of the import list: what importing does, and
// whether the servers leave the clients.
func (s *Shell) mcpImportHead(c *ui.Context, pal *palette, d *distribution) {
	distributionHint(c, tx("选择要导入的服务，同名的会自动改名。导入后任务可能启动这些命令，请先核对来源。当前项目里的服务导入后只在这个工作区启用。"))
	row := ui.Row(c).Gap(12).AlignItems(ui.Center).Cursor(ui.CursorPointer)
	row.Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
			ui.Text(c, tx("导入后从原客户端移除")).FontSize(13)
			distributionHint(c, tx("移除前会备份原文件。项目里的文件不会改。"))
		})
		on := d.move
		toggle(c, &on).Label(tx("导入后从原客户端移除"))
		if row.Clicked() {
			on = !d.move
		}
		d.move = on
	})
}

func (d *distribution) selected() []app.AgentMCP {
	var out []app.AgentMCP
	for i, r := range d.mcp {
		if d.picked[i] {
			out = append(out, r)
		}
	}
	return out
}

// needsReview reports whether importing changes a client's file or takes
// commands from a repository.
func (d *distribution) needsReview() bool {
	return d.move || slices.ContainsFunc(d.selected(), func(r app.AgentMCP) bool { return r.Project != "" })
}

// mcpImportReview asks once more, with the commands a project's servers run
// and the files a move changes.
func (s *Shell) mcpImportReview(c *ui.Context, pal *palette, d *distribution) {
	rows := d.selected()
	files, seen := []string{}, map[string]bool{}
	for _, r := range rows {
		if d.move && r.Project == "" && !seen[r.Target.Config] {
			seen[r.Target.Config] = true
			files = append(files, r.Target.Config)
		}
	}
	d.dialog(c, pal, func() {
		distributionHint(c, tx("导入后，任务和「测试连接」会运行下面的命令或连接下面的地址。确认来源可信再继续。"))
		for i, r := range rows {
			ui.Column(c).Key(fmt.Sprintf("review-%d", i)).Gap(4).Children(func() {
				ui.Text(c, mcpImportLabel(r)).FontSize(13).FontWeight(500)
				mcpRunLine(c, pal, r.Summary, r.Vars)
			})
		}
		if len(files) > 0 {
			ui.Text(c, tx("会从这些文件里移除")).FontSize(13).FontWeight(500)
			distributionHint(c, strings.Join(files, "\n"))
			distributionHint(c, tx("备份放在原文件旁边。移除后，单独打开这些客户端时不再有这些服务，需要时可以用「分发或撤回」再写回去。"))
		}
	}, func() {
		if button(c, btnSecondary, tx("返回")).Clicked() {
			d.reviewing = false
		}
		label := tx("导入")
		if len(files) > 0 {
			label = tx("备份并移动")
		}
		if button(c, btnPrimary, label).Clicked() && !d.busy {
			d.busy = true
			move := d.move
			go func() {
				var report []string
				last := ""
				for _, r := range rows {
					name, msg := s.importAgentMCP(r, move && r.Project == "")
					if name != "" {
						last = name
					}
					report = append(report, mcpImportLabel(r)+tx("：")+msg)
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

// importAgentMCP imports one server and says how it went.
func (s *Shell) importAgentMCP(r app.AgentMCP, move bool) (name, msg string) {
	if !move {
		name, err := s.App.ImportAgentMCP(r)
		if err != nil {
			return "", tx(err.Error())
		}
		return name, tx("已导入 ") + name
	}
	name, backup, err := s.App.MoveAgentMCP(r)
	switch {
	case err != nil && name != "":
		return name, fmt.Sprintf(tx("已导入 %s，但没能从原文件移除：%s"), name, err)
	case err != nil:
		return "", tx(err.Error())
	}
	return name, fmt.Sprintf(tx("已移动为 %s · 备份在 %s"), name, backup)
}
