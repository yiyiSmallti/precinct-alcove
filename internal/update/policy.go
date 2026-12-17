package update

import (
	"strings"
	"time"

	"github.com/egoist/mygo"
)

// Release channels for updates.
const (
	ChannelStable     = "stable"
	ChannelPrerelease = "prerelease"
)

// Automatic update modes.
const (
	ModeAuto   = "auto"   // check periodically and download automatically
	ModeNotify = "notify" // check periodically and prompt user to download
	ModeOff    = "off"    // manual check only
)

// DelayDayOptions are the selectable update delay options in days.
var DelayDayOptions = []int{0, 1, 3, 7, 14, 30}

// MaxDelayDays caps any persisted or hand-edited update delay value.
const MaxDelayDays = 90

// ChannelUpdater is implemented by Updaters that can switch between stable and
// prerelease update channels.
type ChannelUpdater interface {
	SetPrereleases(on bool)
}

// SetPrereleases switches the built-in updater between stable and prerelease feeds.
func (m *MyGo) SetPrereleases(on bool) { mygo.Updater.SetPrereleases(on) }

// NormalizeChannel maps any unknown or empty channel to ChannelStable.
func NormalizeChannel(ch string) string {
	switch strings.ToLower(strings.TrimSpace(ch)) {
	case ChannelPrerelease, "rc", "beta", "alpha":
		return ChannelPrerelease
	default:
		return ChannelStable
	}
}

// NormalizeMode resolves the effective update mode from the explicit mode field
// and legacy ManualUpdates boolean.
func NormalizeMode(mode string, legacyManual bool) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case ModeOff:
		return ModeOff
	case ModeNotify:
		return ModeNotify
	case ModeAuto:
		return ModeAuto
	default:
		if legacyManual {
			return ModeNotify
		}
		return ModeAuto
	}
}

// NormalizeDelayDays clamps days to [0, MaxDelayDays].
func NormalizeDelayDays(days int) int {
	if days <= 0 {
		return 0
	}
	if days > MaxDelayDays {
		return MaxDelayDays
	}
	return days
}

// ReleaseDelayStatus reports whether rel was published delayDays ago or
// longer, and when it will have been. A release without a date is not known
// to be old enough: it waits (availableAt is zero) until the user takes it.
func ReleaseDelayStatus(rel *Release, delayDays int, now time.Time) (ready bool, availableAt time.Time) {
	days := NormalizeDelayDays(delayDays)
	if rel == nil || days == 0 {
		return true, time.Time{}
	}
	if rel.Date.IsZero() {
		return false, time.Time{}
	}
	availableAt = rel.Date.Add(time.Duration(days) * 24 * time.Hour)
	return !now.Before(availableAt), availableAt
}
