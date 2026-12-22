package webnative

import (
	"context"
	"sync"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo"
)

// The page gets its input from the NSEvents its WKWebView is sent. They are
// made here and handed to the view itself, not to the application or the
// window: nothing becomes key or active, and the system's pointer does not
// move. WebKit passes them to the page as it passes the user's.

const (
	evLeftDown, evLeftUp       = 1, 2
	evRightDown, evRightUp     = 3, 4
	evMoved                    = 5
	evLeftDrag, evRightDrag    = 6, 7
	evKeyDown, evKeyUp         = 10, 11
	evOtherDown, evOtherUp     = 25, 26
	evOtherDrag                = 27
	modShift, modCtrl          = 1 << 17, 1 << 18
	modAlt, modCmd, modNumeric = 1 << 19, 1 << 20, 1 << 21
	modFunction                = 1 << 23
)

// held is the button each page has down, for the moves of a drag.
var held = map[uintptr]string{}

// onView runs fn on the main thread with the native view of v, if it is in a
// window.
func onView(ctx context.Context, v *mygo.WebView, fn func(web objc.ID) error) error {
	err := ErrUnsupported
	mygo.RunOnMain(func() {
		if ctx.Err() != nil {
			err = ctx.Err()
			return
		}
		h := handle(v)
		if h == 0 || !loadRuntime() || send(objc.ID(h), "window") == 0 {
			return
		}
		pool(func() { err = fn(objc.ID(h)) })
	})
	return err
}

func uptime() float64 {
	return objc.Send[float64](send(class("NSProcessInfo"), "processInfo"), sel("systemUptime"))
}

func sendMouse(ctx context.Context, v *mygo.WebView, events []Mouse) error {
	for i, e := range events {
		if i > 0 {
			// The page works between the events, as it does under a hand.
			select {
			case <-ctx.Done():
				if e.Type != MouseUp {
					return ctx.Err()
				}
			case <-time.After(8 * time.Millisecond):
			}
		}
		run := ctx
		if e.Type == MouseUp {
			run = context.WithoutCancel(ctx) // a button never stays down
		}
		if err := onView(run, v, func(web objc.ID) error { return mouseEvent(web, e) }); err != nil {
			return err
		}
	}
	return nil
}

func mouseEvent(web objc.ID, e Mouse) error {
	win := send(web, "window")
	p := nsPoint{e.X, e.Y}
	bounds := objc.Send[nsRect](web, sel("bounds"))
	if p.X < 0 || p.Y < 0 || p.X >= bounds.Size.Width || p.Y >= bounds.Size.Height {
		return ErrUnsupported
	}
	at := objc.Send[nsPoint](web, sel("convertPoint:toView:"), p, objc.ID(0))
	if e.Type == MouseWheel {
		return wheelEvent(web, at, e)
	}
	var typ uint
	var method string
	button := e.Button
	switch e.Type {
	case MouseDown, MouseUp:
		if button == "" {
			button = "left"
		}
		down := e.Type == MouseDown
		pick := func(d, u uint, name string) {
			typ, method = u, name+"Up:"
			if down {
				typ, method = d, name+"Down:"
			}
		}
		switch button {
		case "left":
			pick(evLeftDown, evLeftUp, "mouse")
		case "right":
			pick(evRightDown, evRightUp, "rightMouse")
		default:
			pick(evOtherDown, evOtherUp, "otherMouse")
		}
		if down {
			held[uintptr(web)] = button
		} else {
			delete(held, uintptr(web))
		}
	default:
		switch held[uintptr(web)] {
		case "left":
			typ, method = evLeftDrag, "mouseDragged:"
		case "right":
			typ, method = evRightDrag, "rightMouseDragged:"
		case "":
			typ, method = evMoved, "mouseMoved:"
		default:
			typ, method = evOtherDrag, "otherMouseDragged:"
		}
	}
	pressure := float32(0)
	if e.Type == MouseDown {
		pressure = 1
	}
	ev := objc.Send[objc.ID](class("NSEvent"), sel("mouseEventWithType:location:modifierFlags:timestamp:windowNumber:context:eventNumber:clickCount:pressure:"),
		typ, at, uint(0), uptime(), objc.Send[int](win, sel("windowNumber")), objc.ID(0), 0, max(e.Clicks, 0), pressure)
	if ev == 0 {
		return ErrUnsupported
	}
	if button != "left" && button != "right" && (typ == evOtherDown || typ == evOtherUp || typ == evOtherDrag) {
		if ev = numbered(ev); ev == 0 {
			return ErrUnsupported
		}
	}
	keepKeyboard(web, func() { send(web, method, ev) })
	return nil
}

