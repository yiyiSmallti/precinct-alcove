package app

// InterfaceOptions are the user's choices for what the window shows and what asks first. Zero values are the defaults.
type InterfaceOptions struct {
	// HiddenNav are the sidebar's entries, its menu's too, put away, by key
	// (shell.navEntries). The palette and the shortcuts still open them.
	HiddenNav []string `json:"hiddenNav,omitempty"`
	// SidebarWidth is "narrow", "wide" or "" (standard).
	SidebarWidth string `json:"sidebarWidth,omitempty"`
	// SidebarFolded folds the sidebar to the bots' pictures.
	SidebarFolded bool `json:"sidebarFolded,omitempty"`
	// TasksOpen lists the tasks under the bots in the sidebar; they are folded
	// under one line until the user opens them.
	TasksOpen bool `json:"tasksOpen,omitempty"`
	// TaskDetail gives a task in the sidebar a second line.
	TaskDetail bool `json:"taskDetail,omitempty"`
	// SideOpen opens the right column when a task is first shown.
	SideOpen bool `json:"sideOpen,omitempty"`
	// TabsInOrder has Ctrl+Tab follow the tabs' order, not their last use.
	TabsInOrder bool `json:"tabsInOrder,omitempty"`
	// UsageLeft shows quotas as what is left, not what is used.
	UsageLeft bool `json:"usageLeft,omitempty"`
	// CloseQuits quits when the window is closed, instead of staying in the
	// tray or the menu bar.
	CloseQuits bool `json:"closeQuits,omitempty"`
	// HideMenuBarIcon takes the icon off the menu bar (macOS).
	HideMenuBarIcon bool `json:"hideMenuBarIcon,omitempty"`
	// AppIcon is a style of package appicon, "" the installed one.
	AppIcon string `json:"appIcon,omitempty"`
	// Confirm is what asks first.
	Confirm ConfirmOptions `json:"confirm,omitzero"`
}

// ConfirmOptions are the questions turned off (Skip) or on (Ask), each named
// for what differs from the default. What loses work for good (a forced push,
// uncommitted files, a copy with unmerged commits) has no switch: it always
// asks.
type ConfirmOptions struct {
	SkipEndSession       bool `json:"skipEndSession,omitempty"`
	SkipPinnedTab        bool `json:"skipPinnedTab,omitempty"`
	AskRemoveTask        bool `json:"askRemoveTask,omitempty"`
	SkipCleanCopy        bool `json:"skipCleanCopy,omitempty"`
	AskRemoveWorkspace   bool `json:"askRemoveWorkspace,omitempty"`
	SkipDeleteArtifact   bool `json:"skipDeleteArtifact,omitempty"`
	SkipDeleteAutomation bool `json:"skipDeleteAutomation,omitempty"`
}

// WindowPresence is how Alcove shows outside its window.
type WindowPresence struct {
	CloseQuits, HideMenuBarIcon bool
	AppIcon                     string
}

// Presence is the part of o the platform's window applies.
func (o InterfaceOptions) Presence() WindowPresence {
	return WindowPresence{o.CloseQuits, o.HideMenuBarIcon, o.AppIcon}
}
