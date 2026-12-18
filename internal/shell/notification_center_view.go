package shell

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

var icDot = icon(`<circle cx="12" cy="12" r="4"/>`)

// notificationBell is the rail's bell: the notifications of the last days,
// with a count of the unread ones. It sits low on the rail, above 反馈 and
// 设置, so the pages above it keep their places.
func (s *Shell) notificationBell(c *ui.Context, pal *palette) {
	h := &s.notifications.history
	unread := s.unreadNotices()
	label := tx("通知记录")
	if unread > 0 {
		label = txn("通知记录 · %d 条未读", unread)
	}
	b := s.railButton(c.Key("notice-bell"), pal, icBell, tx("通知"), label, h.open)
	if unread > 0 {
		b.Children(func() {
			ui.Row(c).Absolute().Top(0).Right(4).MinWidth(24).Height(24).AlignItems(ui.Center).IgnoreInput(true).Children(func() { countTag(c, pal.running, unread) })
		})
	}
	if b.Clicked() {
		h.open = !h.open
		if h.open && h.items.Prune(s.nowTime()) {
			s.saveNotificationHistory()
		}
	}
	ui.PopoverBase(c, b, &h.open, func(panel ui.Element) {
		floatSurface(c, pal, panel.AttachTo(b, ui.AnchorBottomEnd, ui.AnchorBottomStart).MarginStart(8).Width(360).Padding(4))
		s.noticeList(c, pal)
	})
}

// noticeList is the bell's list: newest first, the unread with a dot.
func (s *Shell) noticeList(c *ui.Context, pal *palette) {
	t := c.Theme()
	h := &s.notifications.history
	items := h.items.Items
	ui.Column(c).Gap(4).Children(func() {
		ui.Row(c).Height(32).Padding(0, 4, 0, 8).Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx("通知记录")).FontSize(13).FontWeight(600).Grow(1).MinWidth(0)
			if s.unreadNotices() > 0 && smallButton(c, btnGhost, tx("全部已读")).Clicked() {
				s.markAllNoticesRead()
			}
			if len(items) > 0 && smallButton(c, btnGhost, tx("全部清除")).Clicked() {
				s.clearNotices()
			}
		})
		if len(items) == 0 {
			ui.Text(c, tx("最近 7 天没有通知。")).FontSize(12).TextColor(pal.subtle).Padding(16, 8)
			return
		}
		ui.Scroll(c).MaxHeight(420).Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c).Gap(2).Children(func() {
				for _, r := range items {
					s.historyNoticeRow(c, pal, r)
				}
			})
		})
		ui.Text(c, tx("保留最近 7 天，最多 200 条。")).FontSize(11).TextColor(t.TextMuted).Padding(4, 8)
	})
}

// historyNoticeRow is one notification of the list; a click opens what it is
// about and marks it read.
func (s *Shell) historyNoticeRow(c *ui.Context, pal *palette, r app.NotificationRecord) {
	t := c.Theme()
	row := ui.Row(c).Key("notice:"+r.ID).Padding(8, 4, 8, 8).Gap(8).AlignItems(ui.Start).Radius(radL).
		Cursor(ui.CursorPointer).Focusable().Label(r.Title).Transition(fade)
	hovered := row.Hovered()
	if hovered {
		row.Background(pal.hover)
	}
	acted := false
	row.Children(func() {
		ui.Box(c).Size(8, 8).Margin(4, 0, 0, 0).Shrink(0).Children(func() {
			if !r.Read {
				ui.Box(c).Size(8, 8).Radius(radS).Background(t.Accent).Label(tx("未读"))
			}
		})
		ui.Column(c).Gap(2).Grow(1).MinWidth(0).Children(func() {
			title := ui.Text(c, r.Title).FontSize(13).SingleLine().Ellipsis("…").Tooltip(r.Title)
			if !r.Read {
				title.FontWeight(600)
			}
			if r.Body != "" {
				ui.Text(c, r.Body).FontSize(12).TextColor(t.TextMuted).Wrap().MaxLines(2).Ellipsis("…")
			}
			ui.Text(c, noticeMeta(r)).FontSize(11).TextColor(pal.subtle).SingleLine().Ellipsis("…")
		})
		ui.Row(c).Gap(2).Shrink(0).AlignItems(ui.Center).Children(func() {
			if !hovered {
				ui.Text(c, when(r.At)).FontSize(11).TextColor(pal.subtle).Padding(4, 0)
				return
			}
			ic, label := icCheck, tx("标为已读")
			if r.Read {
				ic, label = icDot, tx("标为未读")
			}
			if smallIconButton(c, pal, ic, label).Clicked() {
				acted = true
				s.setNoticeRead(r.ID, !r.Read)
			}
			if smallIconButton(c, pal, icClose, tx("清除")).Clicked() {
				acted = true
				s.removeNotice(r.ID)
			}
		})
	})
	row.ContextMenu(func(m *ui.Menu) {
		label := tx("标为未读")
		if !r.Read {
			label = tx("标为已读")
		}
		if m.Item(label).Chosen() {
			s.setNoticeRead(r.ID, !r.Read)
		}
		if m.Item(tx("清除")).Chosen() {
			s.removeNotice(r.ID)
		}
	})
	if row.Clicked() && !acted {
		s.openNotice(r.ID)
	}
}

