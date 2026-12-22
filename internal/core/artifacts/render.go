package artifacts

import (
	"encoding/json"
	"fmt"
	"html"
	"math"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const artifactCSS = `
:root { color-scheme: light dark; --bg:#fcfdfd; --card:#ffffff; --ink:#172027; --muted:#5f6b73; --line:#dfe4e5; --accent:#1d5c99; --accent2:#2e8b72; --accent3:#c47722; }
@media (prefers-color-scheme: dark) { :root { --bg:#161b1f; --card:#1e252b; --ink:#e3e9ec; --muted:#9aa6ad; --line:#2e373e; --accent:#7aaee4; --accent2:#5cc08e; --accent3:#e4af4c; } }
* { box-sizing: border-box; }
html, body { margin:0; padding:0; background:var(--bg); color:var(--ink); font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Hiragino Sans GB","Microsoft YaHei",sans-serif; font-size:15px; line-height:1.65; }
.page { max-width: 900px; margin: 0 auto; padding: 32px 24px 48px; }
pre { background: rgba(127,127,127,.10); border:1px solid var(--line); border-radius:8px; padding:14px 16px; overflow:auto; font-size:13px; line-height:1.55; }
code { font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size:.92em; }
h1,h2,h3,h4,h5,h6 { line-height:1.3; margin:1.35em 0 .55em; }
h1 { font-size:1.8em; margin-top:0; }
h2 { font-size:1.4em; border-bottom:1px solid var(--line); padding-bottom:.25em; }
a { color:var(--accent); }
blockquote { margin:1em 0; padding:.25em 1em; border-left:4px solid var(--line); color:var(--muted); }
ul,ol { padding-left:1.7em; }
li { margin:.2em 0; }
hr { border:0; border-top:1px solid var(--line); margin:2em 0; }
table { border-collapse:collapse; width:100%; margin:1em 0; }
th,td { border:1px solid var(--line); padding:6px 10px; text-align:left; }
th { background:rgba(127,127,127,.08); }
.figure { background:var(--card); border:1px solid var(--line); border-radius:14px; padding:20px; margin:24px 0; }
.figure h1 { font-size:1.25em; margin:0 0 16px; }
.figure svg { display:block; width:100%; height:auto; max-height:620px; }
.fallback { color:var(--muted); font-size:13px; }
`

func standaloneHTML(title, body, extraCSS string) string {
	return "<!doctype html>\n<html lang=\"zh-CN\">\n<head>\n<meta charset=\"utf-8\">\n<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n<title>" +
		html.EscapeString(title) + "</title>\n<style>" + artifactCSS + extraCSS + "</style>\n</head>\n<body>\n" + body + "\n</body>\n</html>\n"
}

func looksLikeFullHTML(s string) bool {
	l := strings.ToLower(s)
	return strings.Contains(l, "<!doctype html") || strings.Contains(l, "<html")
}

// PreviewHTML renders an artifact version as a standalone HTML document.
func (s *Store) PreviewHTML(a Artifact, n int) ([]byte, error) {
	raw, err := s.VersionContent(a, n)
	if err != nil {
		return nil, err
	}
	switch a.Kind {
	case KindHTML:
		content := string(raw)
		if looksLikeFullHTML(content) {
			return []byte(content), nil
		}
		body := "<main class=\"page\">" + content + "</main>"
		return []byte(standaloneHTML(a.Title, body, "")), nil
	case KindMarkdown:
		return []byte(renderMarkdownHTML(a.Title, string(raw))), nil
	case KindChart:
		if a.Language == LangMermaid {
			return []byte(renderMermaidHTML(a.Title, string(raw))), nil
		}
		return []byte(renderChartHTML(a.Title, raw)), nil
	default:
		return nil, &Error{Msg: "不支持的成果类型"}
	}
}

func renderMarkdownHTML(title, src string) string {
	body := "<article class=\"page\">\n" + markdownToHTML(src) + "\n</article>"
	return standaloneHTML(title, body, "")
}

func markdownToHTML(src string) string {
	src = strings.ReplaceAll(src, "\r\n", "\n")
	lines := strings.Split(src, "\n")
	var out strings.Builder
	for i := 0; i < len(lines); {
		line := lines[i]
		trim := strings.TrimSpace(line)
		if trim == "" {
			i++
			continue
		}
		if fence, lang, ok := fenceStart(trim); ok {
			i++
			var code []string
			for i < len(lines) {
				if strings.TrimSpace(lines[i]) == fence || strings.HasPrefix(strings.TrimSpace(lines[i]), fence) {
					i++
					break
				}
				code = append(code, lines[i])
				i++
			}
			out.WriteString("<pre><code")
			if lang != "" {
				out.WriteString(" class=\"language-" + html.EscapeString(lang) + "\"")
			}
			out.WriteString(">")
			out.WriteString(html.EscapeString(strings.Join(code, "\n")))
			out.WriteString("</code></pre>\n")
			continue
		}
		if h := headingRe.FindStringSubmatch(trim); h != nil {
			level := len(h[1])
			out.WriteString(fmt.Sprintf("<h%d>%s</h%d>\n", level, inlineMarkdown(h[2]), level))
			i++
			continue
		}
		if trim == "---" || trim == "***" || trim == "___" {
			out.WriteString("<hr>\n")
			i++
			continue
		}
		if strings.HasPrefix(trim, ">") {
			var parts []string
			for i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), ">") {
				part := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lines[i]), ">"))
				parts = append(parts, part)
				i++
			}
			out.WriteString("<blockquote><p>" + inlineMarkdown(strings.Join(parts, "\n")) + "</p></blockquote>\n")
			continue
		}
		if isTableSeparator(lines, i) {
			headers := splitTableRow(strings.TrimSpace(lines[i]))
			i += 2
			out.WriteString("<table>\n<thead><tr>")
			for _, h := range headers {
				out.WriteString("<th>" + inlineMarkdown(h) + "</th>")
			}
			out.WriteString("</tr></thead>\n<tbody>\n")
			for i < len(lines) && strings.Contains(lines[i], "|") && strings.TrimSpace(lines[i]) != "" {
				cells := splitTableRow(strings.TrimSpace(lines[i]))
				out.WriteString("<tr>")
				for _, c := range cells {
					out.WriteString("<td>" + inlineMarkdown(c) + "</td>")
				}
				out.WriteString("</tr>\n")
				i++
			}
			out.WriteString("</tbody></table>\n")
			continue
		}
		if ul := unorderedItemRe.FindStringSubmatch(strings.TrimLeft(line, " \t")); ul != nil {
			out.WriteString("<ul>\n")
			for i < len(lines) && unorderedItemRe.MatchString(strings.TrimLeft(lines[i], " \t")) {
				m := unorderedItemRe.FindStringSubmatch(strings.TrimLeft(lines[i], " \t"))
				out.WriteString("<li>" + inlineMarkdown(m[1]) + "</li>\n")
				i++
			}
			out.WriteString("</ul>\n")
			continue
		}
		if ol := orderedItemRe.FindStringSubmatch(strings.TrimLeft(line, " \t")); ol != nil {
			out.WriteString("<ol>\n")
			for i < len(lines) && orderedItemRe.MatchString(strings.TrimLeft(lines[i], " \t")) {
				m := orderedItemRe.FindStringSubmatch(strings.TrimLeft(lines[i], " \t"))
				out.WriteString("<li>" + inlineMarkdown(m[1]) + "</li>\n")
				i++
			}
			out.WriteString("</ol>\n")
			continue
		}
		var para []string
		for i < len(lines) {
			t := strings.TrimSpace(lines[i])
			if t == "" || fenceStarts(t) || headingRe.MatchString(t) || strings.HasPrefix(t, ">") ||
				unorderedItemRe.MatchString(strings.TrimLeft(lines[i], " \t")) || orderedItemRe.MatchString(strings.TrimLeft(lines[i], " \t")) ||
				isTableSeparator(lines, i) {
				break
			}
			para = append(para, t)
			i++
		}
		out.WriteString("<p>" + inlineMarkdown(strings.Join(para, "\n")) + "</p>\n")
	}
	return out.String()
}

