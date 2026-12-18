package shell

import (
	"context"

	"github.com/egoist/mygo"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fileops"
	"github.com/yiyiSmallti/precinct-alcove/internal/update"
)

// windowHooks are what the platform's window gives Shell, set by its
// caller before Load; a nil hook hides what needs it.
type windowHooks struct {
	// Post runs fn on the UI thread and redraws; nil runs fn under mu (tests).
	Post func(fn func())
	// PickFolder asks the user for a directory; "" means cancelled.
	PickFolder func() (string, error)
	// PickFile asks the user for a plugin package (.tgz); "" means cancelled.
	PickFile func() (string, error)
	// PickImages asks the user for images to attach (a terminal session's
	// message); none means cancelled.
	PickImages func() ([]string, error)
	// PickFiles asks the user for files to attach to a message; none means
	// cancelled.
	PickFiles func() ([]string, error)
	// SaveFile asks where to save a file named name; "" means cancelled.
	SaveFile func(name string) (string, error)
	// SaveImage asks where to save a PNG named name; "" means cancelled.
	SaveImage func(name string) (string, error)
	// SaveBotFile asks where to save an exported bot (.alcovebot); "" means cancelled.
	SaveBotFile func(name string) (string, error)
	// PickBotFile asks the user for an exported bot package (.alcovebot); "" means cancelled.
	PickBotFile func() (string, error)
	// PickThemeFile asks the user for an appearance theme file; "" means cancelled.
	PickThemeFile func() (string, error)
	// SaveThemeFile asks where to save an exported appearance theme; "" means cancelled.
	SaveThemeFile func(name string) (string, error)
	// SetWindowMaterial turns the platform's window material on or off.
	SetWindowMaterial func(on bool)
	// OpenPath opens a file with its default application; Reveal shows it
	// in the file manager; CopyText writes text to the clipboard. Nil hides what needs them.
	OpenPath func(path string) error
	// Raise brings the window up (alcove open).
	Raise    func()
	Reveal   func(path string)
	CopyText func(text string)
	// Trash moves a file or folder to the system's trash; nil: nothing can
	// be deleted. WatchDir calls changed with the folders below dir that
	// something changed in, until ctx is done. Both block, and neither is
	// called on the UI thread or under mu.
	Trash    func(path string) error
	WatchDir func(ctx context.Context, dir string, changed func(dirs []string)) error
	// LaunchEditor opens a file in one of the user's editors; nil starts it
	// (fileops.Launch). Called off the UI thread.
	LaunchEditor func(fileops.ExternalEditor, fileops.LaunchTarget) error
	// OnBackground is called (on the UI thread) when Alcove starts or stops
	// having a plugin that runs in the background: the window then hides to
	// the tray / menu bar on close instead of quitting (SPEC 3.2 常驻).
	OnBackground func(on bool)
	// ApplyPresence sets how Alcove shows outside its window: what closing
	// does, the menu bar icon, the app icon. Called on the UI thread once the
	// settings are read and when they change.
	ApplyPresence func(app.WindowPresence)
	// Lang picks displayReason texts ("zh", "en").
	Lang string
	// Version is Alcove's version, shown in settings.
	Version string
	// Updater checks for and installs new versions; nil hides updates.
	Updater    update.Updater
	MainWindow *mygo.Window // destination when docking a native browser page
	// NewWebView makes a page for the browser; nil: no browser.
	NewWebView func() (*mygo.WebView, error)
	NewOpenUI  func() (*mygo.WebView, error)
	// Previews reports whether an installed plugin previews a workspace
	// file; OpenPreview asks such a plugin for its page's address, starting
	// its runtime if needed. Nil falls back to the app's own check.
	Previews    func(ws, path string) bool
	OpenPreview func(ctx context.Context, ws, path string) (string, error)
	// Notify shows a system notification for a new item in plugin's
	// conversation view; SetBadge shows the unread total on the app icon
	// ("" clears it); Active reports whether the window is in front. Nil:
	// none of these. Active is read with s.mu held, from any goroutine: it
	// must answer at once, never wait for the UI thread.
	Notify        func(plugin, title, subtitle, body string)
	DesktopNotify func(req DesktopNotification) error
	PickAudio     func() (string, error)
	SetBadge      func(text string)
	Active        func() bool
}