var (
	cgOnce            sync.Once
	cgSetInteger      func(ev uintptr, field uint32, v int64)
	cgSetLocation     func(ev uintptr, p nsPoint)
	cgNewScroll       func(src uintptr, units, wheels uint32, dy, dx, dz int32) uintptr
	cfRelease         func(uintptr)
	cgOK              bool
	cgMouseButtonEdit = uint32(3) // kCGMouseEventButtonNumber
)

func loadCG() bool {
	cgOnce.Do(func() {
		lib, err := purego.Dlopen("/System/Library/Frameworks/ApplicationServices.framework/ApplicationServices", purego.RTLD_GLOBAL|purego.RTLD_NOW)
		if err != nil {
			return
		}
		purego.RegisterLibFunc(&cgSetInteger, lib, "CGEventSetIntegerValueField")
		purego.RegisterLibFunc(&cgSetLocation, lib, "CGEventSetLocation")
		purego.RegisterLibFunc(&cgNewScroll, lib, "CGEventCreateScrollWheelEvent2")
		purego.RegisterLibFunc(&cfRelease, lib, "CFRelease")
		cgOK = true
	})
	return cgOK
}

// numbered makes an event of another button the middle one's, which NSEvent
// has no argument for.
func numbered(ev objc.ID) objc.ID {
	if !loadCG() {
		return 0
	}
	cg := objc.Send[uintptr](ev, sel("CGEvent"))
	if cg == 0 {
		return 0
	}
	cgSetInteger(cg, cgMouseButtonEdit, 2)
	return send(class("NSEvent"), "eventWithCGEvent:", cg)
}

func wheelEvent(web objc.ID, at nsPoint, e Mouse) error {
	if !loadCG() {
		return ErrUnsupported
	}
	// Lines down are negative to the system and positive to a page.
	cg := cgNewScroll(0, 0, 2, int32(-e.DY), int32(-e.DX), 0)
	if cg == 0 {
		return ErrUnsupported
	}
	defer cfRelease(cg)
	// The event is of no window, so its place is taken as one on the screen,
	// measured from the bottom of the first: give it the window's.
	screens := send(class("NSScreen"), "screens")
	if objc.Send[uint](screens, sel("count")) == 0 {
		return ErrUnsupported
	}
	height := objc.Send[nsRect](send(screens, "objectAtIndex:", uint(0)), sel("frame")).Size.Height
	cgSetLocation(cg, nsPoint{at.X, height - at.Y})
	ev := send(class("NSEvent"), "eventWithCGEvent:", cg)
	if ev == 0 {
		return ErrUnsupported
	}
	send(web, "scrollWheel:", ev)
	return nil
}

// keepKeyboard leaves the window's keyboard where it is: the page asks for it
// when it is clicked, also a while after fn returned.
func keepKeyboard(web objc.ID, fn func()) {
	const suppress = "_setShouldSuppressFirstResponderChanges:"
	if !responds(web, suppress) {
		win := send(web, "window")
		first := send(win, "firstResponder")
		fn()
		if now := send(win, "firstResponder"); first != 0 && now != first {
			send(win, "makeFirstResponder:", first)
		}
		return
	}
	send(web, suppress, true)
	quiet[web]++
	fn()
	send(web, "retain")
	time.AfterFunc(time.Second, func() {
		mygo.RunOnMain(func() {
			if quiet[web]--; quiet[web] <= 0 {
				delete(quiet, web)
				send(web, suppress, false)
			}
			send(web, "release")
		})
	})
}

// quiet counts the input each page still has the keyboard kept from.
var quiet = map[objc.ID]int{}

// typing is on while a key made here goes into WebKit.
var (
	typing  bool
	keyOnce sync.Once
	// objc.Send passes the last two arguments, which go on the stack, in
	// slots of their own; Apple's ABI packs them.
	newKeyEvent func(cls objc.ID, sel objc.SEL, typ uint, loc nsPoint, flags uint, ts float64, wn int, ctx, chars, plain objc.ID, repeat bool, code uint16) objc.ID
	inputIMP    uintptr
	resendIMP   uintptr
	ours        = map[objc.ID]time.Time{} // the key events made here, kept until WebKit is done with them
)

