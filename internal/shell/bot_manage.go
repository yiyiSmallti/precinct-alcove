package shell

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

type botDialog struct {
	merge               app.NoteMerge
	title, section, err string
	busy                bool
	page                app.BotSettingsPage
	draft               bots.DirectoryBot
	template            bots.Template
	event               botEventDraft
	homes               []string // where OpenClaw and Hermes live here
	path, filter        string
	note                string
	edit                int
	confirm             string
	members, folders    []string
	folderRoot          string
	room                bots.Room
	project             roomProject // a project group's settings drafts
	input, criteria     string
	card                app.BoardItem
	scroll              ui.ScrollState
	patrolSrc           patrolSourceState
	skills              botSkillView
}

func (s *Shell) botManagerButton(c *ui.Context, pal *palette) {
	if s.App == nil || s.App.Bots == nil || s.isRemote() {
		return
	}
	if smallButton(c, btnGhost, tx("管理")).Key("bots:manage").Label(tx("管理 Bot")).Tooltip(tx("模板库和导入目录")).Clicked() {
		d := &botDialog{title: "管理 Bot", section: "模板库"}
		s.bots.dialog = d
		go func() {
			home, err := os.UserHomeDir()
			if err != nil {
				return
			}
			homes := bots.ImportHomes(home, os.Getenv)
			s.post(func() { d.homes = homes })
		}()
	}
}

func (s *Shell) openBotEditor(ct app.Contact, section string) {
	d := &botDialog{title: fmt.Sprintf(tx("%s 的设定"), ct.Name), section: section}
	if section == "技能" {
		d.title = fmt.Sprintf(tx("%s 的技能"), ct.Name)
		d.skills.standalone = true
	}
	s.bots.dialog = d
	s.botOperation(d, func() (func(), error) {
		p, err := s.App.BotSettingsPage(ct.ID)
		return func() { d.page = p }, err
	})
}

// A result belongs only to the dialog that started the operation.
func (s *Shell) botOperation(d *botDialog, work func() (func(), error)) {
	if d.busy {
		return
	}
	d.busy = true
	d.err = ""
	go func() {
		apply, err := work()
		s.post(func() {
			d.busy = false
			if d != s.bots.dialog {
				return
			}
			if err != nil {
				d.err = describe(err)
				return
			}
			if apply != nil {
				apply()
			}
		})
	}()
}

func (s *Shell) botManagementDialog(c *ui.Context, pal *palette) {
	d := s.bots.dialog
	if d == nil {
		return
	}
	open := true
	ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.28)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		panel.Key("bot-management").Width(640).MaxWidthPercent(94).MaxHeightPercent(88).Radius(radL).Background(pal.content).Border(1, pal.hairline).Clip().Label(tx(d.title))
		ui.Row(c).Padding(16, 20, 12).AlignItems(ui.Center).Children(func() {
			heading(c, tx(d.title), headingCard)
			ui.Spacer(c)
			if iconButton(c, pal, icClose, tx("关闭 Bot 管理"), false).Clicked() {
				open = false
			}
		})
		if d.err != "" {
			ui.Text(c, d.err).Padding(8, 20).FontSize(12).TextColor(c.Theme().Danger).Selectable()
		}
		if d.busy {
			ui.Row(c).Padding(20).Gap(8).Children(func() { ui.Spinner(c); ui.Text(c, tx("正在处理…")).FontSize(13) })
			return
		}
		tabs := []string{"模板库", "导入目录"}
		if d.skills.standalone {
			tabs = nil
		} else if d.page.ID != "" {
			tabs = []string{"人设", "工具与 MCP", "技能", "触发", "权限", "记忆", "巡视", "派任务"}
		} else if d.section == "任务讨论" || d.section == "确认创建" || d.section == "新群聊" || d.section == "群设置" {
			tabs = nil
		} else if d.title != "管理 Bot" {
			return
		}
		ui.Row(c).Padding(0, 20, 12).Gap(4).Wrap().Children(func() {
			for _, tab := range tabs {
				active := tab == d.section
				chip := chipButton(c, pal, "tab-"+tab, fmt.Sprintf(tx("Bot 管理 · %s"), tx(tab)), active)
				chip.Children(func() { ui.Text(c, tx(tab)).FontSize(12) })
				if chip.Clicked() && !active {
					d.section = tab
					d.confirm = ""
					d.err = ""
					d.scroll = ui.ScrollState{}
				}
			}
		})
		if d.section == "技能" && d.page.ID != "" {
			d.skillFilters(c, pal)
		}
		ui.Scroll(c).Key("bot-section-" + d.section).TrackScroll(&d.scroll).Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(0, 20, 16).Gap(12).Children(func() {
				switch d.section {
				case "模板库", "导入目录", "确认创建":
					s.botLibrary(c, pal, d)
				case "新群聊", "群设置":
					s.roomForm(c, pal, d)
				case "记忆":
					s.noteBody(c, pal, d)
				case "巡视":
					s.patrolBody(c, pal, d)
				case "派任务", "任务讨论":
					s.cardDiscussion(c, pal, d)
				default:
					s.botEditorBody(c, pal, d)
				}
			})
		})
		switch d.section {
		case "人设", "工具与 MCP", "技能", "触发", "权限":
			if d.page.ID == "" {
				return
			}
			ui.Row(c).Padding(8, 20, 16).AlignItems(ui.Center).Gap(8).Children(func() {
				save := tx("保存设定")
				if d.skills.standalone {
					save = tx("保存")
					ui.Spacer(c)
					if button(c, btnGhost, tx("取消")).Clicked() {
						open = false
					}
				} else {
					botHint(c, tx("保存前自动备份，MCP 在运行时下次启动时生效。"))
					ui.Spacer(c)
				}
				if button(c, btnPrimary, save).Clicked() {
					e := d.page.Editor
					s.botOperation(d, func() (func(), error) {
						return func() { s.bots.dialog = nil; s.loadContacts() }, s.App.SaveBotEditor(e)
					})
				}
			})
		}
	})
	if !open {
		s.bots.dialog = nil
	}
}

