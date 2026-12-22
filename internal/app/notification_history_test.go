package app

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/paths"
)

func TestMuteUntilAndExpiry(t *testing.T) {
	now := time.Date(2026, 12, 17, 15, 30, 0, 0, time.Local)
	if got := MuteUntil(MuteHour, now); !got.Equal(now.Add(time.Hour)) {
		t.Fatalf("hour = %v", got)
	}
	if got := MuteUntil(MuteToday, now); !got.Equal(time.Date(2026, 12, 18, 0, 0, 0, 0, time.Local)) {
		t.Fatalf("today = %v", got)
	}
	if got := MuteUntil(MuteForever, now); !got.IsZero() {
		t.Fatalf("forever = %v", got)
	}

	var n NotificationSettings
	key := ProjectMuteKey("", "ws-1")
	n.MuteProject(key, "示例", MuteUntil(MuteHour, now), now)
	r := n.Resolve()
	if !r.ProjectMuted(key, now.Add(59*time.Minute)) {
		t.Fatal("muted for an hour, not muted after 59 minutes")
	}
	if r.ProjectMuted(key, now.Add(time.Hour)) {
		t.Fatal("an hour's mute still holds after the hour")
	}
	if r.ProjectMuted(ProjectMuteKey("dev-a", "ws-1"), now) {
		t.Fatal("the same workspace id on another device is muted")
	}

	n.MuteProject("other", "其它", time.Time{}, now)
	if !n.Resolve().ProjectMuted("other", now.AddDate(5, 0, 0)) {
		t.Fatal("a mute for good ran out")
	}
	// Muting again drops mutes that have run out.
	n.MuteProject("third", "", MuteUntil(MuteToday, now), now.Add(2*time.Hour))
	if _, ok := n.MutedProjects[key]; ok {
		t.Fatal("an expired mute was kept")
	}
	n.UnmuteProject("other", now)
	n.UnmuteProject("third", now)
	if n.MutedProjects != nil {
		t.Fatalf("mutes left: %v", n.MutedProjects)
	}
}

func TestDeviceMute(t *testing.T) {
	var n NotificationSettings
	before := n.MutedDevices
	n.SetDeviceMuted("dev-a", "办公室的Mac", true)
	if before != nil {
		t.Fatal("map changed in place")
	}
	r := n.Resolve()
	if !r.DeviceMuted("dev-a") || r.DeviceMuted("dev-b") || r.DeviceMuted("") {
		t.Fatalf("muted devices = %v", n.MutedDevices)
	}
	old := n.MutedDevices
	n.SetDeviceMuted("dev-a", "", false)
	if n.MutedDevices != nil || old["dev-a"] != "办公室的Mac" {
		t.Fatalf("unmute: now %v, old %v", n.MutedDevices, old)
	}
}

func TestSaveNotificationSettingsDropsLiftedMutes(t *testing.T) {
	a := &App{Layout: paths.Layout{Root: t.TempDir()}}
	var n NotificationSettings
	now := time.Now()
	n.MuteProject("ws-1", "示例", time.Time{}, now)
	n.SetDeviceMuted("dev-a", "办公室的Mac", true)
	if err := a.SaveNotificationSettings(n); err != nil {
		t.Fatal(err)
	}
	read := func() map[string]json.RawMessage {
		b, err := os.ReadFile(a.Layout.Settings())
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Notifications map[string]json.RawMessage `json:"notifications"`
		}
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		return doc.Notifications
	}
	if f := read(); f["mutedProjects"] == nil || f["mutedDevices"] == nil {
		t.Fatalf("mutes not saved: %v", f)
	}
	n.UnmuteProject("ws-1", now)
	n.SetDeviceMuted("dev-a", "", false)
	if err := a.SaveNotificationSettings(n); err != nil {
		t.Fatal(err)
	}
	if f := read(); f["mutedProjects"] != nil || f["mutedDevices"] != nil {
		t.Fatalf("lifted mutes kept: %v", f)
	}
}

func TestNotificationHistoryLimits(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	var h NotificationHistory
	for i := range NotificationHistoryMax + 5 {
		h.Add(NotificationRecord{ID: fmt.Sprint(i), At: now.Add(time.Duration(i) * time.Second)}, now)
	}
	if len(h.Items) != NotificationHistoryMax {
		t.Fatalf("kept %d, want %d", len(h.Items), NotificationHistoryMax)
	}
	if h.Items[0].ID != fmt.Sprint(NotificationHistoryMax+4) || h.Items[len(h.Items)-1].ID != "5" {
		t.Fatalf("kept %s..%s, want newest first", h.Items[0].ID, h.Items[len(h.Items)-1].ID)
	}
	if got := h.Unread(now); got != NotificationHistoryMax {
		t.Fatalf("unread = %d", got)
	}

	// Entries older than a week go.
	h = NotificationHistory{}
	h.Add(NotificationRecord{ID: "old", At: now.Add(-NotificationHistoryAge - time.Minute)}, now.Add(-NotificationHistoryAge))
	h.Add(NotificationRecord{ID: "new", At: now}, now.Add(-time.Hour))
	if h.Unread(now) != 1 {
		t.Fatalf("an entry past a week counts as unread: %d", h.Unread(now))
	}
	if !h.Prune(now) || len(h.Items) != 1 || h.Items[0].ID != "new" {
		t.Fatalf("after prune: %+v", h.Items)
	}

	if !h.SetRead("new", true) || h.SetRead("new", true) || h.Unread(now) != 0 {
		t.Fatal("SetRead")
	}
	if !h.SetRead("new", false) || h.Unread(now) != 1 {
		t.Fatal("mark unread")
	}
	if !h.MarkAllRead() || h.Unread(now) != 0 {
		t.Fatal("MarkAllRead")
	}
	if !h.Remove("new") || len(h.Items) != 0 {
		t.Fatal("Remove")
	}
}

func TestNotificationHistoryPersistsAndMerges(t *testing.T) {
	a := &App{Layout: paths.Layout{Root: t.TempDir()}}
	if h, err := a.LoadNotificationHistory(); err != nil || len(h.Items) != 0 {
		t.Fatalf("missing file = %+v, %v", h, err)
	}
	now := time.Now().Round(0)
	saved := NotificationHistory{Items: []NotificationRecord{
		{ID: "b", At: now.Add(-time.Hour), Title: "修登录问题", Session: "chat-1", Read: true},
		{ID: "a", At: now.Add(-2 * time.Hour), Title: "跑测试", Device: "dev-a", DeviceName: "办公室的Mac", Muted: true},
	}}
	if err := a.SaveNotificationHistory(saved); err != nil {
		t.Fatal(err)
	}
	got, err := a.LoadNotificationHistory()
	if err != nil || len(got.Items) != 2 || got.Items[0].Title != "修登录问题" || !got.Items[0].Read || !got.Items[1].Muted || got.Items[1].DeviceName != "办公室的Mac" {
		t.Fatalf("load = %+v, %v", got, err)
	}
	// What came in before the file was read stays first.
	h := NotificationHistory{Items: []NotificationRecord{{ID: "c", At: now}, {ID: "b", At: now.Add(-time.Hour)}}}
	h.Merge(got.Items, now)
	if len(h.Items) != 3 || h.Items[0].ID != "c" || h.Items[1].ID != "b" || h.Items[2].ID != "a" {
		t.Fatalf("merge = %+v", h.Items)
	}
}