var (
	headingRe       = regexp.MustCompile(`^(#{1,6})\s+(.+)$`)
	unorderedItemRe = regexp.MustCompile(`^[-*+]\s+(.+)$`)
	orderedItemRe   = regexp.MustCompile(`^\d+[.)]\s+(.+)$`)
	linkRe          = regexp.MustCompile(`\[([^\]]+)\]\(([^)]+)\)`)
)

func fenceStarts(s string) bool {
	_, _, ok := fenceStart(s)
	return ok
}

func fenceStart(s string) (fence, lang string, ok bool) {
	for _, f := range []string{"```", "~~~"} {
		if strings.HasPrefix(s, f) {
			lang = strings.TrimSpace(strings.TrimPrefix(s, f))
			if i := strings.IndexAny(lang, " \t"); i >= 0 {
				lang = lang[:i]
			}
			return f, strings.ToLower(lang), true
		}
	}
	return "", "", false
}

func splitTableRow(s string) []string {
	s = strings.TrimPrefix(s, "|")
	s = strings.TrimSuffix(s, "|")
	parts := strings.Split(s, "|")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

func isTableSeparator(lines []string, i int) bool {
	if i+1 >= len(lines) || !strings.Contains(lines[i], "|") || !strings.Contains(lines[i+1], "-") {
		return false
	}
	for _, c := range strings.TrimSpace(lines[i+1]) {
		if c != '|' && c != '-' && c != ':' && c != ' ' {
			return false
		}
	}
	return true
}

func inlineMarkdown(s string) string {
	var b strings.Builder
	for len(s) > 0 {
		if s[0] == '`' {
			if j := strings.IndexByte(s[1:], '`'); j >= 0 {
				b.WriteString("<code>")
				b.WriteString(html.EscapeString(s[1 : 1+j]))
				b.WriteString("</code>")
				s = s[j+2:]
				continue
			}
		}
		if loc := linkRe.FindStringSubmatchIndex(s); loc != nil && loc[0] == 0 {
			label, href := s[loc[2]:loc[3]], s[loc[4]:loc[5]]
			if safeLink(href) {
				b.WriteString(`<a href="` + html.EscapeString(href) + `" rel="noreferrer">` + inlineMarkdown(label) + `</a>`)
			} else {
				b.WriteString(inlineMarkdown(label))
			}
			s = s[loc[1]:]
			continue
		}
		if strings.HasPrefix(s, "**") {
			if j := strings.Index(s[2:], "**"); j >= 0 {
				b.WriteString("<strong>" + inlineMarkdown(s[2:2+j]) + "</strong>")
				s = s[j+4:]
				continue
			}
		}
		if strings.HasPrefix(s, "~~") {
			if j := strings.Index(s[2:], "~~"); j >= 0 {
				b.WriteString("<del>" + inlineMarkdown(s[2:2+j]) + "</del>")
				s = s[j+4:]
				continue
			}
		}
		next := len(s)
		for _, marker := range []string{"`", "[", "**", "~~"} {
			if j := strings.Index(s[1:], marker); j >= 0 && j+1 < next {
				next = j + 1
			}
		}
		if next == len(s) {
			b.WriteString(html.EscapeString(s))
			break
		}
		b.WriteString(html.EscapeString(s[:next]))
		s = s[next:]
	}
	return b.String()
}

func safeLink(href string) bool {
	u, err := url.Parse(href)
	if err != nil {
		return false
	}
	return u.Scheme == "http" || u.Scheme == "https" || u.Scheme == "mailto" || strings.HasPrefix(href, "#")
}

type chartData struct {
	Type   string     `json:"type"`
	Title  string     `json:"title"`
	Labels []string   `json:"labels"`
	Values []*float64 `json:"values"`
}

func renderChartHTML(title string, raw []byte) string {
	var cd chartData
	if err := json.Unmarshal(raw, &cd); err == nil {
		if svg, ok := chartSVG(cd); ok {
			if strings.TrimSpace(cd.Title) != "" {
				title = strings.TrimSpace(cd.Title)
			}
			body := "<main class=\"page\"><div class=\"figure\"><h1>" + html.EscapeString(title) + "</h1>" + svg + "</div></main>"
			return standaloneHTML(title, body, "")
		}
	}
	body := "<main class=\"page\"><h1>" + html.EscapeString(title) + "</h1><p class=\"fallback\">无法渲染图表数据，以下为源码：</p><pre><code>" + html.EscapeString(string(raw)) + "</code></pre></main>"
	return standaloneHTML(title, body, "")
}

var chartColors = []string{"#2f6fb0", "#2e8b72", "#c47722", "#a44f7a", "#6b6fb5", "#b85d4b", "#4c8b9e", "#7b8552"}

func chartSVG(cd chartData) (string, bool) {
	if len(cd.Values) == 0 || len(cd.Values) != len(cd.Labels) || len(cd.Values) > 64 {
		return "", false
	}
	vals := make([]float64, len(cd.Values))
	for i, v := range cd.Values {
		if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) || math.Abs(*v) > 1e12 {
			return "", false
		}
		vals[i] = *v
	}
	switch strings.ToLower(cd.Type) {
	case "bar":
		return barSVG(cd.Labels, vals), true
	case "line":
		return lineSVG(cd.Labels, vals), true
	case "pie":
		return pieSVG(cd.Labels, vals)
	default:
		return "", false
	}
}

