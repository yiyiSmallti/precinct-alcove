package editorx

import "strings"

// MarkdownAction names a Markdown formatting toolbar command.
type MarkdownAction string

const (
	MDBold        MarkdownAction = "bold"
	MDItalic      MarkdownAction = "italic"
	MDStrike      MarkdownAction = "strike"
	MDInlineCode  MarkdownAction = "code"
	MDCodeBlock   MarkdownAction = "codeblock"
	MDHeading1    MarkdownAction = "h1"
	MDHeading2    MarkdownAction = "h2"
	MDHeading3    MarkdownAction = "h3"
	MDUnordered   MarkdownAction = "ul"
	MDOrdered     MarkdownAction = "ol"
	MDTaskList    MarkdownAction = "task"
	MDQuote       MarkdownAction = "quote"
	MDLink        MarkdownAction = "link"
	MDHorizontal  MarkdownAction = "hr"
	MDTable       MarkdownAction = "table"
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

func wrapInline(text string, start, end int, open, close, placeholder string) (string, int, int) {
	sel := text[start:end]
	// Unwrap if selection is already wrapped by open/close.
	if start >= len(open) && end+len(close) <= len(text) &&
		text[start-len(open):start] == open && text[end:end+len(close)] == close {
		out := text[:start-len(open)] + sel + text[end+len(close):]
		return out, start - len(open), end - len(open)
	}
	if sel == "" {
		ins := open + placeholder + close
		out := text[:start] + ins + text[end:]
		return out, start + len(open), start + len(open) + len(placeholder)
	}
	ins := open + sel + close
	out := text[:start] + ins + text[end:]
	return out, start + len(open), start + len(open) + len(sel)
}

func toggleLinePrefix(text string, start, end int, prefix string) (string, int, int) {
	lineStart := strings.LastIndexByte(text[:start], '\n') + 1
	lineEnd := len(text)
	if idx := strings.IndexByte(text[end:], '\n'); idx >= 0 {
		lineEnd = end + idx
	}
	block := text[lineStart:lineEnd]
	lines := strings.Split(block, "\n")
	isHeading := strings.HasPrefix(prefix, "#")
	allHave := true
	for _, ln := range lines {
		if !strings.HasPrefix(ln, prefix) {
			allHave = false
			break
		}
	}
	for i, ln := range lines {
		if allHave {
			lines[i] = strings.TrimPrefix(ln, prefix)
		} else {
			if isHeading {
				ln = stripHeadingPrefix(ln)
			}
			lines[i] = prefix + ln
		}
	}
	replaced := strings.Join(lines, "\n")
	out := text[:lineStart] + replaced + text[lineEnd:]
	return out, lineStart, lineStart + len(replaced)
}

func stripHeadingPrefix(line string) string {
	i := 0
	for i < len(line) && i < 6 && line[i] == '#' {
		i++
	}
	if i > 0 && i < len(line) && line[i] == ' ' {
		return line[i+1:]
	}
	return line
}
