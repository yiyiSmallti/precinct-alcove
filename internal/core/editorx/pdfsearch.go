package editorx

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"encoding/hex"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
)

// PDFMatch represents one text search hit in a PDF document.
type PDFMatch struct {
	Page    int    // 1-based page number
	Snippet string // short excerpt surrounding the match
	Offset  int    // byte offset in the page's extracted text
}

// SearchPDF extracts text from path (uncompressed and FlateDecode content
// streams) and returns matching occurrences across pages.
func SearchPDF(path, query string, matchCase bool) ([]PDFMatch, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	pages := ExtractPDFPages(data)
	return searchPDFPages(pages, query, matchCase), nil
}

// SearchPDFBytes searches in-memory PDF bytes (useful for tests).
func SearchPDFBytes(data []byte, query string, matchCase bool) []PDFMatch {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil
	}
	return searchPDFPages(ExtractPDFPages(data), query, matchCase)
}

func searchPDFPages(pages []string, query string, matchCase bool) []PDFMatch {
	needle := query
	if !matchCase {
		needle = strings.ToLower(query)
	}
	var matches []PDFMatch
	for i, text := range pages {
		hay := text
		if !matchCase {
			hay = strings.ToLower(text)
		}
		pos := 0
		for {
			idx := strings.Index(hay[pos:], needle)
			if idx < 0 {
				break
			}
			at := pos + idx
			matches = append(matches, PDFMatch{
				Page:    i + 1,
				Snippet: buildSnippet(text, at, len(query)),
				Offset:  at,
			})
			if len(matches) >= 500 {
				return matches
			}
			pos = at + len(needle)
		}
	}
	return matches
}

func buildSnippet(text string, offset, matchLen int) string {
	start := offset - 32
	if start < 0 {
		start = 0
	}
	// Align to rune boundary.
	for start > 0 && start < len(text) && text[start]&0xC0 == 0x80 {
		start--
	}
	end := offset + matchLen + 48
	if end > len(text) {
		end = len(text)
	}
	for end < len(text) && text[end]&0xC0 == 0x80 {
		end++
	}
	s := strings.Join(strings.Fields(text[start:end]), " ")
	if start > 0 {
		s = "…" + s
	}
	if end < len(text) {
		s += "…"
	}
	return s
}

var (
	rePDFObj     = regexp.MustCompile(`(?s)(\d+)\s+\d+\s+obj\b(.*?)endobj`)
	rePDFPage    = regexp.MustCompile(`/Type\s*/Page\b`)
	rePDFPages   = regexp.MustCompile(`/Type\s*/Pages\b`)
	reContents1  = regexp.MustCompile(`/Contents\s+(\d+)\s+\d+\s+R`)
	reContentsAr = regexp.MustCompile(`(?s)/Contents\s*\[(.*?)\]`)
	reRef        = regexp.MustCompile(`(\d+)\s+\d+\s+R`)
)

// ExtractPDFPages extracts text per page from raw PDF bytes.
func ExtractPDFPages(data []byte) []string {
	type pdfObj struct {
		num  int
		body []byte
	}
	matches := rePDFObj.FindAllSubmatch(data, -1)
	objs := make(map[int][]byte, len(matches))
	order := make([]pdfObj, 0, len(matches))
	for _, m := range matches {
		num, err := strconv.Atoi(string(m[1]))
		if err != nil {
			continue
		}
		objs[num] = m[2]
		order = append(order, pdfObj{num: num, body: m[2]})
	}

	// Collect page content object numbers in document order.
	var pages []string
	for _, o := range order {
		if !rePDFPage.Match(o.body) || rePDFPages.Match(o.body) {
			continue
		}
		var contentNums []int
		if m := reContents1.FindSubmatch(o.body); m != nil {
			if n, err := strconv.Atoi(string(m[1])); err == nil {
				contentNums = append(contentNums, n)
			}
		} else if m := reContentsAr.FindSubmatch(o.body); m != nil {
			for _, rm := range reRef.FindAllSubmatch(m[1], -1) {
				if n, err := strconv.Atoi(string(rm[1])); err == nil {
					contentNums = append(contentNums, n)
				}
			}
		}
		var sb strings.Builder
		for _, cn := range contentNums {
			if body, ok := objs[cn]; ok {
				if stream := extractPDFStream(body); len(stream) > 0 {
					if txt := extractTextFromContentStream(stream); txt != "" {
						if sb.Len() > 0 {
							sb.WriteByte('\n')
						}
						sb.WriteString(txt)
					}
				}
			}
		}
		pages = append(pages, sb.String())
	}

	// Fallback: if no /Type /Page objects were matched (e.g. compressed object
	// streams or minimal synthetic PDFs), scan all streams sequentially.
	if len(pages) == 0 {
		for _, o := range order {
			stream := extractPDFStream(o.body)
			if len(stream) == 0 {
				continue
			}
			if txt := extractTextFromContentStream(stream); strings.TrimSpace(txt) != "" {
				pages = append(pages, txt)
			}
		}
	}
	return pages
}

func extractPDFStream(objBody []byte) []byte {
	idx := bytes.Index(objBody, []byte("stream"))
	if idx < 0 {
		return nil
	}
	dict := objBody[:idx]
	start := idx + len("stream")
	if start < len(objBody) && objBody[start] == '\r' {
		start++
	}
	if start < len(objBody) && objBody[start] == '\n' {
		start++
	}
	end := bytes.Index(objBody[start:], []byte("endstream"))
	if end < 0 {
		return nil
	}
	raw := bytes.TrimRight(objBody[start:start+end], "\r\n")
	if bytes.Contains(dict, []byte("/FlateDecode")) {
		zr, err := zlib.NewReader(bytes.NewReader(raw))
		if err == nil {
			defer zr.Close()
			if out, err := io.ReadAll(io.LimitReader(zr, 4<<20)); err == nil {
				return out
			}
		}
	}
	return raw
}

