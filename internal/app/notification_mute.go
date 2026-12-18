package app

import (
	"maps"
	"time"
)

// ProjectMute keeps one project's notifications quiet: no banner and no
// sound, though they still go into the notification history.
type ProjectMute struct {
	Name string `json:"name,omitempty"`
	// Until is when the mute ends, in Unix milliseconds; 0 is for good.
	Until int64 `json:"until,omitempty"`
}

// How long a project is muted for.
const (
	MuteHour    = "hour"
	MuteToday   = "today"
	MuteForever = "forever"
)

// MuteUntil is when a mute of the given span, starting at now, ends: an
// hour on, the end of now's day, or the zero time for good.
func MuteUntil(span string, now time.Time) time.Time {
	switch span {
	case MuteHour:
		return now.Add(time.Hour)
	case MuteToday:
		y, m, d := now.Date()
		return time.Date(y, m, d+1, 0, 0, 0, 0, now.Location())
	}
	return time.Time{}
}

// ProjectMuteKey names a project on a device ("" for this computer): two
// devices may have workspaces of the same id.
func ProjectMuteKey(device, workspace string) string {
	if device == "" {
		return workspace
	}
	return device + "/" + workspace
}

// Active reports whether the mute still holds at now.
func (m ProjectMute) Active(now time.Time) bool {
	return m.Until == 0 || now.UnixMilli() < m.Until
}

// End is when the mute ends, zero for good.
func (m ProjectMute) End() time.Time {
	if m.Until == 0 {
		return time.Time{}
	}
	return time.UnixMilli(m.Until)
}

// ProjectMute is the mute on the project key that holds at now.
func (n ResolvedNotificationSettings) ProjectMute(key string, now time.Time) (ProjectMute, bool) {
	m, ok := n.MutedProjects[key]
	if !ok || key == "" || !m.Active(now) {
		return ProjectMute{}, false
	}
	return m, true
}

// ProjectMuted reports whether the project key is muted at now.
func (n ResolvedNotificationSettings) ProjectMuted(key string, now time.Time) bool {
	_, ok := n.ProjectMute(key, now)
	return ok
}

// DeviceMuted reports whether notifications from the device are switched
// off on this computer. Devices are kept as a list of those switched off,
// so one paired later notifies until the user says otherwise.
func (n ResolvedNotificationSettings) DeviceMuted(device string) bool {
	if device == "" {
		return false
	}
	_, ok := n.MutedDevices[device]
	return ok
}

// MuteProject mutes the project key until until (zero: for good) and drops
// mutes that have run out. The map is replaced, never changed in place: a
// save in flight may be reading the old one.
func (n *NotificationSettings) MuteProject(key, name string, until, now time.Time) {
	next := make(map[string]ProjectMute, len(n.MutedProjects)+1)
	for k, m := range n.MutedProjects {
		if m.Active(now) {
			next[k] = m
		}
	}
	m := ProjectMute{Name: name}
	if !until.IsZero() {
		m.Until = until.UnixMilli()
	}
	next[key] = m
	n.MutedProjects = next
}

// UnmuteProject lifts the project key's mute and drops those run out.
func (n *NotificationSettings) UnmuteProject(key string, now time.Time) {
	next := make(map[string]ProjectMute, len(n.MutedProjects))
	for k, m := range n.MutedProjects {
		if k != key && m.Active(now) {
			next[k] = m
		}
	}
	if len(next) == 0 {
		next = nil
	}
	n.MutedProjects = next
}

// SetDeviceMuted switches the device's notifications off (muted) or back
// on; name is kept to list the device while it is not connected.
func (n *NotificationSettings) SetDeviceMuted(device, name string, muted bool) {
	next := maps.Clone(n.MutedDevices)
	if muted {
		if next == nil {
			next = map[string]string{}
		}
		next[device] = name
	} else {
		delete(next, device)
		if len(next) == 0 {
			next = nil
		}
	}
	n.MutedDevices = next
}