// noticeMeta is the line under a notification: the project, the device it
// came from, and that its project was muted.
func noticeMeta(r app.NotificationRecord) string {
	var parts []string
	if r.Subtitle != "" {
		parts = append(parts, r.Subtitle)
	}
	if r.DeviceName != "" {
		parts = append(parts, r.DeviceName)
	}
	if r.Muted {
		parts = append(parts, tx("项目已静音"))
	}
	if len(parts) == 0 {
		return when(r.At)
	}
	return strings.Join(parts, " · ")
}

// muteSpans are the ways a project can be muted, as menus and settings
// name them.
func muteSpans() []struct{ span, label string } {
	return []struct{ span, label string }{
		{app.MuteHour, tx("静音 1 小时")},
		{app.MuteToday, tx("今天内静音")},
		{app.MuteForever, tx("一直静音")},
	}
}

// muteText says how long a project's mute holds.
func muteText(m app.ProjectMute, now time.Time) string {
	end := m.End()
	switch {
	case end.IsZero():
		return tx("已静音")
	case end.Equal(app.MuteUntil(app.MuteToday, now)):
		return tx("今天内静音")
	case startOfDay(end).Equal(startOfDay(now)):
		return fmt.Sprintf(tx("静音到 %s"), end.Format("15:04"))
	}
	return fmt.Sprintf(tx("静音到 %d月%d日 %s"), end.Month(), end.Day(), end.Format("15:04"))
}

// projectMuteKey is the key of a project shown in the window.
func (s *Shell) projectMuteKey(wsID string) string {
	return app.ProjectMuteKey(s.remote.activeID, wsID)
}

func (s *Shell) muteProject(key, name, span string) {
	now := s.nowTime()
	s.updateNotificationSettings(func(n *app.NotificationSettings) {
		n.MuteProject(key, name, app.MuteUntil(span, now), now)
	})
}

func (s *Shell) unmuteProject(key string) {
	now := s.nowTime()
	s.updateNotificationSettings(func(n *app.NotificationSettings) { n.UnmuteProject(key, now) })
}

// projectMuteMenu is a project menu's 通知 submenu.
func (s *Shell) projectMuteMenu(m *ui.Menu, wsID, name string) {
	key := s.projectMuteKey(wsID)
	now := s.nowTime()
	mute, muted := s.notificationSettings().ProjectMute(key, now)
	label := tx("通知静音")
	if muted {
		label = tx("通知静音") + " · " + muteText(mute, now)
	}
	m.Submenu(label, func(m *ui.Menu) {
		if muted {
			if m.Item(tx("取消静音")).Chosen() {
				s.unmuteProject(key)
			}
			m.Separator()
		}
		for _, sp := range muteSpans() {
			if m.Item(sp.label).Chosen() {
				s.muteProject(key, name, sp.span)
			}
		}
	})
}

