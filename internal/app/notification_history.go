package app

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// The notification history keeps at most this many entries, none older
// than NotificationHistoryAge.
const (
	NotificationHistoryMax = 200
	NotificationHistoryAge = 7 * 24 * time.Hour
)

// NotificationRecord is one notification as the history keeps it, with
// what opens when it is clicked.
type NotificationRecord struct {
	ID       string    `json:"id"`
	At       time.Time `json:"at"`
	Kind     string    `json:"kind,omitempty"` // complete, waiting, bell or general
	Title    string    `json:"title,omitempty"`
	Subtitle string    `json:"subtitle,omitempty"`
	Body     string    `json:"body,omitempty"`
	// Device is the device the task runs on, "" for this computer, with
	// its name as it was then.
	Device     string `json:"device,omitempty"`
	DeviceName string `json:"deviceName,omitempty"`
	Workspace  string `json:"workspace,omitempty"`
	// What a click opens: a task, a plugin's conversation, or an entry of
	// 等你处理.
	Session string `json:"session,omitempty"`
	Plugin  string `json:"plugin,omitempty"`
	Pending string `json:"pending,omitempty"`
	// Muted: the project was muted, so it never showed nor sounded.
	Muted bool `json:"muted,omitempty"`
	Read  bool `json:"read,omitempty"`
}

// NotificationHistory is the notifications of the last days, newest first.
type NotificationHistory struct {
	Items []NotificationRecord `json:"items"`
}

// Add puts r first and trims the history.
func (h *NotificationHistory) Add(r NotificationRecord, now time.Time) {
	h.Items = append([]NotificationRecord{r}, h.Items...)
	h.Prune(now)
}

// Prune drops entries older than NotificationHistoryAge and those past
// NotificationHistoryMax; it reports whether any went.
func (h *NotificationHistory) Prune(now time.Time) bool {
	n := len(h.Items)
	cut := now.Add(-NotificationHistoryAge)
	h.Items = slices.DeleteFunc(h.Items, func(r NotificationRecord) bool { return r.At.Before(cut) })
	if len(h.Items) > NotificationHistoryMax {
		h.Items = h.Items[:NotificationHistoryMax]
	}
	return len(h.Items) != n
}

// Merge adds what another copy of the history holds (the one read from
// disk, while entries already came in), each entry once, newest first.
func (h *NotificationHistory) Merge(other []NotificationRecord, now time.Time) {
	seen := make(map[string]bool, len(h.Items))
	for _, r := range h.Items {
		seen[r.ID] = true
	}
	for _, r := range other {
		if !seen[r.ID] {
			h.Items = append(h.Items, r)
		}
	}
	slices.SortStableFunc(h.Items, func(a, b NotificationRecord) int { return b.At.Compare(a.At) })
	h.Prune(now)
}

// Find is the entry with id.
func (h *NotificationHistory) Find(id string) (NotificationRecord, bool) {
	for _, r := range h.Items {
		if r.ID == id {
			return r, true
		}
	}
	return NotificationRecord{}, false
}

// SetRead marks the entry id read or unread; it reports a change.
func (h *NotificationHistory) SetRead(id string, read bool) bool {
	for i := range h.Items {
		if h.Items[i].ID == id {
			if h.Items[i].Read == read {
				return false
			}
			h.Items[i].Read = read
			return true
		}
	}
	return false
}

// MarkAllRead marks every entry read; it reports a change.
func (h *NotificationHistory) MarkAllRead() bool {
	changed := false
	for i := range h.Items {
		if !h.Items[i].Read {
			h.Items[i].Read, changed = true, true
		}
	}
	return changed
}

// Remove drops the entry id; it reports a change.
func (h *NotificationHistory) Remove(id string) bool {
	n := len(h.Items)
	h.Items = slices.DeleteFunc(h.Items, func(r NotificationRecord) bool { return r.ID == id })
	return len(h.Items) != n
}

// Unread counts the unread entries still kept at now.
func (h *NotificationHistory) Unread(now time.Time) int {
	cut := now.Add(-NotificationHistoryAge)
	n := 0
	for i, r := range h.Items {
		if i >= NotificationHistoryMax {
			break
		}
		if !r.Read && !r.At.Before(cut) {
			n++
		}
	}
	return n
}

func (a *App) notificationHistoryPath() string {
	return filepath.Join(a.Layout.Root, "notification-history.json")
}

// LoadNotificationHistory reads this computer's notification history; a
// missing file is an empty history.
func (a *App) LoadNotificationHistory() (NotificationHistory, error) {
	var h NotificationHistory
	b, err := os.ReadFile(a.notificationHistoryPath())
	if errors.Is(err, os.ErrNotExist) {
		return h, nil
	}
	if err != nil {
		return h, err
	}
	if err := json.Unmarshal(b, &h); err != nil {
		return NotificationHistory{}, err
	}
	return h, nil
}

// SaveNotificationHistory writes this computer's notification history.
func (a *App) SaveNotificationHistory(h NotificationHistory) error {
	if h.Items == nil {
		h.Items = []NotificationRecord{}
	}
	return fsutil.WriteJSON(a.notificationHistoryPath(), h, 0600)
}
