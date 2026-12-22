package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// Notification sound identifiers.
const (
	NotificationSoundSystem  = "system"
	NotificationSoundNone    = "none"
	NotificationSoundTwoTone = "two-tone"
	NotificationSoundBong    = "bong"
	NotificationSoundThump   = "thump"
	NotificationSoundBlip    = "blip"
	NotificationSoundSonar   = "sonar"
	NotificationSoundBlop    = "blop"
	NotificationSoundDing    = "ding"
	NotificationSoundClack   = "clack"
	NotificationSoundBeep    = "beep"
	NotificationSoundCustom  = "custom"

	DefaultNotificationVolume = 100
	MaxCustomSoundBytes       = 10 << 20 // 10 MiB
)

// NotificationSoundOption describes one selectable notification sound.
type NotificationSoundOption struct {
	ID    string
	Label string
}

var builtInNotificationSounds = []NotificationSoundOption{
	{ID: NotificationSoundSystem, Label: "系统默认"},
	{ID: NotificationSoundNone, Label: "静音"},
	{ID: NotificationSoundTwoTone, Label: "双音"},
	{ID: NotificationSoundBong, Label: "钟声"},
	{ID: NotificationSoundThump, Label: "低音"},
	{ID: NotificationSoundBlip, Label: "短促"},
	{ID: NotificationSoundSonar, Label: "声呐"},
	{ID: NotificationSoundBlop, Label: "水滴"},
	{ID: NotificationSoundDing, Label: "清脆"},
	{ID: NotificationSoundClack, Label: "轻敲"},
	{ID: NotificationSoundBeep, Label: "蜂鸣"},
}

var supportedSoundExts = map[string]bool{
	".wav":  true,
	".mp3":  true,
	".m4a":  true,
	".aiff": true,
	".aif":  true,
	".aac":  true,
	".ogg":  true,
	".flac": true,
}

// BuiltInNotificationSounds returns the built-in notification sound choices.
func BuiltInNotificationSounds() []NotificationSoundOption {
	return append([]NotificationSoundOption(nil), builtInNotificationSounds...)
}

// NotificationSettings stores desktop notification preferences in settings.json.
// Pointer fields distinguish omitted keys (which take Orca-aligned defaults)
// from explicit false or 0 values.
type NotificationSettings struct {
	Enabled             *bool  `json:"enabled,omitempty"`
	AgentTaskComplete   *bool  `json:"agentTaskComplete,omitempty"`
	AgentNeedsInput     *bool  `json:"agentNeedsInput,omitempty"`
	TerminalBell        *bool  `json:"terminalBell,omitempty"`
	SuppressWhenFocused *bool  `json:"suppressWhenFocused,omitempty"`
	Sound               string `json:"sound,omitempty"`
	CustomSoundPath     string `json:"customSoundPath,omitempty"`
	Volume              *int   `json:"volume,omitempty"`
	DockWaitingBadge    *bool  `json:"dockWaitingBadge,omitempty"`
	// News about this computer and the user's other devices.
	DiskLow      *bool `json:"diskLow,omitempty"`
	ChatLarge    *bool `json:"chatLarge,omitempty"`
	HiddenTabs   *bool `json:"hiddenTabs,omitempty"`
	DeviceStatus *bool `json:"deviceStatus,omitempty"`
	// Projects and devices whose notifications stay quiet (notification_mute.go).
	MutedProjects map[string]ProjectMute `json:"mutedProjects,omitempty"`
	MutedDevices  map[string]string      `json:"mutedDevices,omitempty"`
}

// ResolvedNotificationSettings holds NotificationSettings with all defaults applied.
type ResolvedNotificationSettings struct {
	Enabled             bool
	AgentTaskComplete   bool
	AgentNeedsInput     bool
	TerminalBell        bool
	SuppressWhenFocused bool
	Sound               string
	CustomSoundPath     string
	Volume              int
	DockWaitingBadge    bool
	DiskLow             bool
	ChatLarge           bool
	HiddenTabs          bool
	DeviceStatus        bool
	MutedProjects       map[string]ProjectMute
	MutedDevices        map[string]string
}

// BoolPtr returns a pointer to v.
func BoolPtr(v bool) *bool { return &v }

// IntPtr returns a pointer to v.
func IntPtr(v int) *int { return &v }

func boolOr(p *bool, def bool) bool {
	if p == nil {
		return def
	}
	return *p
}

// Resolve applies default values and bounds to n.
func (n NotificationSettings) Resolve() ResolvedNotificationSettings {
	customPath := strings.TrimSpace(n.CustomSoundPath)
	sound := strings.TrimSpace(n.Sound)
	if sound == "" {
		if customPath != "" {
			sound = NotificationSoundCustom
		} else {
			sound = NotificationSoundSystem
		}
	}
	if !IsValidNotificationSound(sound) || (sound == NotificationSoundCustom && customPath == "") {
		sound = NotificationSoundSystem
	}
	vol := DefaultNotificationVolume
	if n.Volume != nil {
		vol = ClampNotificationVolume(*n.Volume)
	}
	return ResolvedNotificationSettings{
		Enabled:             boolOr(n.Enabled, true),
		AgentTaskComplete:   boolOr(n.AgentTaskComplete, true),
		AgentNeedsInput:     boolOr(n.AgentNeedsInput, true),
		TerminalBell:        boolOr(n.TerminalBell, false),
		SuppressWhenFocused: boolOr(n.SuppressWhenFocused, true),
		Sound:               sound,
		CustomSoundPath:     customPath,
		Volume:              vol,
		DockWaitingBadge:    boolOr(n.DockWaitingBadge, false),
		DiskLow:             boolOr(n.DiskLow, false),
		ChatLarge:           boolOr(n.ChatLarge, false),
		HiddenTabs:          boolOr(n.HiddenTabs, false),
		DeviceStatus:        boolOr(n.DeviceStatus, false),
		MutedProjects:       n.MutedProjects,
		MutedDevices:        n.MutedDevices,
	}
}

