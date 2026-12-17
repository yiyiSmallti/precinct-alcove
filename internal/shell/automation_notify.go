package shell

// deviceNote is the "plugin" of notifications that are Alcove's own, with no
// conversation of a plugin behind them: a click only raises the window.
const deviceNote = "alcove:device"

// NotifyDevice is the app's system notification. Config takes it before the
// window, and with it s.Notify, is there.
func (s *Shell) NotifyDevice(title, body string) {
	s.mu.Lock()
	notify := s.Notify
	s.mu.Unlock()
	if notify != nil {
		notify(deviceNote, plainText(title, 60), "", plainText(body, 200))
	}
}

// CanNotifyDevice reports whether NotifyDevice shows anything: the system may
// have no notifications (an app that is not packaged), or the window is not
// up yet.
func (s *Shell) CanNotifyDevice() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Notify != nil
}

// SetNotify sets Notify once the window is up: the app may be asking for a
// notification already.
func (s *Shell) SetNotify(notify func(plugin, title, subtitle, body string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Notify = notify
}
