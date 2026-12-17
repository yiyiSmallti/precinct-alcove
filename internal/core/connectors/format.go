package connectors

import (
	"regexp"
	"strings"
)

var (
	htmlText  = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	htmlValue = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")

	mdHeading = regexp.MustCompile(`^\s{0,3}#{1,6}\s+(.+?)\s*#*$`)
	mdBullet  = regexp.MustCompile(`^(\s*)[-*+]\s+`)
	mdRule    = regexp.MustCompile(`^\s*(?:-{3,}|\*{3,}|_{3,})\s*$`)
	mdLink    = regexp.MustCompile(`!?\[([^\]\n]+)\]\((https?://[^\s)]+)\)`)
	mdBold    = regexp.MustCompile(`\*\*([^*\n]+)\*\*`)
	mdItalic  = regexp.MustCompile(`(^|[^\w*])\*([^*\s](?:[^*\n]*[^*\s])?)\*($|[^\w*])`)
	mdStrike  = regexp.MustCompile(`~~([^~\n]+)~~`)
)

// telegramHTML turns a bot's Markdown into the few tags Telegram shows. What
// it does not know stays as it was written.
func telegramHTML(md string) string {
	var b strings.Builder
	var code []string
	in, lang := false, ""
	quote := false
	endQuote := func() {
		if quote {
			b.WriteString("</blockquote>\n")
			quote = false
		}
	}
	endCode := func() {
		b.WriteString("<pre>")
		if lang != "" {
			b.WriteString(`<code class="language-` + htmlValue.Replace(lang) + `">`)
		}
		b.WriteString(htmlText.Replace(strings.Join(code, "\n")))
		if lang != "" {
			b.WriteString("</code>")
		}
		b.WriteString("</pre>\n")
		code, in = nil, false
	}
	for _, line := range strings.Split(md, "\n") {
		if t := strings.TrimSpace(line); strings.HasPrefix(t, "```") {
			if in {
				endCode()
			} else {
				endQuote()
				in, lang = true, strings.TrimSpace(strings.Trim(t, "`"))
			}
			continue
		}
		if in {
			code = append(code, line)
			continue
		}
		if rest, ok := strings.CutPrefix(strings.TrimLeft(line, " "), ">"); ok {
			if !quote {
				b.WriteString("<blockquote>")
				quote = true
			} else {
				b.WriteString("\n")
			}
			b.WriteString(telegramInline(strings.TrimPrefix(rest, " ")))
			continue
		}
		endQuote()
		if h := mdHeading.FindStringSubmatch(line); h != nil {
			// The whole line is bold already.
			b.WriteString("<b>" + telegramInline(strings.ReplaceAll(h[1], "**", "")) + "</b>\n")
			continue
		}
		if mdRule.MatchString(line) {
			b.WriteString("———\n")
			continue
		}
		b.WriteString(telegramInline(mdBullet.ReplaceAllString(line, "$1• ")) + "\n")
	}
	if in {
		endCode()
	}
	endQuote()
	return strings.TrimSpace(b.String())
}

// telegramInline marks up one line. Code spans are left alone.
func telegramInline(line string) string {
	spans := strings.Split(line, "`")
	var b strings.Builder
	for i, s := range spans {
		switch {
		case i%2 == 1 && i < len(spans)-1:
			b.WriteString("<code>" + htmlText.Replace(s) + "</code>")
		case i%2 == 1: // a backtick without its pair
			b.WriteString("`" + telegramMarks(s))
		default:
			b.WriteString(telegramMarks(s))
		}
	}
	return b.String()
}

func telegramMarks(s string) string {
	s = htmlValue.Replace(s)
	s = mdBold.ReplaceAllString(s, "<b>$1</b>")
	s = mdItalic.ReplaceAllString(s, "$1<i>$2</i>$3")
	s = mdStrike.ReplaceAllString(s, "<s>$1</s>")
	return mdLink.ReplaceAllString(s, `<a href="$2">$1</a>`)
}

var slackMention = regexp.MustCompile(`<([!@#])`)

// slackMarkdown keeps an answer from calling people or whole channels.
func slackMarkdown(s string) string { return slackMention.ReplaceAllString(s, "&lt;$1") }

var feishuTag = regexp.MustCompile(`(?i)<(/?\s*(?:at|person|button|img|image)\b)`)

// feishuMarkdown does the same for a Feishu card, where tags are live.
func feishuMarkdown(s string) string { return feishuTag.ReplaceAllString(s, "&lt;$1") }