func svgText(x, y float64, text, anchor, size string) string {
	return fmt.Sprintf(`<text x="%.1f" y="%.1f" text-anchor="%s" font-size="%s" fill="currentColor">%s</text>`, x, y, anchor, size, html.EscapeString(text))
}

func barSVG(labels []string, vals []float64) string {
	const w, h, left, right, top, bottom = 760.0, 420.0, 64.0, 24.0, 24.0, 86.0
	minV, maxV := vals[0], vals[0]
	for _, v := range vals[1:] {
		if v < minV {
			minV = v
		}
		if v > maxV {
			maxV = v
		}
	}
	if minV > 0 {
		minV = 0
	}
	if maxV < 0 {
		maxV = 0
	}
	if minV == maxV {
		maxV = minV + 1
	}
	plotW, plotH := w-left-right, h-top-bottom
	zeroY := top + plotH*(maxV/(maxV-minV))
	var b strings.Builder
	b.WriteString(fmt.Sprintf(`<svg viewBox="0 0 %.0f %.0f" role="img" aria-label="柱状图">`, w, h))
	for i := 0; i <= 4; i++ {
		y := top + plotH*float64(i)/4
		v := maxV - (maxV-minV)*float64(i)/4
		fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="currentColor" stroke-opacity=".14"/>`, left, y, w-right, y)
		b.WriteString(svgText(left-8, y+4, strconv.FormatFloat(v, 'g', 4, 64), "end", "11"))
	}
	fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="currentColor" stroke-opacity=".4"/>`, left, zeroY, w-right, zeroY)
	slot := plotW / float64(len(vals))
	bw := math.Min(48, slot*0.62)
	for i, v := range vals {
		y := top + plotH*((maxV-v)/(maxV-minV))
		topY := math.Min(y, zeroY)
		bh := math.Abs(y - zeroY)
		if bh < 0.5 {
			bh = 0.5
		}
		x := left + slot*float64(i) + (slot-bw)/2
		fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="4" fill="%s"/>`, x, topY, bw, bh, chartColors[i%len(chartColors)])
		if i < len(labels) {
			b.WriteString(svgText(x+bw/2, h-bottom+20, clipLabel(labels[i], 10), "middle", "11"))
		}
		b.WriteString(svgText(x+bw/2, topY-5, strconv.FormatFloat(v, 'g', 5, 64), "middle", "10"))
	}
	b.WriteString("</svg>")
	return b.String()
}

func lineSVG(labels []string, vals []float64) string {
	const w, h, left, right, top, bottom = 760.0, 420.0, 64.0, 24.0, 24.0, 86.0
	minV, maxV := vals[0], vals[0]
	for _, v := range vals[1:] {
		if v < minV {
			minV = v
		}
		if v > maxV {
			maxV = v
		}
	}
	if minV > 0 {
		minV = 0
	}
	if maxV < 0 {
		maxV = 0
	}
	if minV == maxV {
		maxV = minV + 1
	}
	plotW, plotH := w-left-right, h-top-bottom
	step := plotW
	if len(vals) > 1 {
		step = plotW / float64(len(vals)-1)
	}
	var pts []string
	for i, v := range vals {
		x := left + step*float64(i)
		y := top + plotH*((maxV-v)/(maxV-minV))
		pts = append(pts, fmt.Sprintf("%.1f,%.1f", x, y))
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf(`<svg viewBox="0 0 %.0f %.0f" role="img" aria-label="折线图">`, w, h))
	for i := 0; i <= 4; i++ {
		y := top + plotH*float64(i)/4
		v := maxV - (maxV-minV)*float64(i)/4
		fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="currentColor" stroke-opacity=".14"/>`, left, y, w-right, y)
		b.WriteString(svgText(left-8, y+4, strconv.FormatFloat(v, 'g', 4, 64), "end", "11"))
	}
	b.WriteString(`<polyline fill="none" stroke="#2f6fb0" stroke-width="3" points="` + strings.Join(pts, " ") + `"/>`)
	for i, v := range vals {
		x := left + step*float64(i)
		y := top + plotH*((maxV-v)/(maxV-minV))
		fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="4" fill="#2f6fb0"/>`, x, y)
		b.WriteString(svgText(x, y-9, strconv.FormatFloat(v, 'g', 5, 64), "middle", "10"))
		if i < len(labels) {
			b.WriteString(svgText(x, h-bottom+20, clipLabel(labels[i], 10), "middle", "11"))
		}
	}
	b.WriteString("</svg>")
	return b.String()
}

func pieSVG(labels []string, vals []float64) (string, bool) {
	total := 0.0
	for _, v := range vals {
		if v < 0 {
			return "", false
		}
		total += v
	}
	if total <= 0 {
		return "", false
	}
	const w, h = 760.0, 420.0
	cx, cy, r := 250.0, 200.0, 145.0
	start := -math.Pi / 2
	var b strings.Builder
	b.WriteString(fmt.Sprintf(`<svg viewBox="0 0 %.0f %.0f" role="img" aria-label="饼图">`, w, h))
	for i, v := range vals {
		if v == 0 {
			continue
		}
		end := start + 2*math.Pi*v/total
		x1, y1 := cx+r*math.Cos(start), cy+r*math.Sin(start)
		x2, y2 := cx+r*math.Cos(end), cy+r*math.Sin(end)
		large := 0
		if end-start > math.Pi {
			large = 1
		}
		if len(vals) == 1 || v == total {
			fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="%.1f" fill="%s"/>`, cx, cy, r, chartColors[i%len(chartColors)])
		} else {
			fmt.Fprintf(&b, `<path d="M%.1f %.1f L%.1f %.1f A%.1f %.1f 0 %d 1 %.1f %.1f Z" fill="%s"/>`, cx, cy, x1, y1, r, r, large, x2, y2, chartColors[i%len(chartColors)])
		}
		start = end
	}
	for i, label := range labels {
		y := 58.0 + float64(i)*28.0
		if y > h-24 {
			break
		}
		fmt.Fprintf(&b, `<rect x="470" y="%.1f" width="14" height="14" rx="3" fill="%s"/>`, y-11, chartColors[i%len(chartColors)])
		pct := 0.0
		if total > 0 {
			pct = vals[i] / total * 100
		}
		b.WriteString(svgText(492, y, fmt.Sprintf("%s  %.1f%%", clipLabel(label, 12), pct), "start", "12"))
	}
	b.WriteString("</svg>")
	return b.String(), true
}

