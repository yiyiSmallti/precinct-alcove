package shell

import (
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
		if m.Item("删除助手…").Chosen() && s.bots.removal == nil {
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
		if removalButton(c, "删除助手…").Clicked() && s.bots.removal == nil {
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
		heading(c, "删除「"+ct.Name+"」？", headingCard)
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			toggle(c, &d.withMemory).Label("同时删除记忆")
			ui.Text(c, "同时删除记忆").FontSize(13)
		})
		if d.withMemory {
			ui.Text(c, "将永久删除这个助手的整个文件夹，包括设定、记忆和文件。此操作无法撤销。").FontSize(13).LineHeight(1.45).TextColor(c.Theme().Danger)
		} else {
			ui.Text(c, "将从联系人中移除这个助手，设定、记忆和文件会保留在本机。").FontSize(13).LineHeight(1.45).TextColor(c.Theme().TextMuted)
		}
		ui.Row(c).Gap(8).Children(func() {
			ui.Spacer(c)
			if button(c, btnSecondary, "取消").Clicked() {
				open = false
			}
			if button(c, btnDanger, "确认删除").Clicked() && open {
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
			s.notice = "删除助手失败：" + describe(err)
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
		delete(s.bots.live, ct.ID)
		delete(s.bots.turns, ct.ID)
		s.loadContacts()
	})
}