// extractTextFromContentStream walks PDF text operators (Tj, TJ, ', ") inside
// a decompressed content stream.
func extractTextFromContentStream(stream []byte) string {
	var out strings.Builder
	var lastStr string
	var arrStrs []string
	inArray := false

	i := 0
	n := len(stream)
	for i < n {
		b := stream[i]
		// Skip whitespace and comments.
		if b == ' ' || b == '\t' || b == '\r' || b == '\n' || b == '\f' || b == 0 {
			i++
			continue
		}
		if b == '%' {
			for i < n && stream[i] != '\n' && stream[i] != '\r' {
				i++
			}
			continue
		}
		switch b {
		case '(':
			s, next := readPDFLiteralString(stream, i)
			i = next
			if inArray {
				arrStrs = append(arrStrs, s)
			} else {
				lastStr = s
			}
		case '<':
			if i+1 < n && stream[i+1] == '<' {
				// Dictionary delimiter, skip.
				i += 2
				continue
			}
			s, next := readPDFHexString(stream, i)
			i = next
			if inArray {
				arrStrs = append(arrStrs, s)
			} else {
				lastStr = s
			}
		case '[':
			inArray = true
			arrStrs = arrStrs[:0]
			i++
		case ']':
			inArray = false
			i++
		case '\'':
			if lastStr != "" {
				out.WriteByte('\n')
				out.WriteString(lastStr)
				lastStr = ""
			}
			i++
		case '"':
			if lastStr != "" {
				out.WriteByte('\n')
				out.WriteString(lastStr)
				lastStr = ""
			}
			i++
		default:
			start := i
			for i < n && !isPDFDelim(stream[i]) {
				i++
			}
			tok := string(stream[start:i])
			switch tok {
			case "Tj":
				if lastStr != "" {
					out.WriteString(lastStr)
					lastStr = ""
				}
			case "TJ":
				if len(arrStrs) > 0 {
					for _, s := range arrStrs {
						out.WriteString(s)
					}
					arrStrs = arrStrs[:0]
				}
			case "T*", "Td", "TD", "ET":
				if out.Len() > 0 && !strings.HasSuffix(out.String(), "\n") && !strings.HasSuffix(out.String(), " ") {
					out.WriteByte(' ')
				}
			}
		}
	}
	return strings.TrimSpace(out.String())
}

func isPDFDelim(b byte) bool {
	switch b {
	case ' ', '\t', '\r', '\n', '\f', 0, '(', ')', '<', '>', '[', ']', '{', '}', '/', '%', '\'', '"':
		return true
	}
	return false
}

func readPDFLiteralString(data []byte, start int) (string, int) {
	var buf bytes.Buffer
	depth := 0
	i := start
	n := len(data)
	for i < n {
		b := data[i]
		if b == '(' {
			if depth > 0 {
				buf.WriteByte('(')
			}
			depth++
			i++
			continue
		}
		if b == ')' {
			depth--
			i++
			if depth == 0 {
				break
			}
			buf.WriteByte(')')
			continue
		}
		if b == '\\' && i+1 < n {
			i++
			esc := data[i]
			switch esc {
			case 'n':
				buf.WriteByte('\n')
				i++
			case 'r':
				buf.WriteByte('\r')
				i++
			case 't':
				buf.WriteByte('\t')
				i++
			case 'b':
				buf.WriteByte('\b')
				i++
			case 'f':
				buf.WriteByte('\f')
				i++
			case '(', ')', '\\':
				buf.WriteByte(esc)
				i++
			case '\r':
				i++
				if i < n && data[i] == '\n' {
					i++
				}
			case '\n':
				i++
			default:
				if esc >= '0' && esc <= '7' {
					val := int(esc - '0')
					i++
					for k := 0; k < 2 && i < n && data[i] >= '0' && data[i] <= '7'; k++ {
						val = val*8 + int(data[i]-'0')
						i++
					}
					buf.WriteByte(byte(val))
				} else {
					buf.WriteByte(esc)
					i++
				}
			}
			continue
		}
		buf.WriteByte(b)
		i++
	}
	return decodePDFBytes(buf.Bytes()), i
}

func readPDFHexString(data []byte, start int) (string, int) {
	i := start + 1
	n := len(data)
	var hexDigits []byte
	for i < n && data[i] != '>' {
		b := data[i]
		if (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F') {
			hexDigits = append(hexDigits, b)
		}
		i++
	}
	if i < n && data[i] == '>' {
		i++
	}
	if len(hexDigits)%2 == 1 {
		hexDigits = append(hexDigits, '0')
	}
	raw := make([]byte, len(hexDigits)/2)
	if _, err := hex.Decode(raw, hexDigits); err != nil {
		return "", i
	}
	return decodePDFBytes(raw), i
}

func decodePDFBytes(raw []byte) string {
	// UTF-16BE with BOM
	if len(raw) >= 2 && raw[0] == 0xFE && raw[1] == 0xFF {
		body := raw[2:]
		u16 := make([]uint16, 0, len(body)/2)
		for i := 0; i+1 < len(body); i += 2 {
			u16 = append(u16, binary.BigEndian.Uint16(body[i:i+2]))
		}
		return string(utf16.Decode(u16))
	}
	return string(raw)
}
