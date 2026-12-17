package shell

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

func (s *Shell) botLibrary(c *ui.Context, pal *palette, d *botDialog) {
	switch d.section {
	case "模板库":
		textField(c, pal, &d.filter, btnM, true).Placeholder(tx("搜索模板或用途")).Label(tx("搜索模板"))
		last := ""
		for _, t := range bots.Templates {
			if !strings.Contains(strings.ToLower(t.Category+t.Name+t.Purpose+tx(t.Name)+tx(t.Purpose)), strings.ToLower(strings.TrimSpace(d.filter))) {
				continue
			}
			if t.Category != last {
				railGroup(c, pal, tx(t.Category))
				last = t.Category
			}
			ui.Row(c).Key(t.Name).Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Gap(4).Grow(1).MinWidth(0).Children(func() {
					ui.Text(c, tx(t.Name)).FontSize(13).FontWeight(600)
					botHint(c, tx(t.Purpose))
					if e, ok := t.EventRule(); ok {
						botHint(c, fmt.Sprintf(tx("可按事件运行：%s"), tx(e.When)))
					}
				})
				if smallButton(c, btnSecondary, tx("使用模板")).Label(fmt.Sprintf(tx("使用%s"), tx(t.Name))).Clicked() {
					d.draft = bots.DirectoryBot{Name: t.Name, Soul: t.Soul()}
					d.template, d.event = t, botEventDraft{}
					d.section = "确认创建"
					d.scroll = ui.ScrollState{}
				}
			})
		}
		if last == "" {
			botHint(c, tx("没有匹配的模板"))
		}
	case "导入目录":
		botHint(c, tx("选择 OpenClaw 工作区或 Hermes 档案目录。只读取 Markdown 人设、记忆与技能说明，跳过配置、脚本和数据库。"))
		for _, home := range d.homes {
			if button(c, btnGhost, fmt.Sprintf(tx("本机找到 %s"), home)).Key("home-" + home).Clicked() {
				d.path = home
				s.previewImport(d)
			}
		}
		textField(c, pal, &d.path, btnM, true).Label(tx("导入目录路径")).Placeholder(tx("粘贴完整目录路径"))
		ui.Row(c).Gap(8).Children(func() {
			if s.PickFolder != nil && button(c, btnSecondary, tx("选择目录")).Clicked() {
				pick := s.PickFolder
				s.botOperation(d, func() (func(), error) {
					path, err := pick()
					return func() {
						if path != "" {
							d.path = path
						}
					}, err
				})
			}
			if usableButton(c, btnPrimary, tx("预览导入"), d.path != "").Clicked() {
				s.previewImport(d)
			}
		})
		if d.folderRoot == strings.TrimSpace(d.path) && len(d.folders) > 1 {
			botHint(c, tx("请选择要预览的工作区或档案"))
			for _, path := range d.folders {
				if button(c, btnGhost, path).Key(path).Clicked() {
					s.botOperation(d, func() (func(), error) {
						src, err := bots.ReadDirectory(path)
						return func() {
							d.draft = src
							d.template = bots.Template{}
							d.section = "确认创建"
							d.scroll = ui.ScrollState{}
						}, err
					})
				}
			}
		}
	case "确认创建":
		src := &d.draft
		botHint(c, tx("新 Bot 名称"))
		textField(c, pal, &src.Name, btnM, true).Label(tx("新 Bot 名称"))
		botHint(c, tx("人设"))
		areaField(c, pal, &src.Soul, btnM, true).Lines(5, 12).Label(tx("新人设"))
		if !src.Imported && d.template.Cron != "" {
			if botToggle(c, pal, "routine", fmt.Sprintf(tx("按计划运行 · %s"), tx(d.template.When)), len(src.Schedule) > 0) {
				if len(src.Schedule) > 0 {
					src.Schedule = nil
				} else {
					src.Schedule = d.template.Routine()
				}
			}
			botHint(c, fmt.Sprintf(tx("到点自动派发「%s」，默认不开启，之后可在触发里修改。"), tx(d.template.Task)))
		}
		s.templateEvent(c, pal, d)
		if src.Imported {
			botHint(c, tx("请核对来源，移除凭据及不可信指令。确认后会创建独立副本，原目录不变。"))
			for i := range src.Notes {
				label := fmt.Sprintf(tx("记忆 %d"), i+1)
				botHint(c, label)
				areaField(c, pal, &src.Notes[i], btnM, true).Lines(2, 6).Label(label)
			}
			var keys []string
			for name := range src.Skills {
				keys = append(keys, name)
			}
			slices.Sort(keys)
			for _, key := range keys {
				botHint(c, fmt.Sprintf(tx("技能 · %s"), key))
				ui.Text(c, src.Skills[key]).FontSize(12).Selectable()
			}
		}
		ui.Row(c).Gap(8).Children(func() {
			if button(c, btnSecondary, tx("返回")).Clicked() {
				d.section = "模板库"
				if src.Imported {
					d.section = "导入目录"
				}
			}
			if button(c, btnPrimary, tx("确认创建")).Clicked() {
				s.createFromDraft(d)
			}
		})
	}
}