func clipLabel(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max <= 1 {
		return string(r[:max])
	}
	return string(r[:max-1]) + "…"
}

var (
	flowHeadRe = regexp.MustCompile(`^(?:graph|flowchart)\s+(TD|TB|BT|LR|RL)$`)
	pieHeadRe  = regexp.MustCompile(`^pie(?:\s+showData)?(?:\s+title\s+(.+))?$`)
	pieItemRe  = regexp.MustCompile(`^"([^"]+)"\s*:\s*([0-9]+(?:\.[0-9]+)?)$`)
	flowNodeRe = regexp.MustCompile(`^([\p{L}\p{N}_-]+)\s*(?:\[([^\[\]]+)\]|\(([^()]+)\)|\{([^{}]+)\})?$`)
)

func renderMermaidHTML(title, src string) string {
	lines := splitMermaidLines(src)
	if len(lines) >= 2 {
		if h := pieHeadRe.FindStringSubmatch(lines[0]); h != nil {
			var labels []string
			var vals []float64
			for _, line := range lines[1:] {
				m := pieItemRe.FindStringSubmatch(strings.TrimSpace(line))
				if m == nil {
					labels, vals = nil, nil
					break
				}
				v, err := strconv.ParseFloat(m[2], 64)
				if err != nil {
					labels, vals = nil, nil
					break
				}
				labels, vals = append(labels, m[1]), append(vals, v)
			}
			if len(vals) > 0 {
				if svg, ok := pieSVG(labels, vals); ok {
					if strings.TrimSpace(h[1]) != "" {
						title = strings.TrimSpace(h[1])
					}
					body := "<main class=\"page\"><div class=\"figure\"><h1>" + html.EscapeString(title) + "</h1>" + svg + "</div></main>"
					return standaloneHTML(title, body, "")
				}
			}
		}
		if svg, ok := flowchartSVG(lines); ok {
			body := "<main class=\"page\"><div class=\"figure\"><h1>" + html.EscapeString(title) + "</h1>" + svg + "</div></main>"
			return standaloneHTML(title, body, "")
		}
	}
	body := "<main class=\"page\"><h1>" + html.EscapeString(title) + "</h1><p class=\"fallback\">无法渲染流程图，以下为源码：</p><pre><code>" + html.EscapeString(src) + "</code></pre></main>"
	return standaloneHTML(title, body, "")
}

