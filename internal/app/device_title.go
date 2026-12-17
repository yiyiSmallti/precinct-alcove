package app

import (
	"strings"
	"unicode"
)

// DeviceTitle is a computer's name as Alcove writes it to a person: its own
// name (System Settings' 电脑名称), spaced the way all the copy is, with a
// space where Chinese meets Latin letters or digits. macOS names a Chinese
// user's Mac 「1的Mac mini」; Alcove says 「1 的 Mac mini」. The name a device
// goes by between devices is left as it is.
func DeviceTitle(name string) string {
	var b strings.Builder
	var prev rune
	for i, r := range name {
		if i > 0 && (unicode.Is(unicode.Han, prev) && latinWord(r) || latinWord(prev) && unicode.Is(unicode.Han, r)) {
			b.WriteByte(' ')
		}
		b.WriteRune(r)
		prev = r
	}
	return b.String()
}

// latinWord reports whether r is an ASCII letter or digit.
func latinWord(r rune) bool {
	return r < 0x80 && (unicode.IsLetter(r) || unicode.IsDigit(r))
}