// ClampNotificationVolume clamps volume into [0, 100].
func ClampNotificationVolume(v int) int {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

// UsesCustomNotificationSound reports whether sound plays an app-managed audio
// tone or file rather than letting the OS play its default or staying silent.
func UsesCustomNotificationSound(sound string) bool {
	return sound != "" && sound != NotificationSoundSystem && sound != NotificationSoundNone
}

// IsValidNotificationSound reports whether id is a known notification sound.
func IsValidNotificationSound(id string) bool {
	if id == NotificationSoundCustom {
		return true
	}
	for _, opt := range builtInNotificationSounds {
		if opt.ID == id {
			return true
		}
	}
	return false
}

// IsSupportedNotificationSoundExt reports whether ext (case-insensitive) is an
// accepted custom notification audio file extension.
func IsSupportedNotificationSoundExt(ext string) bool {
	return supportedSoundExts[strings.ToLower(ext)]
}

// ValidateCustomSoundPath verifies that path is an existing regular audio file
// within size limits.
func ValidateCustomSoundPath(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return errors.New("未选择自定义提示音文件")
	}
	cleaned := filepath.Clean(path)
	if !filepath.IsAbs(cleaned) {
		return errors.New("自定义提示音路径必须是绝对路径")
	}
	if !IsSupportedNotificationSoundExt(filepath.Ext(cleaned)) {
		return fmt.Errorf("不支持的音频格式：%s", filepath.Ext(cleaned))
	}
	info, err := os.Stat(cleaned)
	if err != nil {
		return errors.New("找不到指定的提示音文件")
	}
	if !info.Mode().IsRegular() {
		return errors.New("指定的提示音路径不是普通文件")
	}
	if info.Size() == 0 {
		return errors.New("提示音文件为空")
	}
	if info.Size() > MaxCustomSoundBytes {
		return errors.New("提示音文件不能超过 10 MB")
	}
	return nil
}

// SaveNotificationSettings updates only this device's desktop preferences.
// A slider change must not reconfigure the mesh, clear approval grants or
// rewrite unrelated settings from an older snapshot of the window.
func (a *App) SaveNotificationSettings(n NotificationSettings) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	path := a.Layout.Settings()
	old, err := os.ReadFile(path)
	doc := map[string]json.RawMessage{}
	fields := map[string]json.RawMessage{}
	if err == nil {
		if err := json.Unmarshal(old, &doc); err != nil {
			return err
		}
		if doc == nil {
			return errors.New("设置文件不是有效的配置对象")
		}
		if raw := doc["notifications"]; raw != nil {
			if err := json.Unmarshal(raw, &fields); err != nil {
				return err
			}
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	// Unmarshal into the existing map to keep keys from newer versions.
	patch, err := json.Marshal(n)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(patch, &fields); err != nil {
		return err
	}
	// The last mute lifted leaves no key in the patch: drop the old one.
	if len(n.MutedProjects) == 0 {
		delete(fields, "mutedProjects")
	}
	if len(n.MutedDevices) == 0 {
		delete(fields, "mutedDevices")
	}
	doc["notifications"], err = json.Marshal(fields)
	if err != nil {
		return err
	}
	// Keep the legacy top-level switch in step with the detailed setting.
	if n.Enabled != nil {
		doc["notificationsEnabled"], err = json.Marshal(*n.Enabled)
		if err != nil {
			return err
		}
	}
	if len(old) > 0 {
		if err := fsutil.WriteFile(path+".notifications.bak", old, 0600); err != nil {
			return fmt.Errorf("备份设置失败：%w", err)
		}
	}
	return fsutil.WriteJSON(path, doc, 0600)
}

// alertTransition keeps board and sidecar events in the same notification
// categories as session events. Session is local only (never sent to peers).
func (a *App) alertTransition(plugin, id, before, after string) {
	if al, ok := transitionAlert(plugin, id, before, after); ok {
		a.sendAlert(al)
	}
}

// transitionAlert is the alert of alertTransition; ok false: nothing to tell.
func transitionAlert(plugin, id, before, after string) (al mesh.TaskAlert, ok bool) {
	message := taskTransition(before, after)
	if message == "" {
		return al, false
	}
	kind := mesh.AlertStarted
	switch after {
	case board.Waiting, board.AwaitingStart:
		kind = mesh.AlertQuestion
	case board.Done:
		kind = mesh.AlertDone
	case board.Failed:
		kind = mesh.AlertFailed
	case board.Cancelled:
		kind = mesh.AlertStopped
	}
	return mesh.TaskAlert{Message: message, Kind: kind, Session: TaskSessionID(plugin, id)}, true
}
