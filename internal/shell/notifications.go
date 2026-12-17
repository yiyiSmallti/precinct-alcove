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
)

// notificationsUI holds notification settings view state, Dock badge dedupe,
// and burst cooldown tracking.
type notificationsUI struct {
	lastBadge    string
	testStatus   string
	testErr      bool
	pickingAudio bool
	saveVersion  atomic.Uint64
	badgeMu      sync.Mutex
	badgeVersion atomic.Uint64
	cooldowns    map[string]time.Time
	playSoundFn  func(sound, customPath string, volume int) error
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
	switch cat {
	case notifCategoryComplete:
		if !cfg.AgentTaskComplete {
			return false, "source-disabled"
		}
	case notifCategoryWaiting:
		if !cfg.AgentNeedsInput {
			return false, "source-disabled"
		}
	case notifCategoryBell:
		if !cfg.TerminalBell {
			return false, "source-disabled"
		}
	}
	if cfg.SuppressWhenFocused && appFocused {
		return false, "suppressed-focus"
	}
	return true, ""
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
	return s.localNotifications().Resolve()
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
	s.syncDockBadge(false)
	if s.App == nil {
		return
	}

	// Each UI snapshot includes all earlier changes. Coalesce slider events
	// and reject stale writers even if goroutines acquire the lock in reverse.
	next := *prefs
	version := s.notifications.saveVersion.Add(1)
	s.saves.pending.Add(1)
	go func() {
		defer s.saves.pending.Done()
		time.Sleep(120 * time.Millisecond)
		s.settingsSave.Lock()
		if version != s.notifications.saveVersion.Load() {
			s.settingsSave.Unlock()
			return
		}
		err := s.App.SaveNotificationSettings(next)
		s.settingsSave.Unlock()
		if err != nil {
			s.post(func() {
				if version == s.notifications.saveVersion.Load() {
					s.notice = "保存通知设置失败：" + describe(err)
				}
			})
		}
	}()
}

// Local session ids are deliberately absent from mesh notifications.
// Resolve again on click, including workspaces that have no open view yet.
func (s *Shell) OpenTaskSession(sessionID string) {
	if sessionID == "" {
		return
	}
	s.post(func() {
		if s.isRemote() && s.remote.local != nil {
			s.switchToDeviceLocked("")
		}
		s.diff = nil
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
				s.panelFilter, s.botFilter, s.boardWS, s.boardSearch = "", "", "", ""
				return
			}
		}
		s.notice = "找不到通知对应的任务，可能已被移除"
	})
}

