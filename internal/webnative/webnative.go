// Package webnative reaches the platform's own web view under a
// mygo.WebView, for what MyGo has no call for: input the page takes for a
// person's, downloads that pause, the page's alert() and its requests with
// their headers. macOS goes through WebKit's Objective-C API, Windows through
// WebView2's COM interfaces and its DevTools protocol.
//
// Everything here degrades: a platform, a system version or a page that
// cannot do a thing says ErrUnsupported, and the caller does without.
package webnative

import (
	"context"
	"errors"
	"reflect"
	"runtime"

	"github.com/egoist/mygo"
)

// ErrUnsupported is what a web view that cannot do something answers.
var ErrUnsupported = errors.New("this web view has no native access")

// ErrCanceled is how a download the user canceled ends.
var ErrCanceled = errors.New("canceled")

// handle is the native web view of v: a WKWebView, or an ICoreWebView2. It is
// 0 for a page that is gone. Call it on the main thread.
//
// MyGo hands the native view only to the window showing it, through types of
// its internal packages. All of them are exported, so reflection makes the
// same call; whatever a later MyGo changes there turns into 0, not a crash.
func handle(v *mygo.WebView) (h uintptr) {
	if v == nil || v.IsDestroyed() {
		return 0
	}
	defer func() {
		if recover() != nil {
			h = 0
		}
	}()
	get := reflect.ValueOf(v).MethodByName("SurfaceWebView")
	conn := reflect.New(get.Type().In(0).Elem())
	conn.Elem().FieldByName("Window").Set(reflect.ValueOf(v.Window()))
	web := get.Call([]reflect.Value{conn})[0]
	if web.IsNil() {
		return 0
	}
	return uintptr(web.Elem().MethodByName("WebViewHandle").Call(nil)[0].Uint())
}

// A Mouse is one event of the mouse, at a point of the page's viewport in CSS
// pixels times the page's zoom.
type Mouse struct {
	Type   MouseType
	X, Y   float64
	Button string // left, right, middle; "" for a move with none held
	Clicks int    // 1 for a click, 2 for the second of a double click
	DX, DY float64
}

type MouseType int

const (
	MouseMove MouseType = iota
	MouseDown
	MouseUp
	MouseWheel
)

// A Key is one key pressed and let go.
type Key struct {
	Name                    string // as KeyboardEvent.key: a, Enter, ArrowDown
	Shift, Ctrl, Alt, Super bool
}

// Mouse plays events to the page as the system would: the page's own events
// are trusted, and the pointer on screen stays where it is. It returns once
// they are sent; wait for the page before relying on what they did.
func SendMouse(ctx context.Context, v *mygo.WebView, events ...Mouse) error {
	return sendMouse(ctx, v, events)
}

// SendKey presses a key in the page, whatever has the window's keyboard.
func SendKey(ctx context.Context, v *mygo.WebView, k Key) error { return sendKey(ctx, v, k) }

// InsertText puts text where the page's cursor is, as an input method does.
func InsertText(ctx context.Context, v *mygo.WebView, text string) error {
	return insertText(ctx, v, text)
}

// CanSendKey reports whether k is a key there is on a keyboard.
func CanSendKey(k Key) bool { _, ok := keyOf(k.Name); return ok }

// A Dialog is an alert(), confirm() or prompt() the page waits on.
type Dialog struct {
	Kind    string // alert, confirm, prompt, beforeunload
	Message string
	Default string // what a prompt starts with
	// Answer ends it, once; later calls do nothing. Any goroutine may call it.
	Answer func(accept bool, text string)
}

// DialogsShow says that the web view shows its dialogs by itself even when
// OnDialog's function takes them: they can be answered from both sides.
const DialogsShow = runtime.GOOS == "windows"

// OnDialog has fn hear of the page's dialogs, on the main thread. With true
// it answers the dialog itself, now or later; with false the dialog shows as
// it always does. Where DialogsShow, closed hears that one ended.
func OnDialog(v *mygo.WebView, fn func(*Dialog) bool, closed func()) error {
	return onDialog(v, fn, closed)
}

// EndInput says that nothing more is sent for now: the page is the user's.
func EndInput(v *mygo.WebView) { endInput(v) }

// A Transfer is a download that can be paused. Its methods wait for the main
// thread.
type Transfer interface {
	Pause() error
	Resume() error
	Cancel() error
	// Progress is what came so far, and the size, 0 when it is not known.
	Progress() (done, total int64)
}

// WatchDownloads has Starting tell the downloads of v, whose paused ones end
// with ended when MyGo does not hear how they went on.
func WatchDownloads(v *mygo.WebView, ended func(path string, err error)) error {
	return watchDownloads(v, ended)
}

// Starting is the download that mygo's OnWillDownload is told of right now,
// nil when there is none to control. path is where it goes.
func Starting(v *mygo.WebView, path string) Transfer { return starting(v, path) }

// OnlyPaused reports that a download MyGo says has ended was only paused, or
// ended as Transfer.Cancel said already.
func OnlyPaused(v *mygo.WebView, path string, err error) bool { return onlyPaused(v, path, err) }

// Forget drops what is kept for a web view about to be destroyed.
func Forget(v *mygo.WebView) { forget(v) }
