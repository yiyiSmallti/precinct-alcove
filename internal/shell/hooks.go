package shell

import (
	"context"

	"github.com/egoist/mygo"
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
	// OpenPath opens a file with its default application; Reveal shows it
	// in the file manager; CopyText writes text to the clipboard. Nil hides what needs them.
	OpenPath func(path string) error
	Reveal   func(path string)
	CopyText func(text string)
	// OnBackground is called (on the UI thread) when Alcove starts or stops
	// having a plugin that runs in the background: the window then hides to
	// the tray / menu bar on close instead of quitting (SPEC 3.2 常驻).
	OnBackground func(on bool)
	// Lang picks displayReason texts ("zh", "en").
	Lang string
	// Version is Alcove's version, shown in settings.
	Version string
	// Updater checks for and installs new versions; nil hides updates.
	Updater update.Updater
	// GrowWindow widens the window by dx DIPs (narrows it when negative)
	// as far as the screen and the window's state allow, and returns by how
	// much it did; nil: the window keeps its size. Not on the UI thread
	// while mu is held: it waits for the UI thread.
	GrowWindow      func(dx int) int
	NewCloisterView func(*mygo.Session) (*mygo.WebView, error)
	// NewWebView makes a page for the browser; nil: no browser.
	NewWebView func() (*mygo.WebView, error)
	// Previews reports whether an installed plugin previews a workspace
	// file; OpenPreview asks such a plugin for its page's address, starting
	// its runtime if needed. Nil falls back to the app's own check.
	Previews    func(ws, path string) bool
	OpenPreview func(ctx context.Context, ws, path string) (string, error)
	// Notify shows a system notification for a new item in plugin's
	// conversation view; SetBadge shows the unread total on the app icon
	// ("" clears it); Active reports whether the window is in front. Nil:
	// none of these.
	Notify   func(plugin, title, subtitle, body string)
	SetBadge func(text string)
	Active   func() bool
}