func splitMermaidLines(src string) []string {
	var lines []string
	for _, raw := range strings.FieldsFunc(src, func(r rune) bool { return r == '\n' || r == ';' }) {
		t := strings.TrimSpace(raw)
		if t != "" && !strings.HasPrefix(t, "%%") {
			lines = append(lines, t)
		}
	}
	return lines
}

type flowGraph struct {
	names []string
	edges [][3]any // from, to int, label string
	level []int
}

func parseFlowGraph(lines []string) (*flowGraph, bool) {
	if len(lines) < 2 {
		return nil, false
	}
	m := flowHeadRe.FindStringSubmatch(lines[0])
	if m == nil {
		return nil, false
	}
	g := &flowGraph{}
	ids := map[string]int{}
	for _, line := range lines[1:] {
		prev := -1
		for _, raw := range strings.Split(line, "-->") {
			part := strings.TrimSpace(raw)
			label := ""
			if prev >= 0 && strings.HasPrefix(part, "|") {
				var ok bool
				label, part, ok = strings.Cut(part[1:], "|")
				if !ok {
					return nil, false
				}
				label = strings.TrimSpace(label)
			}
			n := flowNodeRe.FindStringSubmatch(strings.TrimSpace(part))
			if n == nil {
				return nil, false
			}
			id, ok := ids[n[1]]
			if !ok {
				id = len(g.names)
				ids[n[1]] = id
				name := strings.Trim(strings.TrimSpace(n[2]+n[3]+n[4]), "\"")
				if name == "" {
					name = n[1]
				}
				g.names = append(g.names, name)
			}
			if prev >= 0 {
				g.edges = append(g.edges, [3]any{prev, id, label})
			}
			if len(g.names) > 32 || len(g.edges) > 48 {
				return nil, false
			}
			prev = id
		}
	}
	if len(g.edges) == 0 {
		return nil, false
	}
	// Simple layered layout: assign each node one plus the maximum level of
	// its non-cyclic predecessors, bounded to keep cycles readable.
	g.level = make([]int, len(g.names))
	for pass := 0; pass < len(g.names); pass++ {
		changed := false
		for _, e := range g.edges {
			from, to := e[0].(int), e[1].(int)
			if from == to {
				continue
			}
			if g.level[to] < g.level[from]+1 && g.level[from] < len(g.names)-1 {
				g.level[to] = g.level[from] + 1
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	return g, true
}

func flowchartSVG(lines []string) (string, bool) {
	g, ok := parseFlowGraph(lines)
	if !ok {
		return "", false
	}
	maxLevel := 0
	for _, l := range g.level {
		if l > maxLevel {
			maxLevel = l
		}
	}
	byLevel := map[int][]int{}
	for i, l := range g.level {
		byLevel[l] = append(byLevel[l], i)
	}
	sort.Ints(byLevel[maxLevel])
	const w = 760.0
	nodeW, nodeH := 164.0, 52.0
	rowGap := 84.0
	h := float64(maxLevel+1)*rowGap + 80
	if h < 220 {
		h = 220
	}
	pos := make([][2]float64, len(g.names))
	for l := 0; l <= maxLevel; l++ {
		ids := byLevel[l]
		sort.Ints(ids)
		n := len(ids)
		for j, id := range ids {
			x := w * float64(j+1) / float64(n+1)
			y := 56 + float64(l)*rowGap
			pos[id] = [2]float64{x, y}
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<svg viewBox="0 0 %.0f %.0f" role="img" aria-label="流程图">`, w, h)
	b.WriteString(`<defs><marker id="arrow" markerWidth="8" markerHeight="8" refX="7" refY="4" orient="auto"><path d="M0 0 L8 4 L0 8 Z" fill="currentColor" fill-opacity=".55"/></marker></defs>`)
	for _, e := range g.edges {
		from, to := e[0].(int), e[1].(int)
		x1, y1 := pos[from][0], pos[from][1]+nodeH/2
		x2, y2 := pos[to][0], pos[to][1]-nodeH/2
		if to == from {
			x2, y2 = pos[from][0]+nodeW/2+34, pos[from][1]
		}
		fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="currentColor" stroke-opacity=".5" stroke-width="1.5" marker-end="url(#arrow)"/>`, x1, y1, x2, y2)
		if label, _ := e[2].(string); label != "" {
			b.WriteString(svgText((x1+x2)/2+6, (y1+y2)/2, label, "start", "10"))
		}
	}
	for i, name := range g.names {
		x, y := pos[i][0], pos[i][1]
		fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="10" fill="currentColor" fill-opacity=".05" stroke="currentColor" stroke-opacity=".35"/>`, x-nodeW/2, y-nodeH/2, nodeW, nodeH)
		b.WriteString(svgText(x, y+4, clipLabel(name, 16), "middle", "12"))
	}
	b.WriteString("</svg>")
	return b.String(), true
}