func (s *Shell) soundPlayer() func(sound, customPath string, volume int) error {
	if s.notifications.playSoundFn != nil {
		return s.notifications.playSoundFn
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
		return false, errors.New("当前环境不支持系统通知")
	}
	req.Silent = d.cfg.Sound != app.NotificationSoundSystem
	if err := d.show(req); err != nil {
		return false, err
	}
	if app.UsesCustomNotificationSound(d.cfg.Sound) && d.cfg.Volume > 0 {
		return true, d.play(d.cfg.Sound, d.cfg.CustomSoundPath, d.cfg.Volume)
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
	d := s.desktopDelivery()
	appFocused := s.Active != nil && s.Active()
	if ok, _ := shouldDeliverDesktopNotification(d.cfg, alertCategory(alert.Kind), appFocused); !ok {
		return
	}
	if d.show == nil {
		return
	}
	if alert.Session != "" {
		// notePanelTasks already delivers the actionable card, including
		// subsequent choices on the same task.
		if alert.Kind == mesh.AlertQuestion && s.App != nil && s.App.OnPanelTasks != nil {
			for _, t := range s.waitingPanel() {
				if app.TaskSessionID(t.Plugin, t.ID) == alert.Session {
					return
				}
			}
		}
		key := "task:" + alert.Kind + ":" + alert.Session
		if !s.reserveNotificationCooldown(key, s.nowTime()) {
			return
		}
		// A bell rung for the same news adds nothing to it.
		s.reserveNotificationCooldown("bell:"+alert.Session, s.nowTime())
	}
	req := DesktopNotification{
		ID:    alert.ID,
		Title: "Alcove",
		Body:  alert.Message,
		Group: "alcove:task",
	}
	if v, tk := s.alertTask(alert.Session); tk != nil {
		req.ID = "task:" + tk.meta.ID
		req.Title = clipRunes(taskTitle(tk), 48)
		req.Subtitle = s.wsName(v.ws)
		req.Group = "ws:" + v.ws.ID
	}
	if alert.Session != "" {
		sid := alert.Session
		req.OnClick = func() { s.OpenTaskSession(sid) }
	} else if alert.Kind == mesh.AlertApproval || alert.Kind == mesh.AlertQuestion {
		req.OnClick = func() { s.OpenInbox(waitingNote) }
	} else if alert.Kind != "" {
		req.OnClick = func() { s.post(func() { s.page = PageTasks }) }
	}
	d.dispatch(req)
}

// notifyTerminalBell delivers a desktop notification when a terminal emits BEL
// and the user has enabled terminal bell notifications.
func (s *Shell) notifyTerminalBell(v *wsView, tk *taskView, gen int) {
	if v == nil || tk == nil || tk.term == nil || tk.term.gen != gen || tk.term.term == nil {
		return
	}
	d := s.desktopDelivery()
	appFocused := s.Active != nil && s.Active()
	if ok, _ := shouldDeliverDesktopNotification(d.cfg, notifCategoryBell, appFocused); !ok {
		return
	}
	if d.show == nil {
		return
	}
	if !s.reserveNotificationCooldown("bell:"+tk.meta.ID, s.nowTime()) {
		return
	}
	sid := tk.meta.ID
	req := DesktopNotification{
		ID:       "task:" + sid, // what the task says next replaces it
		Title:    "「" + clipRunes(taskTitle(tk), 32) + "」终端响铃",
		Subtitle: s.wsName(v.ws),
		Body:     "终端发出响铃，点击查看任务",
		Group:    "ws:" + v.ws.ID,
		OnClick:  func() { s.OpenTaskSession(sid) },
	}
	d.dispatch(req)
}

// deliverPluginNotification gates and sends a notification for a plugin inbox
// item or folder ask (called on the UI thread under s.mu).
func (s *Shell) deliverPluginNotification(cat notifCategory, plugin, title, subtitle, body string, shown bool) {
	d := s.desktopDelivery()
	appFocused := s.Active != nil && s.Active()
	if ok, _ := shouldDeliverDesktopNotification(d.cfg, cat, appFocused); !ok {
		return
	}
	if d.cfg.SuppressWhenFocused && shown && s.Active == nil {
		return
	}
	d.dispatch(DesktopNotification{Title: title, Subtitle: subtitle, Body: body, Group: plugin, OnClick: func() { s.OpenInbox(plugin) }})
}

// sendTestNotification sends a test desktop notification from Settings.
func (s *Shell) sendTestNotification() {
	d := s.desktopDelivery()
	d.play = s.soundPlayer() // asked for: heard under a Focus too
	if ok, _ := shouldDeliverDesktopNotification(d.cfg, notifCategoryTest, false); !ok {
		s.notifications.testStatus = "请先开启通知总开关"
		s.notifications.testErr = true
		return
	}
	s.notifications.testStatus = "正在发送测试通知…"
	s.notifications.testErr = false
	go func() {
		sent, err := d.send(DesktopNotification{ID: "alcove:test", Title: "Alcove 通知已开启", Body: "这是一条来自 Alcove 的测试通知。", Group: "alcove:test"})
		s.post(func() {
			s.notifications.testErr = err != nil
			switch {
			case err == nil:
				s.notifications.testStatus = "已发送测试通知"
			case sent:
				s.notifications.testStatus = "测试通知已发送，但提示音播放失败：" + describe(err)
			case errors.Is(err, mygo.ErrNotificationsDenied):
				s.notifications.testStatus = "系统未允许 Alcove 发送通知，请在系统设置中开启通知权限"
			default:
				s.notifications.testStatus = "发送测试通知失败：" + describe(err)
			}
		})
	}()
}

func (s *Shell) previewNotificationSound(sound, customPath string, volume int) {
	if !app.UsesCustomNotificationSound(sound) {
		return
	}
	play := s.soundPlayer()
	go func() {
		if err := play(sound, customPath, volume); err != nil {
			s.post(func() {
				s.notifications.testStatus = "无法播放提示音：" + describe(err)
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
		s.withLocalState(func() { waiting = s.waitingSummary("").n })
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
