package shell

import (
	"sync"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo/ui"
)

// watchModifierTaps reports the app's key and mouse presses as AppKit hands
// them out, changing none. Main thread only.
func watchModifierTaps(fn func(tapEvent)) (stop func()) {
	class := objc.GetClass("NSEvent")
	if class == 0 {
		return nil
	}
	const leftDown, rightDown, keyDown, flagsChanged, otherDown = 1 << 1, 1 << 3, 1 << 10, 1 << 12, 1 << 25
	kind, flags, code := objc.RegisterName("type"), objc.RegisterName("modifierFlags"), objc.RegisterName("keyCode")
	block := objc.NewBlock(func(_ objc.Block, ev objc.ID) objc.ID {
		if 1<<uint(ev.Send(kind)) == flagsChanged {
			fn(modifierTap(uint16(ev.Send(code)), uint(ev.Send(flags))))
		} else {
			fn(tapEvent{})
		}
		return ev
	})
	monitor := objc.ID(class).Send(objc.RegisterName("addLocalMonitorForEventsMatchingMask:handler:"),
		uint64(leftDown|rightDown|keyDown|flagsChanged|otherDown), block)
	if monitor == 0 {
		block.Release()
		return nil
	}
	monitor.Send(objc.RegisterName("retain"))
	return func() {
		objc.ID(class).Send(objc.RegisterName("removeMonitor:"), monitor)
		monitor.Send(objc.RegisterName("release"))
		block.Release()
	}
}

// modifierTap reads a flagsChanged event: the key it is about, and the
// modifiers (NSEventModifierFlags) held after it.
func modifierTap(code uint16, flags uint) tapEvent {
	var mod ui.Modifiers
	switch code {
	case 54, 55:
		mod = ui.Super
	case 56, 60:
		mod = ui.Shift
	case 58, 61:
		mod = ui.Alt
	case 59, 62:
		mod = ui.Ctrl
	default: // caps lock, fn
		return tapEvent{}
	}
	held := heldModifiers(flags, 1<<17, 1<<18, 1<<19, 1<<20)
	return tapEvent{mod: mod, down: held&mod != 0, alone: held&^mod == 0}
}

func heldModifiers(flags, shift, ctrl, alt, cmd uint) ui.Modifiers {
	var mods ui.Modifiers
	for _, m := range []struct {
		bit uint
		mod ui.Modifiers
	}{{shift, ui.Shift}, {ctrl, ui.Ctrl}, {alt, ui.Alt}, {cmd, ui.Super}} {
		if flags&m.bit != 0 {
			mods |= m.mod
		}
	}
	return mods
}

// copySymbolicHotKeys is Carbon's CopySymbolicHotKeys: the shortcuts of
// System Settings › Keyboard, the defaults nobody changed among them.
var copySymbolicHotKeys = sync.OnceValue(func() func(*objc.ID) int32 {
	lib, err := purego.Dlopen("/System/Library/Frameworks/Carbon.framework/Carbon", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
	if err != nil {
		return nil
	}
	sym, err := purego.Dlsym(lib, "CopySymbolicHotKeys")
	if err != nil {
		return nil
	}
	var fn func(*objc.ID) int32
	purego.RegisterFunc(&fn, sym)
	return fn
})

func systemTakenKeys([]chord) []chord {
	read, text := copySymbolicHotKeys(), objc.GetClass("NSString")
	if read == nil || text == 0 {
		return nil
	}
	name := func(s string) objc.ID {
		return objc.ID(text).Send(objc.RegisterName("alloc")).Send(objc.RegisterName("initWithUTF8String:"), s)
	}
	enabled, code, modifiers := name("kHISymbolicHotKeyEnabled"), name("kHISymbolicHotKeyCode"), name("kHISymbolicHotKeyModifiers")
	release := objc.RegisterName("release")
	defer enabled.Send(release)
	defer code.Send(release)
	defer modifiers.Send(release)
	var list objc.ID
	if read(&list) != 0 || list == 0 {
		return nil
	}
	defer list.Send(release)
	var out []chord
	for i := range uint(list.Send(objc.RegisterName("count"))) {
		row := list.Send(objc.RegisterName("objectAtIndex:"), i)
		number := func(key objc.ID) uint {
			v := row.Send(objc.RegisterName("objectForKey:"), key)
			if v == 0 {
				return 0
			}
			return uint(v.Send(objc.RegisterName("unsignedIntegerValue")))
		}
		if number(enabled) == 0 {
			continue
		}
		if k, ok := symbolicChord(number(code), number(modifiers)); ok {
			out = append(out, k)
		}
	}
	return out
}

// symbolicChord reads a virtual key code and Carbon modifiers. Letters and
// punctuation are read by their place on a US keyboard.
func symbolicChord(code, flags uint) (chord, bool) {
	key, ok := carbonKeys[code]
	if !ok {
		return chord{}, false
	}
	// Arrows and function keys always carry fn; with others it is 🌐 held,
	// which no shortcut here can be.
	const fn = 1 << 17
	if flags&fn != 0 && (key < ui.KeyF1 || key > ui.KeyF12) && !(chord{key: key}).takenByInput() {
		return chord{}, false
	}
	return chord{heldModifiers(flags, 1<<9, 1<<12, 1<<11, 1<<8), key}, true
}

var carbonKeys = func() map[uint]ui.Key {
	out := map[uint]ui.Key{
		0x24: ui.KeyEnter, 0x30: ui.KeyTab, 0x31: ui.KeySpace, 0x33: ui.KeyBackspace, 0x75: ui.KeyDelete,
		0x73: ui.KeyHome, 0x77: ui.KeyEnd, 0x74: ui.KeyPageUp, 0x79: ui.KeyPageDown,
		0x7B: ui.KeyLeft, 0x7C: ui.KeyRight, 0x7D: ui.KeyDown, 0x7E: ui.KeyUp,
		0x18: ui.KeyEqual, 0x1B: ui.KeyMinus, 0x1E: ui.KeyBracketRight, 0x21: ui.KeyBracketLeft,
		0x27: ui.KeyQuote, 0x29: ui.KeySemicolon, 0x2A: ui.KeyBackslash, 0x2B: ui.KeyComma,
		0x2C: ui.KeySlash, 0x2F: ui.KeyPeriod, 0x32: ui.KeyBackquote,
	}
	for i, code := range []uint{0x00, 0x0B, 0x08, 0x02, 0x0E, 0x03, 0x05, 0x04, 0x22, 0x26, 0x28, 0x25, 0x2E, 0x2D, 0x1F, 0x23, 0x0C, 0x0F, 0x01, 0x11, 0x20, 0x09, 0x0D, 0x07, 0x10, 0x06} {
		out[code] = ui.KeyA + ui.Key(i)
	}
	for i, code := range []uint{0x1D, 0x12, 0x13, 0x14, 0x15, 0x17, 0x16, 0x1A, 0x1C, 0x19} {
		out[code] = ui.Key0 + ui.Key(i)
	}
	for i, code := range []uint{0x7A, 0x78, 0x63, 0x76, 0x60, 0x61, 0x62, 0x64, 0x65, 0x6D, 0x67, 0x6F} {
		out[code] = ui.KeyF1 + ui.Key(i)
	}
	return out
}()
