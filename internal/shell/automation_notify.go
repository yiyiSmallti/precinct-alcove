package shell

// deviceNote groups the notifications that are Alcove's own, with no
// conversation of a plugin behind them: a click only raises the window.
const deviceNote = "alcove:device"

// NotifyDevice is the app's system notification, under the user's
// notification settings like every other. Config takes it before the window,
// and with it the system's notifications, is there.
func (s *Shell) NotifyDevice(title, body string) {
	s.mu.Lock()
	d, active := s.desktopDelivery(), s.Active
	s.mu.Unlock()
	if d.show == nil {
		return
	}
	// Active asks the main thread, which may be waiting for s.mu or for the
	// caller: not under the lock, and not in the caller's way.
	go func() {
		focused := active != nil && active()
		if ok, _ := shouldDeliverDesktopNotification(d.cfg, notifCategoryGeneral, focused); ok {
			d.dispatch(DesktopNotification{Title: plainText(title, 60), Body: plainText(body, 200), Group: deviceNote})
		}
	}()
}

// CanNotifyDevice reports whether NotifyDevice shows anything: the system may
// have no notifications, the user may have turned them off, or the window is
// not up yet.
func (s *Shell) CanNotifyDevice() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.desktopDelivery()
	return d.show != nil && d.cfg.Enabled
}

// SetNotify sets DesktopNotify once the window is up: the app may be asking
// for a notification already.
func (s *Shell) SetNotify(notify func(DesktopNotification) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.DesktopNotify = notify
}