// orgIssuesText is a bot's orgIssues.repos as its pages show them, with
// whether the organisation's policy lets it take those Issues now.
func orgIssuesText(repos []string, on bool) string {
	text := strings.Join(repos, "、")
	if !on {
		text += tx("（组织策略没开，现在不接）")
	}
	return text
}

func botHint(c *ui.Context, text string) {
	ui.Text(c, text).FontSize(12).TextColor(c.Theme().TextMuted)
}
func botToggle(c *ui.Context, pal *palette, key, name string, on bool) bool {
	b := chipButton(c, pal, key, name, on)
	b.Children(func() {
		if on {
			ui.Icon(c, icCheck).Size(12, 12).TextColor(c.Theme().Accent)
		}
		ui.Text(c, name).FontSize(12)
	})
	return b.Clicked()
}
func toggleName(list *[]string, name string) {
	i := slices.Index(*list, name)
	if i < 0 {
		*list = append(*list, name)
	} else {
		*list = slices.Delete(*list, i, i+1)
	}
}
func (s *Shell) manageable(ct app.Contact) bool {
	return ct.ID != bots.IndexID && ct.Home == s.App.Identity.ID && ct.Source != bots.SourceLocalAgent && ct.Source != bots.SourceOrg && ct.Status != "disabled" && !strings.HasPrefix(ct.ID, "org:")
}
func (s *Shell) botEditorBody(c *ui.Context, pal *palette, d *botDialog) {
	p := &d.page
	e := &p.Editor
	switch d.section {
	case "人设":
		botHint(c, tx("简介"))
		textField(c, pal, &e.Signature, btnM, true).Label(tx("Bot 简介"))
		botHint(c, tx("人设 · 保留文件开头的名称和其他设定"))
		areaField(c, pal, &e.Raw, btnM, true).Label(tx("Bot 人设")).Lines(10, 22)
	case "工具与 MCP":
		botHint(c, tx("允许使用的工具 · 带 * 的条目允许同一前缀的工具"))
		ui.Row(c).Gap(8).Wrap().Children(func() {
			for _, name := range slices.Clone(e.Tools) {
				if name == bots.MakeTool {
					botHint(c, tx("创建 Bot · 第一方专用"))
					continue
				}
				if botToggle(c, pal, "used-"+name, name, true) {
					toggleName(&e.Tools, name)
				}
			}
		})
		botHint(c, tx("可添加"))
		ui.Row(c).Gap(8).Wrap().Children(func() {
			for _, name := range p.OriginalTools {
				if !bots.Allowed(e.Tools, name) && !slices.ContainsFunc(bots.BuiltinTools, func(v bots.Tool) bool { return v.Name == name }) && botToggle(c, pal, "restore-"+name, name, false) {
					toggleName(&e.Tools, name)
				}
			}
			for _, tool := range bots.BuiltinTools {
				if bots.Allowed(e.Tools, tool.Name) || tool.Name == bots.MakeTool || tool.Name == bots.CardTool {
					continue
				}
				if botToggle(c, pal, "add-"+tool.Name, tool.What, false) {
					toggleName(&e.Tools, tool.Name)
				}
			}
		})
		botHint(c, tx("本机 MCP 服务 · 在设置里添加服务与凭据"))
		if len(p.Servers) == 0 {
			botHint(c, tx("暂无启用的服务"))
		}
		for _, name := range p.Servers {
			if botToggle(c, pal, "mcp-"+name, strings.Replace(name, "|", " · ", 1), !slices.Contains(e.MCPOff, name)) {
				toggleName(&e.MCPOff, name)
			}
		}
	case "技能":
		s.botSkillList(c, pal, d)
	case "权限":
		if e.Source == bots.SourceSelf {
			isolated := e.Hands.Workspaces == bots.WorkspaceIsolated
			if botToggle(c, pal, "isolate-tasks", tx("每个任务自动隔离"), isolated) {
				if isolated {
					e.Hands.Workspaces = "ask"
				} else {
					e.Hands.Workspaces = bots.WorkspaceIsolated
					if !slices.Contains(e.Hands.Executors, "index") {
						e.Hands.Executors = append(e.Hands.Executors, "index")
					}
				}
			}
			botHint(c, tx("新任务由本机内置执行者在独立项目和沙盒中执行，只读复用此 Bot 的技能和脚本。创建失败即停止。关闭后每次选择项目。"))
		}
		botHint(c, tx("允许使用的执行者"))
		kinds := slices.Clone(e.Hands.Executors)
		for _, v := range s.availRuntimes {
			if v.Ready && !slices.Contains(kinds, v.Kind) {
				kinds = append(kinds, v.Kind)
			}
		}
		for _, k := range kinds {
			if e.Hands.Workspaces == bots.WorkspaceIsolated {
				if k == "index" {
					botHint(c, s.panelExecutorLabel(k))
				}
				continue
			}
			if botToggle(c, pal, "runtime-"+k, s.panelExecutorLabel(k), slices.Contains(e.Hands.Executors, k)) {
				toggleName(&e.Hands.Executors, k)
			}
		}
		if e.OrgIssues != nil && len(e.OrgIssues.Repos) > 0 {
			botHint(c, tx("可接组织代码 Issue")+tx("：")+orgIssuesText(e.OrgIssues.Repos, p.OrgIssuesOn))
		}
	case "触发":
		botHint(c, tx("定时触发 · 使用五段式 cron，时区留空时使用 UTC，填 Local 使用本机时间"))
		remove := -1
		for i := range e.Triggers {
			tr := &e.Triggers[i]
			if tr.Kind != "schedule" {
				continue
			}
			cardBox(c, pal, cardPlain).Padding(12).Gap(8).Key(fmt.Sprintf("trigger-%d", i)).Children(func() {
				textField(c, pal, &tr.Card, btnM, true).Label(tx("任务标题")).Placeholder(tx("任务标题"))
				areaField(c, pal, &tr.Prompt, btnM, true).Lines(2, 6).Label(tx("任务说明")).Placeholder(tx("任务说明"))
				ui.Row(c).Gap(8).Children(func() {
					textField(c, pal, &tr.Cron, btnM, true).Label(tx("定时表达式")).Grow(1)
					textField(c, pal, &tr.TZ, btnM, true).Label(tx("时区")).Placeholder(tx("时区")).Grow(1)
					if botToggle(c, pal, "enabled", tx("启用"), !tr.Paused) {
						tr.Paused = !tr.Paused
					}
					if confirmBotChange(c, d, "移除", i) {
						remove = i
					}
				})
			})
		}
		if remove >= 0 {
			e.Triggers = slices.Delete(e.Triggers, remove, remove+1)
			d.confirm = ""
		}
		if smallButton(c, btnSecondary, tx("添加定时触发")).Clicked() {
			e.Triggers = append(e.Triggers, bots.Trigger{Kind: "schedule", ID: fmt.Sprintf("schedule-%d", time.Now().UnixNano()), TZ: "Local", Cron: "0 9 * * 1-5"})
		}
	}
}

