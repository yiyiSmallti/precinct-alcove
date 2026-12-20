package issues

import (
	"fmt"
	"strings"
)

// ADFToMarkdown converts a Jira Cloud Atlassian Document Format (ADF) JSON tree
// (or plain string from Jira Server/DC) into readable Markdown.
func ADFToMarkdown(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	m, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	return strings.TrimSpace(renderADFNode(m, 0))
}

func renderADFNode(node map[string]any, listDepth int) string {
	typ, _ := node["type"].(string)
	content, _ := node["content"].([]any)
	attrs, _ := node["attrs"].(map[string]any)

	renderChildren := func(sep string) string {
		parts := make([]string, 0, len(content))
		for _, raw := range content {
			if child, ok := raw.(map[string]any); ok {
				if s := renderADFNode(child, listDepth); s != "" {
					parts = append(parts, s)
				}
			}
		}
		return strings.Join(parts, sep)
	}

	switch typ {
	case "doc":
		return renderChildren("\n\n")
	case "paragraph":
		return renderChildren("")
	case "heading":
		lvl := 2
		if f, ok := attrs["level"].(float64); ok && f >= 1 && f <= 6 {
			lvl = int(f)
		}
		return strings.Repeat("#", lvl) + " " + renderChildren("")
	case "text":
		text, _ := node["text"].(string)
		marks, _ := node["marks"].([]any)
		for _, rawMark := range marks {
			mk, ok := rawMark.(map[string]any)
			if !ok {
				continue
			}
			mt, _ := mk["type"].(string)
			switch mt {
			case "strong":
				text = "**" + text + "**"
			case "em":
				text = "*" + text + "*"
			case "code":
				text = "`" + text + "`"
			case "strike":
				text = "~~" + text + "~~"
			case "link":
				if ma, ok := mk["attrs"].(map[string]any); ok {
					if href, ok := ma["href"].(string); ok && href != "" {
						text = fmt.Sprintf("[%s](%s)", text, href)
					}
				}
			}
		}
		return text
	case "hardBreak":
		return "\n"
	case "rule":
		return "---"
	case "codeBlock":
		lang, _ := attrs["language"].(string)
		return "```" + lang + "\n" + renderChildren("") + "\n```"
	case "blockquote":
		inner := renderChildren("\n")
		lines := strings.Split(inner, "\n")
		for i, l := range lines {
			lines[i] = "> " + l
		}
		return strings.Join(lines, "\n")
	case "bulletList":
		var lines []string
		indent := strings.Repeat("  ", listDepth)
		for _, raw := range content {
			if child, ok := raw.(map[string]any); ok {
				if item := renderADFListItem(child, listDepth+1); item != "" {
					lines = append(lines, indent+"- "+item)
				}
			}
		}
		return strings.Join(lines, "\n")
	case "orderedList":
		var lines []string
		indent := strings.Repeat("  ", listDepth)
		idx := 1
		for _, raw := range content {
			if child, ok := raw.(map[string]any); ok {
				if item := renderADFListItem(child, listDepth+1); item != "" {
					lines = append(lines, fmt.Sprintf("%s%d. %s", indent, idx, item))
					idx++
				}
			}
		}
		return strings.Join(lines, "\n")
	case "taskList":
		var lines []string
		for _, raw := range content {
			if child, ok := raw.(map[string]any); ok {
				ca, _ := child["attrs"].(map[string]any)
				state, _ := ca["state"].(string)
				box := "[ ] "
				if strings.EqualFold(state, "DONE") {
					box = "[x] "
				}
				lines = append(lines, "- "+box+renderADFNode(child, listDepth+1))
			}
		}
		return strings.Join(lines, "\n")
	case "taskItem":
		return renderChildren("")
	case "mention":
		if t, ok := attrs["text"].(string); ok && t != "" {
			return t
		}
		return "@user"
	case "inlineCard":
		if u, ok := attrs["url"].(string); ok && u != "" {
			return u
		}
		return ""
	case "emoji":
		if short, ok := attrs["shortName"].(string); ok {
			return short
		}
		return ""
	default:
		return renderChildren("\n")
	}
}

func renderADFListItem(node map[string]any, depth int) string {
	content, _ := node["content"].([]any)
	parts := make([]string, 0, len(content))
	for _, raw := range content {
		if child, ok := raw.(map[string]any); ok {
			if s := renderADFNode(child, depth); s != "" {
				parts = append(parts, s)
			}
		}
	}
	return strings.Join(parts, "\n")
}

// MarkdownToADF converts plain text / simple Markdown paragraphs into a valid
// Jira Cloud ADF document payload.
func MarkdownToADF(text string) map[string]any {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	blocks := strings.Split(strings.TrimSpace(text), "\n\n")
	nodes := make([]any, 0, len(blocks))
	for _, blk := range blocks {
		blk = strings.TrimSpace(blk)
		if blk == "" {
			continue
		}
		lines := strings.Split(blk, "\n")
		inline := make([]any, 0, len(lines)*2)
		for i, line := range lines {
			if i > 0 {
				inline = append(inline, map[string]any{"type": "hardBreak"})
			}
			if line != "" {
				inline = append(inline, map[string]any{"type": "text", "text": line})
			}
		}
		if len(inline) > 0 {
			nodes = append(nodes, map[string]any{
				"type":    "paragraph",
				"content": inline,
			})
		}
	}
	if len(nodes) == 0 {
		nodes = append(nodes, map[string]any{"type": "paragraph", "content": []any{}})
	}
	return map[string]any{
		"type":    "doc",
		"version": 1,
		"content": nodes,
	}
}
