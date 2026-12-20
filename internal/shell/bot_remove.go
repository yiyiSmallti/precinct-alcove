package shell

import (
	"fmt"
	"maps"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

type botRemoval struct {
	contact    app.Contact
	withMemory bool
	busy       bool
}

func (s *Shell) botRemovalMenu(row ui.Element, ct app.Contact) {
	if !s.App.CanRemoveBot(ct.Home, ct.Source) {
		return
	}
	row.PopoverMenu(func(m *ui.Menu) {
		if m.Item(tx("删除助手…")).Chosen() && s.bots.removal == nil {
			s.bots.removal = &botRemoval{contact: ct}
		}
	})
}

func (s *Shell) botRemovalRail(c *ui.Context, pal *palette, ct app.Contact) {
	if !s.App.CanRemoveBot(ct.Home, ct.Source) {
		return
	}
	ui.Box(c).Height(1).Background(pal.hairline).Margin(8, 0)
	ui.Row(c).Children(func() {
		if removalButton(c, tx("删除助手…")).Clicked() && s.bots.removal == nil {
			s.bots.removal = &botRemoval{contact: ct}
		}
	})
}

func (s *Shell) botRemovalDialog(c *ui.Context, pal *palette) {
	d := s.bots.removal
	if d == nil || d.busy {
		return
	}
	ct := d.contact
	open := true
	ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.28)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		panel.Key("remove-bot").Width(420).MaxWidthPercent(92).Radius(radL).Background(pal.content).Border(1, pal.hairline).Padding(20).Gap(12)
		heading(c, fmt.Sprintf(tx("删除「%s」？"), ct.Name), headingCard)
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			toggle(c, &d.withMemory).Label(tx("同时删除记忆"))
			ui.Text(c, tx("同时删除记忆")).FontSize(13)
		})
		if d.withMemory {
			ui.Text(c, tx("将永久删除这个助手的设定、记忆、文件和本机聊天记录。待发消息和未完成的任务会取消，模型选择会清除。此操作无法撤销。")).FontSize(13).LineHeight(1.45).TextColor(c.Theme().Danger)
		} else {
			ui.Text(c, tx("设定、记忆、文件和聊天记录会归档保留在本机。待发消息和未完成的任务会取消，模型选择会清除。")).FontSize(13).LineHeight(1.45).TextColor(c.Theme().TextMuted)
		}
		ui.Row(c).Gap(8).Children(func() {
			ui.Spacer(c)
			if button(c, btnSecondary, tx("取消")).Clicked() {
				open = false
			}
			if button(c, btnDanger, tx("确认删除")).Clicked() && open {
				d.busy = true
				go s.removeConfirmedBot(ct, d.withMemory)
			}
		})
	})
	if !open && !d.busy {
		s.bots.removal = nil
	}
}

func (s *Shell) removeConfirmedBot(ct app.Contact, withMemory bool) {
	err := s.App.RemoveBot(ct.ID, withMemory)
	s.post(func() {
		s.bots.removal = nil
		if err != nil {
			s.notice = tx("删除助手失败：") + describe(err)
			return
		}
		page := botPage(ct.Home, ct.ID)
		if s.page == page {
			s.page = PageTasks
		}
		delete(s.bots.chats, page)
		delete(s.bots.convs, page)
		delete(s.bots.marking, page)
		delete(s.bots.exports, ct.Home+"/"+ct.ID)
		s.settings.Bots.Models = maps.Clone(s.settings.Bots.Models)
		delete(s.settings.Bots.Models, ct.ID)
		delete(s.bots.live, ct.ID)
		delete(s.bots.turns, ct.ID)
		s.loadContacts()
	})
}