// prepareKeys keeps two things from happening to keys made here. An input
// method the user has on would take the letters and compose with them. And a
// key the page has no use for comes back to the application, which would give
// it to whatever has the keyboard: the user's own text field.
func prepareKeys() {
	keyOnce.Do(func() {
		lib, err := purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_GLOBAL|purego.RTLD_NOW)
		if err != nil {
			return
		}
		purego.RegisterLibFunc(&newKeyEvent, lib, "objc_msgSend")
		inputIMP = patch(objc.GetClass("NSTextInputContext"), "handleEventByInputMethod:completionHandler:",
			func(self objc.ID, cmd objc.SEL, ev objc.ID, done uintptr) {
				if typing {
					callBlock(done, 0)
					return
				}
				purego.SyscallN(inputIMP, uintptr(self), uintptr(cmd), uintptr(ev), done)
			})
		app := send(class("NSApplication"), "sharedApplication")
		resendIMP = patch(app.Class(), "sendEvent:", func(self objc.ID, cmd objc.SEL, ev objc.ID) {
			if _, mine := ours[ev]; mine {
				return
			}
			purego.SyscallN(resendIMP, uintptr(self), uintptr(cmd), uintptr(ev))
		})
	})
}

func sendKey(ctx context.Context, v *mygo.WebView, k Key) error {
	code, ok := keyOf(k.Name)
	if !ok {
		return ErrUnsupported
	}
	var win, first objc.ID
	if k.Name == "Tab" {
		// Past its last field a page hands the keyboard on to the window.
		defer func() {
			time.Sleep(60 * time.Millisecond)
			_ = onView(context.WithoutCancel(ctx), v, func(web objc.ID) error {
				if win == send(web, "window") && first != 0 && send(win, "firstResponder") != first {
					send(win, "makeFirstResponder:", first)
				}
				return nil
			})
		}()
	}
	return onView(ctx, v, func(web objc.ID) error {
		prepareKeys()
		if inputIMP == 0 || resendIMP == 0 {
			return ErrUnsupported
		}
		for ev, at := range ours {
			if time.Since(at) > time.Minute {
				delete(ours, ev)
				send(ev, "release")
			}
		}
		flags := uint(0)
		for _, m := range []struct {
			on  bool
			bit uint
		}{{k.Shift || code.shift, modShift}, {k.Ctrl, modCtrl}, {k.Alt, modAlt}, {k.Super, modCmd}} {
			if m.on {
				flags |= m.bit
			}
		}
		chars := code.text
		if c, ok := functionKeys[k.Name]; ok {
			chars = string(c)
			flags |= modFunction
			if len(k.Name) > 5 && k.Name[:5] == "Arrow" {
				flags |= modNumeric
			}
		}
		if c, ok := controlKeys[k.Name]; ok {
			chars = c
		}
		plain := chars
		if k.Ctrl && len(chars) == 1 && chars[0] >= 'a' && chars[0] <= 'z' {
			chars = string(rune(chars[0] - 'a' + 1))
		}
		win = send(web, "window")
		first = send(win, "firstResponder")
		for _, typ := range []uint{evKeyDown, evKeyUp} {
			ev := newKeyEvent(class("NSEvent"), sel("keyEventWithType:location:modifierFlags:timestamp:windowNumber:context:characters:charactersIgnoringModifiers:isARepeat:keyCode:"),
				typ, nsPoint{}, flags, uptime(), objc.Send[int](win, sel("windowNumber")), objc.ID(0), nsString(chars), nsString(plain), false, code.mac)
			if ev == 0 {
				return ErrUnsupported
			}
			ours[send(ev, "retain")] = time.Now()
			method := "keyDown:"
			if typ == evKeyUp {
				method = "keyUp:"
			}
			typing = true
			keepKeyboard(web, func() { send(web, method, ev) })
			typing = false
		}
		return nil
	})
}

// functionKeys are the characters AppKit gives keys that type none.
var functionKeys = map[string]rune{
	"ArrowUp": 0xF700, "ArrowDown": 0xF701, "ArrowLeft": 0xF702, "ArrowRight": 0xF703,
	"Delete": 0xF728, "Home": 0xF729, "End": 0xF72B, "PageUp": 0xF72C, "PageDown": 0xF72D,
	"F1": 0xF704, "F2": 0xF705, "F3": 0xF706, "F4": 0xF707, "F5": 0xF708, "F6": 0xF709,
	"F7": 0xF70A, "F8": 0xF70B, "F9": 0xF70C, "F10": 0xF70D, "F11": 0xF70E, "F12": 0xF70F,
}

var controlKeys = map[string]string{"Backspace": "\x7f", "Escape": "\x1b"}

func insertText(ctx context.Context, v *mygo.WebView, text string) error {
	return onView(ctx, v, func(web objc.ID) error {
		if !responds(web, "insertText:replacementRange:") {
			return ErrUnsupported
		}
		type nsRange struct{ Location, Length uint }
		const notFound = 1<<63 - 1
		objc.Send[struct{}](web, sel("insertText:replacementRange:"), nsString(text), nsRange{notFound, 0})
		return nil
	})
}

func endInput(*mygo.WebView) {}
