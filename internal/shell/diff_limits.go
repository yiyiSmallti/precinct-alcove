package shell

import (
	"unicode/utf16"
	"unicode/utf8"
)

// Orca measures the combined text in UTF-16 code units. Check this before
// constructing editor buffers. A virtual list also needs a per-row budget.
const (
	diffMaxChars  = 6_000_000
	diffLineBytes = 4096
)

func diffTextTooLarge(a, b []byte) bool {
	if len(a)+len(b) <= diffMaxChars {
		return false
	}
	remaining := diffMaxChars
	for _, data := range [][]byte{a, b} {
		for len(data) > 0 {
			r, n := utf8.DecodeRune(data)
			remaining -= utf16.RuneLen(r)
			if remaining < 0 {
				return true
			}
			data = data[n:]
		}
	}
	return false
}

func diffDisplayLine(line string) string {
	if len(line) <= diffLineBytes {
		return line
	}
	end := diffLineBytes
	for !utf8.RuneStart(line[end]) {
		end--
	}
	return tx("〔超长行，仅显示开头〕") + line[:end] + "…"
}