func (s *Shell) openCardDiscussion(c *ui.Context, pal *palette, r taskRow) {
	if r.orch || s.App == nil || s.isRemote() {
		return
	}
	for _, it := range s.bots.board {
		if it.ID != r.id || it.ReadOnly || isOrchCard(it) {
			continue
		}
		s.cardWorkspacePicker(c, pal, it)
		if it.DoneMeans != "" {
			ui.Text(c, fmt.Sprintf(tx("完成标准 · %s"), it.DoneMeans)).FontSize(13).Selectable()
		}
		s.cardCheckDetails(c, pal, it)
		s.cardCheckActions(c, pal, it)
		if smallButton(c, btnSecondary, fmt.Sprintf(tx("完成标准与评论（%d）"), len(it.Comments))).Clicked() {
			s.bots.dialog = &botDialog{section: "任务讨论", title: "任务讨论", card: it, criteria: it.DoneMeans}
		}
		return
	}
}

// cardWorkspacePicker is a personal card's 换项目 choice: another personal
// workspace while no executor is running there (a switch with one running is
// refused by App.CardAction).
func (s *Shell) cardWorkspacePicker(c *ui.Context, pal *palette, it app.BoardItem) {
	if s.App == nil || s.isRemote() || isOrchCard(it) || it.Project != nil || it.Pending || board.Terminal(it.State) {
		return
	}
	if strings.HasPrefix(it.Assignee, "org:") || (it.Home != "" && it.Home != s.App.Identity.ID) {
		return
	}
	opts := make([]pickOption, 0, len(s.workspaces))
	for _, w := range s.workspaces {
		if w.OwnerName() != workspace.Personal || w.ID == s.scratchID {
			continue
		}
		opts = append(opts, pickOption{id: w.ID, text: s.wsName(w), on: w.ID == it.WorkspaceID})
	}
	if len(opts) == 0 {
		return
	}
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tx("项目")).FontSize(12).TextColor(pal.subtle).Width(40).Shrink(0)
		if w := s.find(it.WorkspaceID); w != nil {
			ui.Text(c, s.wsName(*w)).FontSize(12).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		}
		s.issuePicker(c, pal, "card-ws:"+it.ID, tx("换项目"), tx("换项目"), false, true, opts, "", func(id string) {
			s.setCardWorkspace(it.ID, id)
		})
	})
}

