package artifacts

import (
	"encoding/json"
	"html"
	"regexp"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/i18n"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// CollectedBlock is one fenced HTML, Markdown or chart block found in a
// conversation entry, ready to archive as an artifact.
type CollectedBlock struct {
	SourceKey string
	Title     string
	Kind      string
	Language  string
	Content   string
}

type parsedBlock struct {
	index    int
	lang     string
	kind     string
	language string
	content  string
}

// CollectBlocks walks a conversation and collects the finished assistant
// code blocks that should be archived. There is no fixed block count limit:
// a long task with more than 64 blocks must still archive the later ones.
func CollectBlocks(entries []*events.Entry, taskID, fallback string) []CollectedBlock {
	var out []CollectedBlock
	var walk func(list []*events.Entry, prefix string, depth int)
	walk = func(list []*events.Entry, prefix string, depth int) {
		if depth > 8 {
			return
		}
		for i, e := range list {
			if e == nil {
				continue
			}
			key := e.UID
			if key == "" {
				key = e.Key
			}
			if key == "" {
				key = "entry-" + itoa(i)
			}
			if prefix != "" {
				key = prefix + "/" + key
			}
			if e.Kind == events.Assistant && !e.Streaming {
				for _, b := range ParseBlocks(e.Text) {
					out = append(out, CollectedBlock{
						SourceKey: "task:" + taskID + ":block:" + key + ":" + itoa(b.index) + ":" + b.lang,
						Title:     BlockTitle(b.kind, b.language, b.content, fallback),
						Kind:      b.kind,
						Language:  b.language,
						Content:   b.content,
					})
				}
			}
			if len(e.AgentEntries) > 0 {
				walk(e.AgentEntries, key+"/agent", depth+1)
			}
		}
	}
	walk(entries, "", 0)
	return out
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [24]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// ParseBlocks reads fenced HTML, Markdown and chart blocks from text.
func ParseBlocks(text string) []parsedBlock {
	if !strings.Contains(text, "```") && !strings.Contains(text, "~~~") {
		return nil
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var out []parsedBlock
	blockIndex := 0
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		ch, n, info, ok := fenceOpen(trimmed)
		if !ok {
			continue
		}
		lang := strings.ToLower(strings.TrimSpace(info))
		if j := strings.IndexAny(lang, " \t"); j >= 0 {
			lang = lang[:j]
		}
		var body []string
		for i++; i < len(lines); i++ {
			if fenceCloses(strings.TrimSpace(lines[i]), ch, n) {
				break
			}
			body = append(body, lines[i])
		}
		idx := blockIndex
		blockIndex++
		kind, language, wanted := blockKind(lang)
		if !wanted {
			continue
		}
		content := strings.Join(body, "\n")
		if strings.TrimSpace(content) == "" || len(content) > MaxContentBytes {
			continue
		}
		out = append(out, parsedBlock{index: idx, lang: lang, kind: kind, language: language, content: content})
	}
	return out
}

func fenceOpen(trimmed string) (byte, int, string, bool) {
	if len(trimmed) < 3 {
		return 0, 0, "", false
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0, "", false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, "", false
	}
	info := trimmed[n:]
	if ch == '`' && strings.ContainsRune(info, '`') {
		return 0, 0, "", false
	}
	return ch, n, info, true
}

func fenceCloses(trimmed string, ch byte, n int) bool {
	if len(trimmed) < n || trimmed[0] != ch {
		return false
	}
	i := 0
	for i < len(trimmed) && trimmed[i] == ch {
		i++
	}
	if i < n {
		return false
	}
	return strings.TrimSpace(trimmed[i:]) == ""
}

func blockKind(lang string) (kind, language string, ok bool) {
	switch lang {
	case "html":
		return KindHTML, "html", true
	case "markdown", "md":
		return KindMarkdown, "markdown", true
	case "chart":
		return KindChart, LangChart, true
	case "mermaid":
		return KindChart, LangMermaid, true
	}
	return "", "", false
}

var (
	artifactTitleRe = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	artifactH1Re    = regexp.MustCompile(`(?is)<h1[^>]*>(.*?)</h1>`)
	artifactTagRe   = regexp.MustCompile(`(?s)<[^>]*>`)
)

// BlockTitle derives a display title for an archived block.
func BlockTitle(kind, language, content, fallback string) string {
	fallback = strings.TrimSpace(fallback)
	var title string
	switch kind {
	case KindMarkdown:
		for _, line := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
			t := strings.TrimSpace(line)
			if strings.HasPrefix(t, "#") {
				rest := strings.TrimLeft(t, "#")
				if strings.TrimSpace(rest) != "" && (len(t) > len(rest)) && (t[len(rest)-1] == ' ' || t[len(rest)-1] == '\t') {
					title = strings.TrimSpace(rest)
					break
				}
			}
		}
	case KindHTML:
		if m := artifactTitleRe.FindStringSubmatch(content); m != nil {
			title = cleanHTMLTitle(m[1])
		}
		if title == "" {
			if m := artifactH1Re.FindStringSubmatch(content); m != nil {
				title = cleanHTMLTitle(m[1])
			}
		}
	case KindChart:
		if language != LangMermaid {
			var chart struct {
				Title string `json:"title"`
			}
			if json.Unmarshal([]byte(content), &chart) == nil {
				title = strings.TrimSpace(chart.Title)
			}
		}
	}
	if title == "" {
		title = fallback
	}
	if kind == KindChart {
		suffix := i18n.T("图表")
		if language == LangMermaid {
			suffix = i18n.T("Mermaid 图")
		}
		if title == "" {
			title = suffix
		} else {
			title += " · " + suffix
		}
	}
	if title == "" {
		title = i18n.T("未命名成果")
	}
	if r := []rune(title); len(r) > 120 {
		title = string(r[:120])
	}
	return title
}

func cleanHTMLTitle(s string) string {
	s = artifactTagRe.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 120 {
		s = string(r[:120])
	}
	return s
}