// noticeFilterSettings are the settings' 按项目静音 and 其它设备的通知.
func (s *Shell) noticeFilterSettings(c *ui.Context, pal *palette) {
	cfg := s.notificationSettings()
	now := s.nowTime()
	settingsGroup(c, pal, tx("按项目静音"), func() {
		shown := map[string]bool{}
		for _, ws := range s.workspaces {
			key := s.projectMuteKey(ws.ID)
			shown[key] = true
			s.projectMuteRow(c, pal, key, s.wsName(ws), cfg, now)
		}
		// Projects of other devices, muted while they were shown.
		var rest []string
		for key, m := range cfg.MutedProjects {
			if !shown[key] && m.Active(now) {
				rest = append(rest, key)
			}
		}
		slices.Sort(rest)
		for _, key := range rest {
			name := cfg.MutedProjects[key].Name
			if name == "" {
				name = key
			}
			s.projectMuteRow(c, pal, key, name, cfg, now)
		}
		ui.Text(c, tx("静音期间不弹系统通知、不响提示音，通知仍记在窗口左侧铃铛的通知记录里。也可以在侧栏右键项目设置。")).FontSize(12).TextColor(pal.subtle).Wrap().Padding(12, 16)
	})
	settingsGroup(c, pal, tx("其它设备的通知"), func() {
		devices := s.noticeDevices(cfg)
		for _, d := range devices {
			on := !cfg.DeviceMuted(d.id)
			changed := false
			row := formField(c, d.name, tx("查看这台设备时，它的任务结束或等你处理会通知这台电脑。"), narrowForm(c), func() {
				changed = toggle(c, &on).Label(fmt.Sprintf(tx("%s开关"), d.name)).Disabled(!cfg.Enabled).Changed()
			}).Padding(12, 16).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
			if cfg.Enabled && (row.Cursor(ui.CursorPointer).Clicked() || changed) {
				id, name, muted := d.id, d.name, !cfg.DeviceMuted(d.id)
				s.updateNotificationSettings(func(n *app.NotificationSettings) { n.SetDeviceMuted(id, name, muted) })
			}
		}
		hint := tx("关掉的设备，它的通知不再弹出，也不记入通知记录。")
		if len(devices) == 0 {
			hint = tx("还没有配对其它设备。")
		}
		ui.Text(c, hint).FontSize(12).TextColor(pal.subtle).Wrap().Padding(12, 16)
	})
}

// projectMuteRow is a project's mute in the settings.
func (s *Shell) projectMuteRow(c *ui.Context, pal *palette, key, name string, cfg app.ResolvedNotificationSettings, now time.Time) {
	labels := []string{tx("不静音")}
	for _, sp := range muteSpans() {
		labels = append(labels, sp.label)
	}
	pick := labels[0]
	if m, ok := cfg.ProjectMute(key, now); ok {
		pick = muteText(m, now)
		if m.Until == 0 {
			pick = tx("一直静音")
		} else if !slices.Contains(labels, pick) {
			labels = slices.Insert(labels, 1, pick)
		}
	}
	was := pick
	formField(c, name, "", narrowForm(c), func() {
		if ui.Select(c.Key("mute:"+key), &pick, labels).Label(fmt.Sprintf(tx("「%s」的通知静音"), name)).Width(200).Changed() && pick != was {
			if pick == labels[0] {
				s.unmuteProject(key)
				return
			}
			for _, sp := range muteSpans() {
				if pick == sp.label {
					s.muteProject(key, name, sp.span)
				}
			}
		}
	}).Padding(8, 16).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
}

type noticeDevice struct{ id, name string }

// noticeDevices are the devices whose tasks can notify this computer:
// the paired computers and linked hosts, and those switched off that are
// not connected now.
func (s *Shell) noticeDevices(cfg app.ResolvedNotificationSettings) []noticeDevice {
	var out []noticeDevice
	seen := map[string]bool{"": true, s.hostID: true}
	add := func(id, name string) {
		if seen[id] {
			return
		}
		seen[id] = true
		out = append(out, noticeDevice{id, name})
	}
	for _, ps := range s.remote.peers {
		if !ps.Peer.ControllerOnly {
			add(ps.Peer.DeviceID, deviceTitle(ps.Peer.DeviceName))
		}
	}
	for _, target := range s.linkTargets() {
		if rc := s.links.sessions[target].client; rc != nil {
			add(rc.DeviceID, target.Label())
		}
	}
	var gone []noticeDevice
	for id, name := range cfg.MutedDevices {
		if !seen[id] {
			if name == "" {
				name = id
			}
			gone = append(gone, noticeDevice{id, name})
		}
	}
	slices.SortFunc(gone, func(a, b noticeDevice) int { return strings.Compare(a.name, b.name) })
	return append(out, gone...)
}