func (s *Shell) setCardWorkspace(cardID, wsID string) {
	go func() {
		_, err := s.App.CardAction(context.Background(), mesh.CardUpdateRequest{ID: cardID, Action: "workspace", WorkspaceID: wsID})
		s.post(func() {
			if err != nil {
				s.notice = tx("换项目失败 · ") + describe(err)
				return
			}
			s.loadContacts()
		})
	}()
}

func (s *Shell) cardDiscussion(c *ui.Context, pal *palette, d *botDialog) {
	if app.IsOrchestrationCard(d.card.Card) {
		return
	}
	create := d.section == "派任务"
	if create {
		textField(c, pal, &d.card.Title, btnM, true).Label(tx("任务标题")).Placeholder(tx("任务标题"))
		areaField(c, pal, &d.card.Body, btnM, true).Lines(3, 8).Label(tx("任务内容")).Placeholder(tx("任务内容"))
	} else {
		ui.Text(c, d.card.Title).FontSize(14).Selectable()
		s.cardCheckDetails(c, pal, d.card)
	}
	botHint(c, tx("完成标准"))
	areaField(c, pal, &d.criteria, btnM, true).Lines(2, 6).Label(tx("完成标准")).Placeholder(tx("如何验证任务完成？"))
	if create {
		if button(c, btnPrimary, tx("创建并派发")).Clicked() {
			in := app.CardInput{Title: d.card.Title, Body: d.card.Body, DoneMeans: d.criteria, Assignee: d.page.ID, Home: d.page.Home}
			s.botOperation(d, func() (func(), error) {
				_, err := s.App.CreateCard(context.Background(), in)
				return func() { s.bots.dialog = nil; s.loadContacts() }, err
			})
		}
		return
	}
	if d.card.Delivered {
		botHint(c, tx("任务已派发。更新的标准和评论会作为消息发给 Bot，未结束的任务才会发送。"))
	}
	if smallUsableButton(c, btnSecondary, tx("更新完成标准"), d.criteria != d.card.DoneMeans).Clicked() {
		s.saveDiscussion(d, "criteria", d.criteria)
	}
	for _, v := range d.card.Comments {
		botHint(c, fmt.Sprintf(tx("我 · %s"), v.At.Local().Format("01-02 15:04")))
		ui.Text(c, v.Text).FontSize(13).Selectable()
	}
	areaField(c, pal, &d.input, btnM, true).Lines(2, 6).Label(tx("任务评论")).Placeholder(tx("添加评论"))
	if button(c, btnPrimary, tx("发表评论")).Clicked() {
		s.saveDiscussion(d, "comment", d.input)
	}
}
func (s *Shell) saveDiscussion(d *botDialog, action, text string) {
	req := mesh.CardUpdateRequest{ID: d.card.ID, Action: action, Text: text}
	s.botOperation(d, func() (func(), error) {
		card, err := s.App.CardAction(context.Background(), req)
		return func() {
			d.card.Card = card
			if action == "comment" {
				d.input = ""
			}
			if strings.HasPrefix(card.Note, "待送达") {
				d.err = card.Note
			}
			s.loadContacts()
		}, err
	})
}