// previewImport reads the chosen folder; one with several agents lists them.
func (s *Shell) previewImport(d *botDialog) {
	path := strings.TrimSpace(d.path)
	s.botOperation(d, func() (func(), error) {
		folders, err := bots.ImportFolders(path)
		if err != nil {
			return nil, err
		}
		if len(folders) > 1 {
			return func() { d.folderRoot = path; d.folders = folders }, nil
		}
		src, err := bots.ReadDirectory(folders[0])
		return func() { d.draft = src; d.template = bots.Template{}; d.section = "确认创建" }, err
	})
}
func (s *Shell) readRooms(d *botDialog) {
	s.botOperation(d, func() (func(), error) {
		rooms, err := s.App.BotRooms()
		return func() {
			d.rooms = rooms
			for _, r := range rooms {
				if r.ID == d.room.ID {
					d.room = r
				}
			}
		}, err
	})
}
func (s *Shell) roomBody(c *ui.Context, pal *palette, d *botDialog) {
	switch d.section {
	case "群聊":
		if button(c, btnSecondary, tx("新建群聊")).Clicked() {
			d.room = bots.Room{}
			d.members = nil
			d.section = "新群聊"
		}
		for _, r := range d.rooms {
			if button(c, btnGhost, fmt.Sprintf(tx("%s · %d 人"), r.Name, len(r.Members))).Key(r.ID).Clicked() {
				d.room = r
				d.section = "群消息"
				d.input = ""
				d.scroll = ui.ScrollState{}
			}
		}
	case "新群聊", "群设置":
		edit := d.section == "群设置"
		textField(c, pal, &d.room.Name, btnM, true).Label(tx("群名")).Placeholder(tx("群名"))
		botHint(c, tx("选择本机 Bot，默认由首位成员回复。每位成员每轮最多回复一次。"))
		ui.Row(c).Wrap().Gap(8).Children(func() {
			for _, ct := range s.otherContacts() {
				if s.manageable(ct) && botToggle(c, pal, ct.ID, ct.Name, slices.Contains(d.members, ct.ID)) {
					toggleName(&d.members, ct.ID)
				}
			}
		})
		if botToggle(c, pal, "all", tx("未点名时全员回复"), d.room.All) {
			d.room.All = !d.room.All
		}
		ui.Row(c).Gap(8).Children(func() {
			if smallButton(c, btnGhost, tx("返回群列表")).Clicked() {
				d.section, d.confirm = "群聊", ""
				s.readRooms(d)
			}
			save := tx("创建群聊")
			if edit {
				save = tx("保存群设置")
			}
			if button(c, btnPrimary, save).Clicked() {
				id, name, all, ids := d.room.ID, d.room.Name, d.room.All, slices.Clone(d.members)
				s.botOperation(d, func() (func(), error) {
					var r bots.Room
					var err error
					if edit {
						r, err = s.App.UpdateRoom(id, name, ids, all)
					} else {
						r, err = s.App.CreateRoom(name, ids, all)
					}
					return func() { d.room = r; d.section = "群消息"; d.input = ""; d.confirm = "" }, err
				})
			}
			if edit && confirmBotChange(c, d, "删除群聊", 0) {
				id := d.room.ID
				s.botOperation(d, func() (func(), error) {
					return func() { d.section, d.room, d.confirm = "群聊", bots.Room{}, ""; s.readRooms(d) }, s.App.DeleteRoom(id)
				})
			}
		})
		if edit {
			botHint(c, tx("删除群聊会清除其中的消息，不影响 Bot 和它们的单聊。"))
		}
	case "群消息":
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if smallButton(c, btnGhost, tx("返回群列表")).Clicked() {
				d.section = "群聊"
				s.readRooms(d)
			}
			heading(c, d.room.Name, headingCard)
			ui.Spacer(c)
			if smallButton(c, btnGhost, tx("群设置")).Clicked() {
				d.section, d.members = "群设置", nil
				for _, m := range d.room.Members {
					d.members = append(d.members, m.ID)
				}
			}
		})
		botHint(c, tx("独立群聊 · 仅讨论，不执行工具。点击成员点名，回复中的 @名字 会转交。最新消息在上方。"))
		ui.Row(c).Wrap().Gap(4).Children(func() {
			for _, m := range append(slices.Clone(d.room.Members), bots.Member{Name: "所有人"}) {
				if smallButton(c, btnSecondary, "@"+m.Name).Clicked() {
					d.input += " @" + m.Name + " "
				}
			}
		})
		areaField(c, pal, &d.input, btnM, true).Lines(2, 6).Label(tx("群消息")).Placeholder(tx("给群成员发消息"))
		if usableButton(c, btnPrimary, tx("发送群消息"), strings.TrimSpace(d.input) != "").Clicked() {
			id, text := d.room.ID, d.input
			ctx, cancel := context.WithCancel(context.Background())
			d.stopRoom = cancel
			s.botOperation(d, func() (func(), error) {
				defer cancel()
				err := s.App.SendRoomUpdates(ctx, id, text, func(p bots.Post) {
					s.post(func() {
						if d == s.bots.dialog && d.room.ID == id {
							d.room.Posts = append(d.room.Posts, p)
							d.input = ""
						}
					})
				})
				if ctx.Err() != nil {
					err = nil
				}
				return func() { d.stopRoom = nil; s.readRooms(d) }, err
			})
		}
		roomMessages(c, d)
	}
}

func roomMessages(c *ui.Context, d *botDialog) {
	for i := len(d.room.Posts) - 1; i >= 0; i-- {
		p := d.room.Posts[i]
		ui.Column(c).Gap(4).Children(func() {
			botHint(c, p.Sender+" · "+p.At.Local().Format("01-02 15:04"))
			ui.Text(c, p.Text).FontSize(13).Selectable()
		})
	}
}
