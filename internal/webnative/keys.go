package webnative

import "strings"

// A keyCode is a key of the US layout: its macOS virtual key code, its
// Windows one, which pages read as keyCode, its KeyboardEvent.code, and the
// text it types.
type keyCode struct {
	mac   uint16
	win   int
	code  string
	text  string
	shift bool // the text needs Shift
}

var namedKeys = map[string]keyCode{
	"Enter": {36, 13, "Enter", "\r", false}, "Tab": {48, 9, "Tab", "\t", false}, " ": {49, 32, "Space", " ", false},
	"Backspace": {51, 8, "Backspace", "", false}, "Escape": {53, 27, "Escape", "", false}, "Delete": {117, 46, "Delete", "", false},
	"Home": {115, 36, "Home", "", false}, "End": {119, 35, "End", "", false},
	"PageUp": {116, 33, "PageUp", "", false}, "PageDown": {121, 34, "PageDown", "", false},
	"ArrowLeft": {123, 37, "ArrowLeft", "", false}, "ArrowRight": {124, 39, "ArrowRight", "", false},
	"ArrowDown": {125, 40, "ArrowDown", "", false}, "ArrowUp": {126, 38, "ArrowUp", "", false},
	"F1": {122, 112, "F1", "", false}, "F2": {120, 113, "F2", "", false}, "F3": {99, 114, "F3", "", false},
	"F4": {118, 115, "F4", "", false}, "F5": {96, 116, "F5", "", false}, "F6": {97, 117, "F6", "", false},
	"F7": {98, 118, "F7", "", false}, "F8": {100, 119, "F8", "", false}, "F9": {101, 120, "F9", "", false},
	"F10": {109, 121, "F10", "", false}, "F11": {103, 122, "F11", "", false}, "F12": {111, 123, "F12", "", false},
}

// macLetters and macDigits are the virtual key codes of a to z and 0 to 9.
var (
	macLetters = [26]uint16{0, 11, 8, 2, 14, 3, 5, 4, 34, 38, 40, 37, 46, 45, 31, 35, 12, 15, 1, 17, 32, 9, 13, 7, 16, 6}
	macDigits  = [10]uint16{29, 18, 19, 20, 21, 23, 22, 26, 28, 25}
)

// marks are the keys of punctuation: without Shift and with it.
var marks = []struct {
	plain, shifted string
	mac            uint16
	win            int
	code           string
}{
	{"-", "_", 27, 189, "Minus"}, {"=", "+", 24, 187, "Equal"}, {"[", "{", 33, 219, "BracketLeft"}, {"]", "}", 30, 221, "BracketRight"},
	{"\\", "|", 42, 220, "Backslash"}, {";", ":", 41, 186, "Semicolon"}, {"'", "\"", 39, 222, "Quote"}, {",", "<", 43, 188, "Comma"},
	{".", ">", 47, 190, "Period"}, {"/", "?", 44, 191, "Slash"}, {"`", "~", 50, 192, "Backquote"},
}

const shiftedDigits = ")!@#$%^&*("

// keyOf is the key that KeyboardEvent.key names.
func keyOf(name string) (keyCode, bool) {
	if k, ok := namedKeys[name]; ok {
		return k, true
	}
	if len(name) != 1 {
		return keyCode{}, false
	}
	ch := name[0]
	switch {
	case ch >= 'a' && ch <= 'z':
		return keyCode{macLetters[ch-'a'], int(ch-'a') + 'A', "Key" + strings.ToUpper(name), name, false}, true
	case ch >= 'A' && ch <= 'Z':
		return keyCode{macLetters[ch-'A'], int(ch), "Key" + name, name, true}, true
	case ch >= '0' && ch <= '9':
		return keyCode{macDigits[ch-'0'], int(ch), "Digit" + name, name, false}, true
	}
	if i := strings.IndexByte(shiftedDigits, ch); i >= 0 {
		return keyCode{macDigits[i], '0' + i, "Digit" + string(rune('0'+i)), name, true}, true
	}
	for _, m := range marks {
		if name == m.plain || name == m.shifted {
			return keyCode{m.mac, m.win, m.code, name, name == m.shifted}, true
		}
	}
	return keyCode{}, false
}
