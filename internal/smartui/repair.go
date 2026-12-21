package smartui

import (
	"encoding/json"
	"strings"
)

// repairPartialJSON auto-closes a truncated JSON object or array streamed
// from a language model so the Smart Interface compiler can render partial
// components progressively as tokens arrive.
func repairPartialJSON(src string) string {
	s := strings.TrimSpace(src)
	if s == "" {
		return "{}"
	}
	if json.Valid([]byte(s)) {
		return s
	}

	// Scan character-by-character, tracking string/escape state and the
	// nesting stack of '{' and '['.
	var stack []byte
	inStr := false
	esc := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inStr {
			if esc {
				esc = false
				continue
			}
			if ch == '\\' {
				esc = true
				continue
			}
			if ch == '"' {
				inStr = false
			}
			continue
		}
		switch ch {
		case '"':
			inStr = true
		case '{', '[':
			stack = append(stack, ch)
		case '}':
			if len(stack) > 0 && stack[len(stack)-1] == '{' {
				stack = stack[:len(stack)-1]
			}
		case ']':
			if len(stack) > 0 && stack[len(stack)-1] == '[' {
				stack = stack[:len(stack)-1]
			}
		}
	}

	// Build repaired string.
	var b strings.Builder
	b.WriteString(s)
	if inStr {
		if esc {
			// Drop dangling backslash before closing the quote.
			cur := b.String()
			b.Reset()
			b.WriteString(cur[:len(cur)-1])
		}
		b.WriteByte('"')
	}

	candidate := closeTrailing(b.String(), stack)
	if json.Valid([]byte(candidate)) {
		return candidate
	}

	// If still invalid (e.g. truncated mid-key, mid-number, or mid-literal like
	// `"foo": tru` or `"foo":`), trim back to the last safe structural boundary
	// (comma, '{', '[') and re-close.
	repaired := trimToSafeBoundary(b.String())
	if json.Valid([]byte(repaired)) {
		return repaired
	}
	return "{}"
}

func closeTrailing(s string, stack []byte) string {
	t := strings.TrimRight(s, " \t\r\n")
	// Remove a dangling comma.
	t = strings.TrimRight(t, ",")
	t = strings.TrimRight(t, " \t\r\n")
	// If ending with ':' inside an object, supply null so the key stays valid.
	if strings.HasSuffix(t, ":") {
		t += "null"
	}
	var out strings.Builder
	out.WriteString(t)
	for i := len(stack) - 1; i >= 0; i-- {
		if stack[i] == '{' {
			out.WriteByte('}')
		} else {
			out.WriteByte(']')
		}
	}
	return out.String()
}

func trimToSafeBoundary(s string) string {
	// Walk backwards looking for structural boundaries outside strings.
	positions := safeBoundaries(s)
	for i := len(positions) - 1; i >= 0; i-- {
		cut := s[:positions[i]]
		cut = strings.TrimRight(cut, " \t\r\n,")
		if cut == "" {
			continue
		}
		st := openStack(cut)
		cand := closeTrailing(cut, st)
		if json.Valid([]byte(cand)) {
			return cand
		}
	}
	return "{}"
}

func safeBoundaries(s string) []int {
	var pos []int
	inStr := false
	esc := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inStr {
			if esc {
				esc = false
				continue
			}
			if ch == '\\' {
				esc = true
				continue
			}
			if ch == '"' {
				inStr = false
			}
			continue
		}
		switch ch {
		case '"':
			inStr = true
		case ',', '{', '[', '}', ']':
			pos = append(pos, i+1)
		}
	}
	return pos
}

func openStack(s string) []byte {
	var stack []byte
	inStr := false
	esc := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inStr {
			if esc {
				esc = false
				continue
			}
			if ch == '\\' {
				esc = true
				continue
			}
			if ch == '"' {
				inStr = false
			}
			continue
		}
		switch ch {
		case '"':
			inStr = true
		case '{', '[':
			stack = append(stack, ch)
		case '}':
			if len(stack) > 0 && stack[len(stack)-1] == '{' {
				stack = stack[:len(stack)-1]
			}
		case ']':
			if len(stack) > 0 && stack[len(stack)-1] == '[' {
				stack = stack[:len(stack)-1]
			}
		}
	}
	return stack
}
