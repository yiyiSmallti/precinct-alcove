package lsp

import (
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Position is a place in a text as servers count it: a line from 0, and
// UTF-16 units into it.
type Position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

// Range is the text from Start to End.
type Range struct {
	Start Position `json:"start"`
	End   Position `json:"end"`
}

// positionAt is the position of a byte offset of text.
func positionAt(text string, offset int) Position {
	offset = min(max(offset, 0), len(text))
	for offset > 0 && offset < len(text) && !utf8.RuneStart(text[offset]) {
		offset--
	}
	line := strings.Count(text[:offset], "\n")
	start := strings.LastIndexByte(text[:offset], '\n') + 1
	units := 0
	for _, r := range text[start:offset] {
		units += utf16.RuneLen(r)
	}
	return Position{line, units}
}

// offsetOf is the byte offset of p in text, kept within its line and at the
// start of a character.
func offsetOf(text string, p Position) int {
	start := 0
	for range p.Line {
		nl := strings.IndexByte(text[start:], '\n')
		if nl < 0 {
			return len(text)
		}
		start += nl + 1
	}
	return start + lineByte(text[start:], p.Character)
}

// lineByte is the byte units UTF-16 units into the first line of rest.
func lineByte(rest string, units int) int {
	for i, r := range rest {
		if r == '\n' || r == '\r' || units <= 0 {
			return i
		}
		if units -= utf16.RuneLen(r); units < 0 {
			return i // in the middle of a pair
		}
	}
	return len(rest)
}

// pathURI is the file: address of an absolute path.
func pathURI(path string) string { return pathURIOn(path, runtime.GOOS == "windows") }

func pathURIOn(path string, windows bool) string {
	u := url.URL{Scheme: "file"}
	if windows {
		path = strings.ReplaceAll(path, `\`, "/")
		if rest, ok := strings.CutPrefix(path, "//"); ok {
			host, share, _ := strings.Cut(rest, "/")
			u.Host, path = host, "/"+share
		} else if !strings.HasPrefix(path, "/") {
			path = "/" + path
		}
	}
	u.Path = path
	return u.String()
}

// uriPath is the path of a file: address, "" for any other kind.
func uriPath(uri string) string { return uriPathOn(uri, runtime.GOOS == "windows") }

func uriPathOn(uri string, windows bool) string {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" || u.Path == "" {
		return ""
	}
	p := u.Path
	if !windows {
		return filepath.Clean(p)
	}
	if u.Host != "" && u.Host != "localhost" {
		p = "//" + u.Host + p
	} else if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = strings.ToUpper(p[1:2]) + p[2:] // servers disagree on the drive's case
	}
	return strings.ReplaceAll(p, "/", `\`)
}
