package editorx

import (
	"regexp"
	"strconv"
	"strings"
)

// MarkdownAction names a Markdown formatting toolbar command.
type MarkdownAction string

const (
	MDBold       MarkdownAction = "bold"
	MDItalic     MarkdownAction = "italic"
	MDStrike     MarkdownAction = "strike"
	MDInlineCode MarkdownAction = "code"
	MDCodeBlock  MarkdownAction = "codeblock"
	MDHeading1   MarkdownAction = "h1"
	MDHeading2   MarkdownAction = "h2"
	MDHeading3   MarkdownAction = "h3"
	MDHeading4   MarkdownAction = "h4"
	MDHeading5   MarkdownAction = "h5"
	MDHeading6   MarkdownAction = "h6"
	// MDParagraph takes a heading's marks away.
	MDParagraph  MarkdownAction = "p"
	MDUnordered  MarkdownAction = "ul"
	MDOrdered    MarkdownAction = "ol"
	MDTaskList   MarkdownAction = "task"
	MDQuote      MarkdownAction = "quote"
	MDLink       MarkdownAction = "link"
	MDHorizontal MarkdownAction = "hr"
	MDTable      MarkdownAction = "table"
)

// ApplyMarkdownFormat applies a Markdown formatting action to text around byte
// range [start, end], returning the updated text and new selection range.
func ApplyMarkdownFormat(text string, start, end int, action MarkdownAction) (newText string, newStart, newEnd int) {
	if start < 0 {
		start = 0
	}
	if end < start {
		start, end = end, start
	}
	if end > len(text) {
		end = len(text)
	}

	switch action {
	case MDBold:
		return wrapInline(text, start, end, "**", "**", "粗体文本")
	case MDItalic:
		return wrapInline(text, start, end, "*", "*", "斜体文本")
	case MDStrike:
		return wrapInline(text, start, end, "~~", "~~", "删除线")
	case MDInlineCode:
		return wrapInline(text, start, end, "`", "`", "code")
	case MDLink:
		sel := text[start:end]
		if sel == "" {
			ins := "[链接文字](https://)"
			out := text[:start] + ins + text[end:]
			return out, start + 1, start + 1 + len("链接文字")
		}
		ins := "[" + sel + "](https://)"
		out := text[:start] + ins + text[end:]
		urlStart := start + len("[") + len(sel) + len("](")
		return out, urlStart, urlStart + len("https://")
	case MDCodeBlock:
		sel := text[start:end]
		prefix := "```\n"
		suffix := "\n```"
		if start > 0 && text[start-1] != '\n' {
			prefix = "\n" + prefix
		}
		if end < len(text) && text[end] != '\n' {
			suffix += "\n"
		}
		out := text[:start] + prefix + sel + suffix + text[end:]
		cStart := start + len(prefix)
		return out, cStart, cStart + len(sel)
	case MDHeading1:
		return toggleLinePrefix(text, start, end, "# ")
	case MDHeading2:
		return toggleLinePrefix(text, start, end, "## ")
	case MDHeading3:
		return toggleLinePrefix(text, start, end, "### ")
	case MDHeading4:
		return toggleLinePrefix(text, start, end, "#### ")
	case MDHeading5:
		return toggleLinePrefix(text, start, end, "##### ")
	case MDHeading6:
		return toggleLinePrefix(text, start, end, "###### ")
	case MDParagraph:
		return unheading(text, start, end)
	case MDUnordered:
		return toggleLinePrefix(text, start, end, "- ")
	case MDOrdered:
		return toggleLinePrefix(text, start, end, "1. ")
	case MDTaskList:
		return toggleLinePrefix(text, start, end, "- [ ] ")
	case MDQuote:
		return toggleLinePrefix(text, start, end, "> ")
	case MDHorizontal:
		ins := "\n---\n"
		if start == 0 || text[start-1] == '\n' {
			ins = "---\n"
		}
		out := text[:start] + ins + text[end:]
		pos := start + len(ins)
		return out, pos, pos
	case MDTable:
		ins := "| 列 1 | 列 2 |\n| --- | --- |\n| 内容 | 内容 |\n"
		if start > 0 && text[start-1] != '\n' {
			ins = "\n" + ins
		}
		out := text[:start] + ins + text[end:]
		pos := start + len(ins)
		return out, pos, pos
	default:
		return text, start, end
	}
}

// wrapInline puts marks around the selection, or takes away the ones around
// or inside it.
func wrapInline(text string, start, end int, open, close, placeholder string) (string, int, int) {
	sel := text[start:end]
	if marksAround(text, start, end, open) {
		return text[:start-len(open)] + sel + text[end+len(close):], start - len(open), end - len(open)
	}
	if len(sel) > 2*len(open) && marksAround(text, start+len(open), end-len(close), open) {
		return text[:start] + sel[len(open):len(sel)-len(close)] + text[end:], start, end - len(open) - len(close)
	}
	if sel == "" {
		sel = placeholder
	}
	return text[:start] + open + sel + close + text[end:], start + len(open), start + len(open) + len(sel)
}

