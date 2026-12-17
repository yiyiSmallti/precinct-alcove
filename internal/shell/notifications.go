package shell

import (
	"errors"
	"fmt"
	"log"
	"sync"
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
	cooldownMu   sync.Mutex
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
	n.cooldownMu.Lock()
	defer n.cooldownMu.Unlock()
	if n.cooldowns == nil {
		n.cooldowns = map[string]time.Time{}
	}
	if last, ok := n.cooldowns[key]; ok {
		diff := now.Sub(last)
		if diff < 0 {
			diff = -diff
		}
		if diff < notificationCooldown {
			return false
		}
	}
	n.cooldowns[key] = now
	if len(n.cooldowns) > maxNotificationCooldown {
		for k, ts := range n.cooldowns {
			diff := now.Sub(ts)
			if diff < 0 {
				diff = -diff
			}
			if diff >= notificationCooldown {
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
	if s.isRemote() && s.remote.local != nil {
		return s.remote.local.settings.Notifications.Resolve()
	}
	return s.settings.Notifications.Resolve()
}

func (s *Shell) updateNotificationSettings(fn func(*app.NotificationSettings)) {
	if s.isRemote() {
		if s.remote.local != nil {
			fn(&s.remote.local.settings.Notifications)
		}
	} else {
		fn(&s.settings.Notifications)
	}
	s.syncDockBadge(false)
	if s.App == nil {
		return
	}
	s.saves.pending.Add(1)
	go func() {
		defer s.saves.pending.Done()
		s.settingsSave.Lock()
		defer s.settingsSave.Unlock()
		st, err := s.App.Settings()
		if err == nil {
			fn(&st.Notifications)
			err = s.App.SaveSettings(st)
		}
		if err != nil {
			s.post(func() { s.notice = "保存通知设置失败：" + describe(err) })
		}
	}()
}

// OpenTaskSession brings the window to the task owning sessionID (for example,
// when the user clicks a macOS/Windows desktop notification).
func (s *Shell) OpenTaskSession(sessionID string) {
	if sessionID == "" {
		return
	}
	s.post(func() {
		if v, tk := s.alertTask(sessionID); v != nil && tk != nil {
			s.openTask(v, tk.meta.ID)
			return
		}
		for _, w := range s.workspaces {
			v := s.views[w.ID]
			if v == nil {
				continue
			}
			for _, meta := range s.index[w.ID] {
				if meta.ID == sessionID {
					s.openTask(v, meta.ID)
					return
				}
			}
		}
	})
}

func (s *Shell) soundPlayer() func(sound, customPath string, volume int) error {
	if s.notifications.playSoundFn != nil {
		return s.notifications.playSoundFn
	}
	return playNotificationSound
}

func (s *Shell) dispatchDesktopNotification(req DesktopNotification, cfg app.ResolvedNotificationSettings, allowFallback bool) {
	notify := s.DesktopNotify
	play := s.soundPlayer()
	go func() {
		var err error
		if notify != nil {
			err = notify(req)
		} else if allowFallback {
			err = desktopAlertWithOptions(req)
		} else {
			return
		}
		if err != nil {
			if !errors.Is(err, mygo.ErrNotificationsDenied) {
				log.Printf("notification: %v", err)
			}
			return
		}
		if app.UsesCustomNotificationSound(cfg.Sound) {
			if serr := play(cfg.Sound, cfg.CustomSoundPath, cfg.Volume); serr != nil {
				log.Printf("notification sound: %v", serr)
			}
		}
	}()
}

// notifyTaskAlert delivers a desktop notification for a task alert when the
// user's notification settings permit it.
func (s *Shell) notifyTaskAlert(alert mesh.TaskAlert) {
	cfg := s.notificationSettings()
	appFocused := s.Active != nil && s.Active()
	if ok, _ := shouldDeliverDesktopNotification(cfg, alertCategory(alert.Kind), appFocused); !ok {
		return
	}
	if s.DesktopNotify == nil && s.Post == nil {
		return
	}
	if alert.Session != "" {
		key := "task:" + alert.Kind + ":" + alert.Session
		if !s.reserveNotificationCooldown(key, s.nowTime()) {
			return
		}
	}
	req := DesktopNotification{
		ID:     alert.ID,
		Title:  "Alcove",
		Body:   alert.Message,
		Group:  "alcove:task",
		Silent: cfg.Sound != app.NotificationSoundSystem,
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
	}
	s.dispatchDesktopNotification(req, cfg, s.Post != nil)
}

// notifyTerminalBell delivers a desktop notification when a terminal emits BEL
// and the user has enabled terminal bell notifications.
func (s *Shell) notifyTerminalBell(v *wsView, tk *taskView, gen int) {
	if v == nil || tk == nil || tk.term == nil || tk.term.gen != gen || tk.term.term == nil {
		return
	}
	cfg := s.notificationSettings()
	appFocused := s.Active != nil && s.Active()
	if ok, _ := shouldDeliverDesktopNotification(cfg, notifCategoryBell, appFocused); !ok {
		return
	}
	if s.DesktopNotify == nil && s.Post == nil {
		return
	}
	if !s.reserveNotificationCooldown("bell:"+v.ws.ID+":"+tk.meta.ID, s.nowTime()) {
		return
	}
	sid := tk.meta.ID
	req := DesktopNotification{
		ID:       "bell:" + sid,
		Title:    "「" + clipRunes(taskTitle(tk), 32) + "」终端响铃",
		Subtitle: s.wsName(v.ws),
		Body:     "终端发出响铃，点击查看任务",
		Group:    "ws:" + v.ws.ID,
		Silent:   cfg.Sound != app.NotificationSoundSystem,
		OnClick:  func() { s.OpenTaskSession(sid) },
	}
	s.dispatchDesktopNotification(req, cfg, s.Post != nil)
}

// deliverPluginNotification gates and sends a notification for a plugin inbox
// item or folder ask (called on the UI thread under s.mu).
func (s *Shell) deliverPluginNotification(cat notifCategory, plugin, title, subtitle, body string, shown bool) {
	cfg := s.notificationSettings()
	appFocused := s.Active != nil && s.Active()
	if ok, _ := shouldDeliverDesktopNotification(cfg, cat, appFocused); !ok {
		return
	}
	if cfg.SuppressWhenFocused && shown && s.Active == nil {
		return
	}
	deliverPluginAlert(cfg, s.DesktopNotify, s.Notify, s.soundPlayer(), plugin, title, subtitle, body, func() { s.OpenInbox(plugin) })
}

func deliverPluginAlert(
	cfg app.ResolvedNotificationSettings,
	desktopNotify func(DesktopNotification) error,
	notify func(plugin, title, subtitle, body string),
	play func(sound, customPath string, volume int) error,
	plugin, title, subtitle, body string,
	onClick func(),
) {
	if desktopNotify != nil {
		req := DesktopNotification{
			Title:    title,
			Subtitle: subtitle,
			Body:     body,
			Group:    plugin,
			Silent:   cfg.Sound != app.NotificationSoundSystem,
			OnClick:  onClick,
		}
		go func() {
			if err := desktopNotify(req); err != nil {
				if !errors.Is(err, mygo.ErrNotificationsDenied) {
					log.Printf("notification: %v", err)
				}
				return
			}
			if app.UsesCustomNotificationSound(cfg.Sound) {
				if serr := play(cfg.Sound, cfg.CustomSoundPath, cfg.Volume); serr != nil {
					log.Printf("notification sound: %v", serr)
				}
			}
		}()
		return
	}
	if notify == nil {
		return
	}
	go func() {
		notify(plugin, title, subtitle, body)
		if app.UsesCustomNotificationSound(cfg.Sound) {
			if err := play(cfg.Sound, cfg.CustomSoundPath, cfg.Volume); err != nil {
				log.Printf("notification sound: %v", err)
			}
		}
	}()
}

// sendTestNotification sends a test desktop notification from Settings.
func (s *Shell) sendTestNotification() {
	cfg := s.notificationSettings()
	if !cfg.Enabled {
		s.notifications.testStatus = "请先开启通知总开关"
		s.notifications.testErr = true
		return
	}
	s.notifications.testStatus = "正在发送测试通知…"
	s.notifications.testErr = false
	req := DesktopNotification{
		ID:     "alcove:test",
		Title:  "Alcove 通知已开启",
		Body:   "这是一条来自 Alcove 的测试通知。",
		Group:  "alcove:test",
		Silent: cfg.Sound != app.NotificationSoundSystem,
	}
	notify := s.DesktopNotify
	play := s.soundPlayer()
	go func() {
		var err error
		if notify != nil {
			err = notify(req)
		} else {
			err = desktopAlertWithOptions(req)
		}
		if err != nil {
			msg := "发送测试通知失败：" + describe(err)
			if errors.Is(err, mygo.ErrNotificationsDenied) {
				msg = "系统未允许 Alcove 发送通知，请在系统设置中开启通知权限"
			}
			s.post(func() {
				s.notifications.testStatus = msg
				s.notifications.testErr = true
			})
			return
		}
		if app.UsesCustomNotificationSound(cfg.Sound) {
			if serr := play(cfg.Sound, cfg.CustomSoundPath, cfg.Volume); serr != nil {
				s.post(func() {
					s.notifications.testStatus = "测试通知已发送，但提示音播放失败：" + describe(serr)
					s.notifications.testErr = true
				})
				return
			}
		}
		s.post(func() {
			s.notifications.testStatus = "已发送测试通知"
			s.notifications.testErr = false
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
	n := 0
	for _, c := range s.chats {
		n += c.unread
	}
	if s.notificationSettings().DockWaitingBadge {
		n += s.waitingSummary("").n
	}
	text := ""
	if n > 0 {
		text = fmt.Sprint(min(n, 99))
	}
	if !force && text == s.notifications.lastBadge {
		return
	}
	s.notifications.lastBadge = text
	go s.SetBadge(text)
}
