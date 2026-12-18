package shell

import (
	"fmt"
	"log"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// noticeHistory is the notification history the bell lists, kept under
// s.mu and saved to disk in the background.
type noticeHistory struct {
	items  app.NotificationHistory
	loaded bool // read from disk: saves may go out
	dirty  bool // changed before it was read
	open   bool // the bell's list is out
	seq    atomic.Uint64
	save   atomic.Uint64
	saveMu sync.Mutex
}

// noticeSource is where a notification comes from: for the switches that
// keep it quiet, and for what its history entry opens.
type noticeSource struct {
	device  string // "" for this computer
	ws      string // the project, "" for a plugin's
	session string
	plugin  string // a plugin's conversation, or waitingNote
	pending string // an entry of 等你处理
}

// gateNotice decides what becomes of a notification: whether the system
// shows it (deliver) and whether the bell's history keeps it (record).
// A category switched off, or a device switched off, keeps nothing; a
// muted project is kept in the history, quiet.
func gateNotice(cfg app.ResolvedNotificationSettings, cat notifCategory, focused bool, src noticeSource, hostID string, now time.Time) (deliver, record bool, reason string) {
	if cat == notifCategoryTest {
		ok, why := shouldDeliverDesktopNotification(cfg, cat, focused)
		return ok, false, why
	}
	if !categoryAllowed(cfg, cat) {
		return false, false, "source-disabled"
	}
	// The resident host is this computer's own work, shown as 本机.
	if src.device != hostID && cfg.DeviceMuted(src.device) {
		return false, false, "device-muted"
	}
	if src.ws != "" && cfg.ProjectMuted(app.ProjectMuteKey(src.device, src.ws), now) {
		return false, true, "project-muted"
	}
	ok, why := shouldDeliverDesktopNotification(cfg, cat, focused)
	return ok, true, why
}

func noticeKind(cat notifCategory) string {
	switch cat {
	case notifCategoryComplete:
		return "complete"
	case notifCategoryWaiting:
		return "waiting"
	case notifCategoryBell:
		return "bell"
	}
	return "general"
}

// noticeGate is gateNotice for this window. The caller holds s.mu.
func (s *Shell) noticeGate(cfg app.ResolvedNotificationSettings, cat notifCategory, src noticeSource) (deliver, record bool, reason string) {
	focused := s.Active != nil && s.Active()
	return gateNotice(cfg, cat, focused, src, s.hostID, s.nowTime())
}

// noticeCooldown keeps a burst of the same news to one banner and one
// history entry. The two count apart: news kept quietly while the window
// was in front must not hold back the banner of the same news a moment
// later. The caller holds s.mu.
func (s *Shell) noticeCooldown(key string, deliver, record bool) (bool, bool) {
	now := s.nowTime()
	if deliver && !s.reserveNotificationCooldown(key, now) {
		return false, false
	}
	if record {
		record = s.reserveNotificationCooldown("history:"+key, now)
	}
	return deliver, record
}

// takeNotice gates req, keeps it in the history when it should be kept
// and reports whether the system should show it. The caller holds s.mu.
func (s *Shell) takeNotice(d notificationDelivery, cat notifCategory, src noticeSource, req *DesktopNotification) bool {
	deliver, record, reason := s.noticeGate(d.cfg, cat, src)
	if record {
		s.recordNotice(cat, src, reason == "project-muted", req)
	}
	return deliver && d.show != nil
}

// recordNotice puts req into the history; clicking the system notification
// then marks its entry read too. The caller holds s.mu.
func (s *Shell) recordNotice(cat notifCategory, src noticeSource, muted bool, req *DesktopNotification) {
	h := &s.notifications.history
	now := s.nowTime()
	r := app.NotificationRecord{
		ID:        fmt.Sprintf("n%d-%d", now.UnixNano(), h.seq.Add(1)),
		At:        now,
		Kind:      noticeKind(cat),
		Title:     req.Title,
		Subtitle:  req.Subtitle,
		Body:      req.Body,
		Device:    src.device,
		Workspace: src.ws,
		Session:   src.session,
		Plugin:    src.plugin,
		Pending:   src.pending,
		Muted:     muted,
	}
	if src.device != "" && src.device != s.hostID {
		r.DeviceName = s.deviceName(src.device)
	}
	h.items.Add(r, now)
	s.saveNotificationHistory()
	id, click := r.ID, req.OnClick
	req.OnClick = func() {
		s.post(func() { s.setNoticeRead(id, true) })
		if click != nil {
			click()
		}
	}
}

// deviceName is a paired device's name as the window writes it.
func (s *Shell) deviceName(id string) string {
	if id == s.remote.activeID && s.remote.activeName != "" {
		return s.remote.activeName
	}
	for _, ps := range s.remote.peers {
		if ps.Peer.DeviceID == id {
			return deviceTitle(ps.Peer.DeviceName)
		}
	}
	if name := s.localNotifications().MutedDevices[id]; name != "" {
		return name
	}
	return id
}

// taskAlertSource is where a task alert comes from; v is the alert's
// project when the window has it.
func taskAlertSource(alert mesh.TaskAlert, device string, v *wsView) noticeSource {
	src := noticeSource{device: device, session: alert.Session}
	if v != nil {
		src.ws = v.ws.ID
	}
	if alert.Session == "" && (alert.Kind == mesh.AlertApproval || alert.Kind == mesh.AlertQuestion) {
		src.plugin = waitingNote
	}
	return src
}

// setNoticeRead marks the history entry id read or unread. The caller
// holds s.mu.
func (s *Shell) setNoticeRead(id string, read bool) {
	if s.notifications.history.items.SetRead(id, read) {
		s.saveNotificationHistory()
	}
}

// markAllNoticesRead marks the whole history read. The caller holds s.mu.
func (s *Shell) markAllNoticesRead() {
	if s.notifications.history.items.MarkAllRead() {
		s.saveNotificationHistory()
	}
}

// removeNotice drops one entry of the history. The caller holds s.mu.
func (s *Shell) removeNotice(id string) {
	if s.notifications.history.items.Remove(id) {
		s.saveNotificationHistory()
	}
}

// clearNotices empties the history. The caller holds s.mu.
func (s *Shell) clearNotices() {
	h := &s.notifications.history
	if len(h.items.Items) == 0 {
		return
	}
	h.items.Items = nil
	s.saveNotificationHistory()
}

// unreadNotices is the count on the bell. The caller holds s.mu.
func (s *Shell) unreadNotices() int {
	return s.notifications.history.items.Unread(s.nowTime())
}

// openNotice opens what the history entry id is about and marks it read.
// The caller holds s.mu.
func (s *Shell) openNotice(id string) {
	h := &s.notifications.history
	r, ok := h.items.Find(id)
	if !ok {
		return
	}
	s.setNoticeRead(id, true)
	h.open = false
	switch {
	case r.Session != "":
		s.openTaskSessionOnLocked(r.Device, r.Session)
	case r.Pending != "":
		s.openPending(r.Pending)
	case r.Plugin != "":
		s.openInboxLocked(r.Plugin)
	default:
		s.page = PageTasks
	}
}

// loadNotificationHistory reads the history from disk and adds what came
// in meanwhile.
func (s *Shell) loadNotificationHistory() {
	if s.App == nil {
		return
	}
	a := s.App
	go func() {
		saved, err := a.LoadNotificationHistory()
		if err != nil {
			log.Printf("notification history: %v", err)
		}
		s.post(func() {
			h := &s.notifications.history
			h.items.Merge(saved.Items, s.nowTime())
			h.loaded = true
			if h.dirty || len(h.items.Items) != len(saved.Items) {
				h.dirty = false
				s.saveNotificationHistory()
			}
		})
	}()
}

// saveNotificationHistory writes a snapshot of the history in the
// background, the newest snapshot winning. The caller holds s.mu.
func (s *Shell) saveNotificationHistory() {
	h := &s.notifications.history
	if s.App == nil {
		return
	}
	if !h.loaded {
		// Writing now would lose what is on disk: it is written once read.
		h.dirty = true
		return
	}
	snap := app.NotificationHistory{Items: slices.Clone(h.items.Items)}
	version := h.save.Add(1)
	a := s.App
	s.saves.pending.Add(1)
	go func() {
		defer s.saves.pending.Done()
		h.saveMu.Lock()
		defer h.saveMu.Unlock()
		if version != h.save.Load() {
			return
		}
		if err := a.SaveNotificationHistory(snap); err != nil {
			log.Printf("notification history: %v", err)
		}
	}()
}