// marksAround reports whether mark stands right around text[start:end]. A
// lone * is not one of the two of **: ** is bold, *** bold and italic.
func marksAround(text string, start, end int, mark string) bool {
	if start < 0 || end < start || !strings.HasSuffix(text[:start], mark) || !strings.HasPrefix(text[end:], mark) {
		return false
	}
	if strings.Trim(mark, "*") != "" {
		return true
	}
	before := start - len(strings.TrimRight(text[:start], "*"))
	after := len(text[end:]) - len(strings.TrimLeft(text[end:], "*"))
	n := min(before, after)
	if mark == "*" {
		return n%2 == 1
	}
	return n >= 2
}

var (
	reListMark = regexp.MustCompile(`^(\s*)(?:[-*+] \[[ xX]\] |[-*+] |\d+[.)] )`)
	reHeadMark = regexp.MustCompile(`^#{1,6}\s+`)
)

// HeadingAction is the action that makes a heading of level 1 to 6, or a
// paragraph of level 0.
func HeadingAction(level int) MarkdownAction {
	switch level {
	case 1:
		return MDHeading1
	case 2:
		return MDHeading2
	case 3:
		return MDHeading3
	case 4:
		return MDHeading4
	case 5:
		return MDHeading5
	case 6:
		return MDHeading6
	}
	return MDParagraph
}

// unheading takes the heading marks off the selected lines.
func unheading(text string, start, end int) (string, int, int) {
	lineStart := strings.LastIndexByte(text[:start], '\n') + 1
	lineEnd := len(text)
	if end > start && text[end-1] == '\n' {
		end--
	}
	if i := strings.IndexByte(text[end:], '\n'); i >= 0 {
		lineEnd = end + i
	}
	lines := strings.Split(text[lineStart:lineEnd], "\n")
	cut := 0
	for i, ln := range lines {
		next := reHeadMark.ReplaceAllString(ln, "")
		if i == 0 {
			cut = len(ln) - len(next)
		}
		lines[i] = next
	}
	out := strings.Join(lines, "\n")
	if lineEnd-lineStart == len(out) {
		return text, start, end
	}
	if start == end {
		p := max(start-cut, lineStart)
		return text[:lineStart] + out + text[lineEnd:], p, p
	}
	return text[:lineStart] + out + text[lineEnd:], lineStart, lineStart + len(out)
}

// toggleLinePrefix gives the selected lines a prefix, in place of another of
// its kind (a heading's level, a list's marker), or takes it away when they
// all have it. Blank lines among others are left alone; "1. " counts up.
func toggleLinePrefix(text string, start, end int, prefix string) (string, int, int) {
	lineStart := strings.LastIndexByte(text[:start], '\n') + 1
	lineEnd := len(text)
	if end > start && text[end-1] == '\n' {
		end-- // the selection ends before the next line
	}
	if i := strings.IndexByte(text[end:], '\n'); i >= 0 {
		lineEnd = end + i
	}
	lines := strings.Split(text[lineStart:lineEnd], "\n")
	skip := func(ln string) bool { return len(lines) > 1 && strings.TrimSpace(ln) == "" }
	has := func(ln string) bool {
		m := reListMark.FindString(ln)
		switch prefix {
		case "1. ":
			return m != "" && strings.ContainsAny(m, "0123456789")
		case "- ":
			return m != "" && !strings.ContainsAny(m, "0123456789[")
		case "- [ ] ":
			return strings.Contains(m, "[")
		}
		return strings.HasPrefix(ln, prefix)
	}
	strip := func(ln string) string {
		switch {
		case strings.HasPrefix(prefix, "#"):
			return reHeadMark.ReplaceAllString(ln, "")
		case prefix == "> ":
			return strings.TrimPrefix(ln, prefix)
		}
		return reListMark.ReplaceAllString(ln, "$1")
	}
	all := true
	for _, ln := range lines {
		all = all && (skip(ln) || has(ln))
	}
	n := 0
	for i, ln := range lines {
		if skip(ln) {
			continue
		}
		switch {
		case all:
			lines[i] = strip(ln)
		case prefix == "> ":
			lines[i] = prefix + ln
		case strings.HasPrefix(prefix, "#"):
			lines[i] = prefix + strip(ln)
		default:
			n++
			p := prefix
			if prefix == "1. " {
				p = strconv.Itoa(n) + ". "
			}
			bare := strip(ln)
			body := strings.TrimLeft(bare, " \t")
			lines[i] = bare[:len(bare)-len(body)] + p + body
		}
	}
	out := strings.Join(lines, "\n")
	return text[:lineStart] + out + text[lineEnd:], lineStart, lineStart + len(out)
}
