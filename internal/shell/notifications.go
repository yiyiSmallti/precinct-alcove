package shell

import (
	"errors"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

const (
	notificationCooldown    = 5 * time.Second
	maxNotificationCooldown = 50
)

type notifCategory int

const (
	notifCategoryGeneral notifCategory = iota
	notifCategoryComplete
	notifCategoryWaiting
	notifCategoryBell
	notifCategoryTest
	notifCategoryDevice // has switches of its own, asked before
)

// notificationsUI holds notification settings view state, Dock badge dedupe,
// and burst cooldown tracking.
type notificationsUI struct {
	lastBadge    string
	testStatus   string
	testErr      bool
	pickingAudio bool
	saveVersion  atomic.Uint64
	savedVersion atomic.Uint64
	badgeMu      sync.Mutex
	badgeVersion atomic.Uint64
	cooldowns    map[string]time.Time
	playSoundFn  func(sound, customPath string, volume int) error
	history      noticeHistory // the bell's list (notification_center.go)
}

func alertCategory(kind string) notifCategory {
	switch kind {
	case mesh.AlertDone, mesh.AlertFailed, mesh.AlertStopped:
		return notifCategoryComplete
	case mesh.AlertApproval, mesh.AlertQuestion:
		return notifCategoryWaiting
	default:
		return notifCategoryGeneral
	}
}

func shouldDeliverDesktopNotification(cfg app.ResolvedNotificationSettings, cat notifCategory, appFocused bool) (bool, string) {
	if !cfg.Enabled {
		return false, "disabled"
	}
	if cat == notifCategoryTest {
		return true, ""
	}
	if !categoryAllowed(cfg, cat) {
		return false, "source-disabled"
	}
	if cfg.SuppressWhenFocused && appFocused {
		return false, "suppressed-focus"
	}
	return true, ""
}

// categoryAllowed reports whether the user wants notifications of cat at
// all, whatever the master switch says.
func categoryAllowed(cfg app.ResolvedNotificationSettings, cat notifCategory) bool {
	switch cat {
	case notifCategoryComplete:
		return cfg.AgentTaskComplete
	case notifCategoryWaiting:
		return cfg.AgentNeedsInput
	case notifCategoryBell:
		return cfg.TerminalBell
	case notifCategoryGeneral:
		// General news (a task starting or taking a follow-up, a plugin
		// message without buttons) has no switch of its own; with every
		// category off the user has asked for no event notifications at all.
		return cfg.AgentTaskComplete || cfg.AgentNeedsInput || cfg.TerminalBell
	}
	return true
}

func (s *Shell) nowTime() time.Time {
	if s.clock != nil {
		return s.clock()
	}
	return time.Now()
}

func (s *Shell) reserveNotificationCooldown(key string, now time.Time) bool {
	if key == "" {
		return true
	}
	n := &s.notifications
	if n.cooldowns == nil {
		n.cooldowns = map[string]time.Time{}
	}
	if last, ok := n.cooldowns[key]; ok {
		diff := now.Sub(last)
		if diff.Abs() < notificationCooldown {
			return false
		}
	}
	n.cooldowns[key] = now
	if len(n.cooldowns) > maxNotificationCooldown {
		for k, ts := range n.cooldowns {
			diff := now.Sub(ts)
			if diff.Abs() >= notificationCooldown {
				delete(n.cooldowns, k)
			}
		}
		for len(n.cooldowns) > maxNotificationCooldown {
			var oldestKey string
			var oldestAt time.Time
			for k, ts := range n.cooldowns {
				if oldestKey == "" || ts.Before(oldestAt) {
					oldestKey, oldestAt = k, ts
				}
			}
			delete(n.cooldowns, oldestKey)
		}
	}
	return true
}

func (s *Shell) notificationSettings() app.ResolvedNotificationSettings {
	cfg := s.localNotifications().Resolve()
	if !s.NotificationsEnabled() {
		cfg.Enabled = false
	}
	return cfg
}

func (s *Shell) localNotifications() *app.NotificationSettings {
	if s.isRemote() && s.remote.local != nil {
		return &s.remote.local.settings.Notifications
	}
	return &s.settings.Notifications
}

func (s *Shell) updateNotificationSettings(fn func(*app.NotificationSettings)) {
	prefs := s.localNotifications()
	fn(prefs)
	if prefs.Enabled != nil {
		st := s.deviceSettings()
		st.NotificationsEnabled = app.BoolPtr(*prefs.Enabled)
		s.notifOff.Store(!*prefs.Enabled)
	}
	s.syncDockBadge(false)
	if s.App == nil {
		return
	}

	// Each UI snapshot includes all earlier changes. Reject stale writers even
	// if goroutines acquire the lock in reverse, and never defer the write: a
	// delayed save could land after a reload has already read the older file.
	next := *prefs
	version := s.notifications.saveVersion.Add(1)
	s.saves.pending.Add(1)
	go func() {
		defer s.saves.pending.Done()
		s.settingsSave.Lock()
		if version != s.notifications.saveVersion.Load() {
			s.settingsSave.Unlock()
			return
		}
		err := s.App.SaveNotificationSettings(next)
		if err == nil {
			s.notifications.savedVersion.Store(version)
		}
		s.settingsSave.Unlock()
		if err != nil {
			s.post(func() {
				if version == s.notifications.saveVersion.Load() {
					s.notice = tx("保存通知设置失败：") + describe(err)
				}
			})
		}
	}()
}

// Local session ids are deliberately absent from mesh notifications.
// Resolve again on click, including workspaces that have no open view yet.
func (s *Shell) OpenTaskSession(sessionID string) {
	s.OpenTaskSessionOn("", sessionID)
}

// OpenTaskSessionOn opens the task a notification is about on its device:
// "" is this computer (the window's own state, switching back from another
// device), otherwise the device that sent the alert, such as the resident
// host or a remote computer being controlled.
func (s *Shell) OpenTaskSessionOn(deviceID, sessionID string) {
	if sessionID == "" {
		return
	}
	s.post(func() { s.openTaskSessionOnLocked(deviceID, sessionID) })
}

// openTaskSessionOnLocked is OpenTaskSessionOn on the UI thread, s.mu held.
func (s *Shell) openTaskSessionOnLocked(deviceID, sessionID string) {
	if deviceID == "" {
		if s.isRemote() {
			s.switchToDeviceLocked("")
		}
	} else if s.remote.activeID != deviceID {
		s.switchToDeviceLocked(deviceID)
		if s.remote.activeID != deviceID {
			if s.remote.switching {
				// The snapshot is still on its way: open the task once
				// it lists the device's views.
				s.remote.pendingTaskSession, s.remote.pendingTaskDevice = sessionID, deviceID
			}
			return
		}
	}
	s.remote.pendingTaskSession, s.remote.pendingTaskDevice = "", ""
	s.openTaskSessionLocked(sessionID)
}

// openTaskSessionLocked opens a task in the views currently shown. The caller
// holds s.mu.
func (s *Shell) openTaskSessionLocked(sessionID string) {
	s.diff = nil
	s.closeGitHistory()
	if v, tk := s.alertTask(sessionID); tk != nil {
		s.openTask(v, tk.meta.ID)
		return
	}
	for _, w := range s.workspaces {
		if s.indexed(w.ID, sessionID) {
			if v := s.view(w.ID); v != nil {
				s.openTask(v, sessionID)
				return
			}
		}
	}
	for _, row := range s.boardRows() {
		plugin := app.BoardPlugin
		if row.panel != nil {
			plugin = row.panel.Plugin
		}
		if row.tk == nil && app.TaskSessionID(plugin, row.id) == sessionID {
			s.page, s.taskSel = PageTasks, row.key
			s.clearBoardFilters()
			s.boardSearch = ""
			return
		}
	}
	s.notice = tx("找不到通知对应的任务，可能已被移除")
}

func (s *Shell) soundPlayer() func(sound, customPath string, volume int) error {
	return s.soundPlayerFor(false)
}

func (s *Shell) soundPlayerFor(preview bool) func(sound, customPath string, volume int) error {
	if s.notifications.playSoundFn != nil {
		return s.notifications.playSoundFn
	}
	if preview {
		return playNotificationSoundPreview
	}
	return playNotificationSound
}

// Every native banner uses the same silent flag. Play app-managed audio
// only after the OS accepts the notification, never on denial or failure.
type notificationDelivery struct {
	cfg  app.ResolvedNotificationSettings
	show func(DesktopNotification) error
	play func(string, string, int) error
}

func (s *Shell) desktopDelivery() notificationDelivery {
	d := notificationDelivery{s.notificationSettings(), s.DesktopNotify, s.soundPlayer()}
	if s.notifications.playSoundFn == nil {
		d.play = playNotificationSoundInFocus
	}
	if d.show == nil && s.Notify != nil {
		notify := s.Notify
		d.show = func(req DesktopNotification) error {
			notify(req.Group, req.Title, req.Subtitle, req.Body)
			return nil
		}
	}
	if d.show == nil && s.Post != nil {
		d.show = desktopAlertWithOptions
	}
	return d
}

func (d notificationDelivery) send(req DesktopNotification) (sent bool, err error) {
	if d.show == nil {
		return false, errors.New(tx("当前环境不支持系统通知"))
	}
	sound := d.cfg.Sound
	if app.UsesCustomNotificationSound(sound) && sound == app.NotificationSoundCustom && app.ValidateCustomSoundPath(d.cfg.CustomSoundPath) != nil {
		// The chosen file was moved or deleted, or is no longer valid: a
		// real notification must not stay silent forever. Fall back to the
		// system default tone unless the user muted the volume.
		if d.cfg.Volume <= 0 {
			sound = app.NotificationSoundNone
		} else {
			sound = app.NotificationSoundSystem
		}
		log.Printf("notification: 自定义提示音不可用，改用系统默认提示音：%q", d.cfg.CustomSoundPath)
	}
	req.Silent = sound != app.NotificationSoundSystem
	if err := d.show(req); err != nil {
		return false, err
	}
	if app.UsesCustomNotificationSound(sound) && d.cfg.Volume > 0 {
		return true, d.play(sound, d.cfg.CustomSoundPath, d.cfg.Volume)
	}
	return true, nil
}

func (d notificationDelivery) dispatch(req DesktopNotification) {
	if d.show == nil {
		return
	}
	go func() {
		if _, err := d.send(req); err != nil && !errors.Is(err, mygo.ErrNotificationsDenied) {
			log.Printf("notification: %v", err)
		}
	}()
}

func (s *Shell) notifyTerminalTurn(tk *taskView, waiting bool) {
	kind, message := mesh.AlertDone, "本轮处理已结束"
	if waiting {
		kind, message = mesh.AlertQuestion, "终端里的任务等你处理"
	}
	if !waiting {
		s.turnEnded(tk)
		s.noteTerminalTurn(tk)
	}
	s.notifyTaskAlert(mesh.TaskAlert{Session: tk.meta.ID, Kind: kind, Message: message})
}

// notifyTerminalWaiting tells of a terminal that starts to wait on the user,
// before its state is set. One wait is announced by more than one of the
// program's hooks, its OSC notice and its status report: the first that says
// why counts. A bell says nothing, so what follows it is still news.
func (s *Shell) notifyTerminalWaiting(tk *taskView) {
	if ts := tk.term; ts.needsTerminal && ts.why != "" {
		return
	}
	s.notifyTerminalTurn(tk, true)
}

// notifyTaskAlert delivers a desktop notification for a task alert when the
// user's notification settings permit it.
func (s *Shell) notifyTaskAlert(alert mesh.TaskAlert) {
	s.notifyTaskAlertFrom(alert, "")
}

// notifyTaskAlertFrom delivers a task alert; device is the remote device the
// alert came from, "" for this computer. The views shown belong to that
// device when device is set.
func (s *Shell) notifyTaskAlertFrom(alert mesh.TaskAlert, device string) {
	if s.execNoise(alert) {
		return
	}
	d := s.desktopDelivery()
	v, tk := s.alertTask(alert.Session)
	src := taskAlertSource(alert, device, v)
	if alert.Bot != "" && s.App != nil && s.App.Identity != nil {
		home := device
		if home == "" {
			home = s.App.Identity.ID
		}
		src.plugin = botPage(home, alert.Bot)
	}
	cat := alertCategory(alert.Kind)
	deliver, record, reason := s.noticeGate(d.cfg, cat, src)
	if !record && (!deliver || d.show == nil) {
		return
	}
	if alert.Session != "" {
		// notePanelTasks already delivers the actionable card, including
		// subsequent choices on the same task.
		if alert.Kind == mesh.AlertQuestion && device == "" && s.App != nil && s.App.OnPanelTasks != nil {
			for _, t := range s.waitingPanel() {
				if app.TaskSessionID(t.Plugin, t.ID) == alert.Session {
					return
				}
			}
		}
		prefix := "task:"
		if device != "" {
			prefix = "task:" + device + ":"
		}
		key := prefix + alert.Kind + ":" + alert.Session
		if deliver, record = s.noticeCooldown(key, deliver, record); !deliver && !record {
			return
		}
		// A bell rung for the same news adds nothing to it.
		s.noticeCooldown("bell:"+alert.Session, true, true)
	}
	req := DesktopNotification{
		ID:    alert.ID,
		Title: "Alcove",
		Body:  tx(alert.Message),
		Group: "alcove:task",
	}
	if tk != nil {
		req.ID = "task:" + tk.meta.ID
		req.Title = clipRunes(taskTitle(tk), 48)
		req.Subtitle = s.wsName(v.ws)
		req.Group = "ws:" + v.ws.ID
		// A bot's work is named after the bot and its card, not the
		// executor's step.
		if o, ok := s.ownerOf(v, tk); ok && o.ofBot() {
			req.Title = ownerTitle(o, tk, 40)
		}
	} else if it, ok := s.handCard("", alert.Session); ok {
		// An executor's task the window has not loaded.
		req.Title = ownerTitle(s.cardOwner(it), nil, 40)
	} else if o, ok := s.boardAlertCard(alert.Session); ok {
		req.Title = ownerTitle(o, nil, 40)
	} else if alert.Title != "" {
		req.Title = clipRunes(alert.Title, 60)
	}
	if alert.Session != "" {
		sid, origin := alert.Session, device
		req.OnClick = func() { s.OpenTaskSessionOn(origin, sid) }
	} else if alert.Kind == mesh.AlertApproval || alert.Kind == mesh.AlertQuestion {
		req.OnClick = func() { s.OpenInbox(waitingNote) }
	} else if src.plugin != "" {
		page := src.plugin
		req.OnClick = func() { s.OpenInbox(page) }
	} else if alert.Kind != "" {
		req.OnClick = func() { s.post(func() { s.page = PageTasks }) }
	}
	if record {
		s.recordNotice(cat, src, reason == "project-muted", &req)
	}
	if deliver && d.show != nil {
		d.dispatch(req)
	}
}

// notifyTerminalBell delivers a desktop notification when a terminal emits BEL
// and the user has enabled terminal bell notifications.
func (s *Shell) notifyTerminalBell(v *wsView, tk *taskView, gen int) {
	if v == nil || tk == nil || tk.term == nil || tk.term.gen != gen || tk.term.term == nil {
		return
	}
	d := s.desktopDelivery()
	src := noticeSource{ws: v.ws.ID, session: tk.meta.ID}
	if s.isRemote() && s.views[v.ws.ID] == v {
		src.device = s.remote.activeID
	}
	deliver, record, reason := s.noticeGate(d.cfg, notifCategoryBell, src)
	if !record && (!deliver || d.show == nil) {
		return
	}
	if deliver, record = s.noticeCooldown("bell:"+tk.meta.ID, deliver, record); !deliver && !record {
		return
	}
	sid, origin := tk.meta.ID, src.device
	req := DesktopNotification{
		ID:       "task:" + sid, // what the task says next replaces it
		Title:    fmt.Sprintf(tx("「%s」终端响铃"), clipRunes(taskTitle(tk), 32)),
		Subtitle: s.wsName(v.ws),
		Body:     tx("终端发出响铃，点击查看任务"),
		Group:    "ws:" + v.ws.ID,
		OnClick:  func() { s.OpenTaskSessionOn(origin, sid) },
	}
	if record {
		s.recordNotice(notifCategoryBell, src, reason == "project-muted", &req)
	}
	if deliver && d.show != nil {
		d.dispatch(req)
	}
}

// deliverPluginNotification gates and sends a notification for a plugin inbox
// item or folder ask (called on the UI thread under s.mu).
func (s *Shell) deliverPluginNotification(cat notifCategory, plugin, title, subtitle, body string, shown bool) {
	d := s.desktopDelivery()
	req := DesktopNotification{Title: title, Subtitle: subtitle, Body: body, Group: plugin, OnClick: func() { s.OpenInbox(plugin) }}
	if !s.takeNotice(d, cat, noticeSource{plugin: plugin}, &req) {
		return
	}
	if d.cfg.SuppressWhenFocused && shown && s.Active == nil {
		return
	}
	d.dispatch(req)
}

// sendTestNotification sends a test desktop notification from Settings.
func (s *Shell) sendTestNotification() {
	d := s.desktopDelivery()
	d.play = s.soundPlayer() // asked for: heard under a Focus too
	if ok, _ := shouldDeliverDesktopNotification(d.cfg, notifCategoryTest, false); !ok {
		s.notifications.testStatus = tx("请先开启通知总开关")
		s.notifications.testErr = true
		return
	}
	s.notifications.testStatus = tx("正在发送测试通知…")
	s.notifications.testErr = false
	go func() {
		sent, err := d.send(DesktopNotification{ID: "alcove:test", Title: tx("Alcove 通知已开启"), Body: tx("这是一条来自 Alcove 的测试通知。"), Group: "alcove:test"})
		s.post(func() {
			s.notifications.testErr = err != nil
			switch {
			case err == nil:
				s.notifications.testStatus = tx("已发送测试通知")
			case sent:
				s.notifications.testStatus = tx("测试通知已发送，但提示音播放失败：") + describe(err)
			case errors.Is(err, mygo.ErrNotificationsDenied):
				s.notifications.testStatus = tx("系统未允许 Alcove 发送通知，请在系统设置中开启通知权限")
			default:
				s.notifications.testStatus = tx("发送测试通知失败：") + describe(err)
			}
		})
	}()
}

func (s *Shell) previewNotificationSound(sound, customPath string, volume int) {
	if !app.UsesCustomNotificationSound(sound) {
		return
	}
	play := s.soundPlayerFor(true)
	go func() {
		if err := play(sound, customPath, volume); err != nil {
			s.post(func() {
				s.notifications.testStatus = tx("无法播放提示音：") + describe(err)
				s.notifications.testErr = true
			})
		}
	}()
}

// syncDockBadge updates the app icon badge with plugin unread messages plus
// (when enabled) the count of items waiting on the user.
func (s *Shell) syncDockBadge(force bool) {
	if s.SetBadge == nil {
		return
	}
	waiting := 0
	if s.notificationSettings().DockWaitingBadge {
		waiting = s.waitingSummary("").n
	}
	s.setDockBadge(waiting, force)
}

// The tray also supplies the local count when no window is drawing.
func (s *Shell) setDockBadge(waiting int, force bool) {
	if s.SetBadge == nil {
		return
	}
	n := 0
	for _, c := range s.chats {
		n += c.unread
	}
	if s.notificationSettings().DockWaitingBadge {
		n += waiting
	}
	text := ""
	if n > 0 {
		text = fmt.Sprint(min(n, 99))
	}
	if !force && text == s.notifications.lastBadge {
		return
	}
	s.notifications.lastBadge = text
	set := s.SetBadge
	version := s.notifications.badgeVersion.Add(1)
	go func() {
		s.notifications.badgeMu.Lock()
		defer s.notifications.badgeMu.Unlock()
		if version == s.notifications.badgeVersion.Load() {
			set(text)
		}
	}()
}
