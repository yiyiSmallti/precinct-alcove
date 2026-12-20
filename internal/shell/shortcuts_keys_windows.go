package shell

import (
	"errors"
	"runtime"
	"sync"
	"syscall"

	"github.com/egoist/mygo/ui"
	"golang.org/x/sys/windows"
)

var (
	user32             = windows.NewLazySystemDLL("user32.dll")
	setWindowsHook     = user32.NewProc("SetWindowsHookExW")
	unhookWindowsHook  = user32.NewProc("UnhookWindowsHookEx")
	callNextHook       = user32.NewProc("CallNextHookEx")
	getKeyState        = user32.NewProc("GetKeyState")
	registerHotKey     = user32.NewProc("RegisterHotKey")
	unregisterHotKey   = user32.NewProc("UnregisterHotKey")
	tapSink            func(tapEvent) // UI thread only
	keyboardTapHandler = sync.OnceValue(func() uintptr {
		return syscall.NewCallback(func(code, key, info uintptr) uintptr {
			if code == 0 && tapSink != nil { // HC_ACTION
				tapSink(keyboardTap(key, info, func(vk uintptr) bool {
					state, _, _ := getKeyState.Call(vk)
					return state&0x8000 != 0
				}))
			}
			next, _, _ := callNextHook.Call(0, code, key, info)
			return next
		})
	})
	mouseTapHandler = sync.OnceValue(func() uintptr {
		return syscall.NewCallback(func(code, message, info uintptr) uintptr {
			const move = 0x200
			if code == 0 && message > move && tapSink != nil {
				tapSink(tapEvent{})
			}
			next, _, _ := callNextHook.Call(0, code, message, info)
			return next
		})
	})
)

// watchModifierTaps reports the key and mouse messages the UI thread takes,
// changing none. UI thread only.
func watchModifierTaps(fn func(tapEvent)) (stop func()) {
	const keyboard, mouse = 2, 7 // WH_KEYBOARD, WH_MOUSE
	thread := uintptr(windows.GetCurrentThreadId())
	keys, _, _ := setWindowsHook.Call(keyboard, keyboardTapHandler(), 0, thread)
	if keys == 0 {
		return nil
	}
	clicks, _, _ := setWindowsHook.Call(mouse, mouseTapHandler(), 0, thread)
	tapSink = fn
	return func() {
		tapSink = nil
		unhookWindowsHook.Call(keys)
		if clicks != 0 {
			unhookWindowsHook.Call(clicks)
		}
	}
}

var modifierVKs = map[uintptr]ui.Modifiers{0x10: ui.Shift, 0x11: ui.Ctrl, 0x12: ui.Alt, 0x5B: ui.Super, 0x5C: ui.Super}

// keyboardTap reads a WH_KEYBOARD call: the virtual key and the flags of
// WM_KEYDOWN's lParam.
func keyboardTap(key, info uintptr, held func(vk uintptr) bool) tapEvent {
	mod := modifierVKs[key]
	if mod == 0 {
		return tapEvent{}
	}
	ev := tapEvent{mod: mod, down: info&(1<<31) == 0, alone: true}
	ev.repeat = ev.down && info&(1<<30) != 0
	for vk, other := range modifierVKs {
		if other != mod && held(vk) {
			ev.alone = false
		}
	}
	return ev
}

// systemTakenKeys claims each shortcut as a system-wide one for an instant:
// Windows refuses those that are someone's already.
func systemTakenKeys(used []chord) []chord {
	runtime.LockOSThread() // a hot key belongs to the thread that claims it
	defer runtime.UnlockOSThread()
	var out []chord
	for _, k := range used {
		mods, vk, ok := hotKey(k)
		if !ok {
			continue
		}
		const id = 0x0A1C
		if done, _, err := registerHotKey.Call(0, id, mods, vk); done != 0 {
			unregisterHotKey.Call(0, id)
		} else if errors.Is(err, windows.ERROR_HOTKEY_ALREADY_REGISTERED) {
			out = append(out, k)
		}
	}
	return out
}

func hotKey(k chord) (mods, vk uintptr, ok bool) {
	for _, m := range []struct {
		mod ui.Modifiers
		bit uintptr
	}{{ui.Alt, 1}, {ui.Ctrl, 2}, {ui.Shift, 4}} {
		if k.mods&m.mod != 0 {
			mods |= m.bit
		}
	}
	const noRepeat = 0x4000
	mods |= noRepeat
	switch {
	case k.key >= ui.KeyA && k.key <= ui.KeyZ:
		return mods, 'A' + uintptr(k.key-ui.KeyA), true
	case k.key >= ui.Key0 && k.key <= ui.Key9:
		return mods, '0' + uintptr(k.key-ui.Key0), true
	case k.key >= ui.KeyF1 && k.key < ui.KeyF12: // F12 is the debugger's
		return mods, 0x70 + uintptr(k.key-ui.KeyF1), true
	}
	vk, ok = map[ui.Key]uintptr{
		ui.KeyEnter: 0x0D, ui.KeySpace: 0x20, ui.KeyTab: 0x09,
		ui.KeySemicolon: 0xBA, ui.KeyEqual: 0xBB, ui.KeyComma: 0xBC, ui.KeyMinus: 0xBD, ui.KeyPeriod: 0xBE, ui.KeySlash: 0xBF,
		ui.KeyBackquote: 0xC0, ui.KeyBracketLeft: 0xDB, ui.KeyBackslash: 0xDC, ui.KeyBracketRight: 0xDD, ui.KeyQuote: 0xDE,
	}[k.key]
	return mods, vk, ok
}
