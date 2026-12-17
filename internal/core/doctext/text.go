package doctext

import (
	"bytes"
	"net/http"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/unicode"
)

// Kind says what a file is, by its content: "image", "pdf", "text", or ""
// for something this package cannot read.
func Kind(data []byte) string {
	switch {
	case IsPDF(data):
		return "pdf"
	case Image(data) != "":
		return "image"
	}
	if _, ok := Plain(data); ok {
		return "text"
	}
	return ""
}

// Image is the type of a picture a model can look at, or "".
func Image(data []byte) string {
	switch t := http.DetectContentType(data); t {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return t
	}
	return ""
}

// Plain is data as text when it is text: UTF-8, or UTF-16 with its mark.
func Plain(data []byte) (string, bool) {
	switch {
	case bytes.HasPrefix(data, []byte{0xFF, 0xFE}), bytes.HasPrefix(data, []byte{0xFE, 0xFF}):
		out, err := unicode.UTF16(unicode.BigEndian, unicode.UseBOM).NewDecoder().Bytes(data)
		if err != nil {
			return "", false
		}
		data = out
	}
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	if !utf8.Valid(data) {
		return "", false
	}
	text := string(data)
	controls := 0
	for _, r := range text {
		if r < ' ' && r != '\n' && r != '\r' && r != '\t' && r != '\f' || r == 0x7f {
			controls++
		}
	}
	if controls > len(text)/100 {
		return "", false
	}
	return strings.ReplaceAll(text, "\r\n", "\n"), true
}
