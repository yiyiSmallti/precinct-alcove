package filepreview

import (
	"encoding/base64"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strings"

	"github.com/egoist/mygo/ui/markdown/parser"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/editorx"
)

// maxPageOutput is how much text of one output the page shows.
const maxPageOutput = 200_000

// notebookCSP keeps a notebook, which is anyone's, from running or loading
// anything: no scripts, and pictures only from the page and its folder.
const notebookCSP = `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; img-src data: 'self'; frame-src 'self' about:; form-action 'none'; base-uri 'none'">`

const notebookCSS = `
.nb { max-width: 860px; margin: 0 auto; padding: 16px 20px 40px; display: flex; flex-direction: column; gap: 14px; }
.cell { border: 1px solid var(--line); border-radius: 10px; background: var(--surface); overflow: hidden; }
.cell-head { padding: 6px 12px; background: var(--well); border-bottom: 1px solid var(--line); font-size: 11.5px; color: var(--ink3); font-family: var(--mono); }
.cell-src { margin: 0; padding: 12px 14px; font-family: var(--mono); font-size: 12.5px; line-height: 1.55; white-space: pre-wrap; word-break: break-word; background: var(--code-bg); }
.cell-md { padding: 4px 14px; line-height: 1.65; overflow-wrap: break-word; }
.cell-md pre, .cell-md code { font-family: var(--mono); font-size: 12.5px; background: var(--code-bg); border-radius: 4px; }
.cell-md pre { padding: 10px 12px; overflow: auto; }
.cell-md a { color: var(--accent); }
.cell-md img, .cell-out img { max-width: 100%; height: auto; }
.cell-md table { border-collapse: collapse; }
.cell-md th, .cell-md td { border: 1px solid var(--line); padding: 4px 8px; }
.cell-md blockquote { margin: 0.8em 0; padding: 2px 14px; border-left: 3px solid var(--line-strong); color: var(--ink2); }
.cell-out { border-top: 1px solid var(--line); padding: 10px 14px; font-family: var(--mono); font-size: 12px; line-height: 1.5; white-space: pre-wrap; word-break: break-word; }
.cell-out.err { color: var(--danger); }
.cell-out iframe { width: 100%; border: 0; background: #FFFFFF; resize: vertical; }
.nb-note { padding: 10px 20px; color: var(--ink2); background: var(--well); }
`

func renderNotebookPage(meta FileMeta, content, assets string, truncated, dark bool) string {
	var nb *editorx.Notebook
	err := fmt.Errorf("文件超过 %d MiB", editorx.MaxNotebookBytes>>20)
	if !truncated {
		nb, err = editorx.ParseNotebook(content)
	}
	if err != nil {
		if len(content) > maxTextBytes {
			content, truncated = strings.ToValidUTF8(content[:maxTextBytes], ""), true
		}
		return renderCodePage(meta, content, truncated, dark)
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<div class="subbar"><span>Jupyter 笔记本 · %d 个单元</span><span class="spacer"></span><span>%s</span></div><div class="nb">`,
		len(nb.Cells), html.EscapeString(formatSize(meta.Size)))
	for _, c := range nb.Cells {
		head := map[string]string{"markdown": "Markdown", "raw": "原始文本"}[c.Type]
		if c.Type == "code" {
			head = "[ ]"
			if c.Count > 0 {
				head = fmt.Sprintf("[%d]", c.Count)
			}
		}
		b.WriteString(`<section class="cell"><div class="cell-head">` + head + `</div>`)
		if c.Type == "markdown" {
			b.WriteString(`<div class="cell-md">` + markdownHTML(c.Source, assets) + `</div>`)
		} else {
			b.WriteString(`<pre class="cell-src">` + html.EscapeString(c.Source) + `</pre>`)
		}
		for _, o := range c.Outputs {
			writeOutput(&b, o, assets)
		}
		b.WriteString(`</section>`)
	}
	b.WriteString(`</div>`)
	page := pageShell(meta.Name, dark, notebookCSS, b.String(), "")
	return strings.Replace(page, "<head>", "<head>\n"+notebookCSP, 1)
}

func writeOutput(b *strings.Builder, o editorx.NotebookOutput, assets string) {
	class := "cell-out"
	if o.Type == "error" || o.Name == "stderr" {
		class += " err"
	}
	b.WriteString(`<div class="` + class + `">`)
	defer b.WriteString(`</div>`)
	data, mime := o.Image()
	if svg := o.SVG(); data == nil && svg != "" {
		data, mime = []byte(svg), "image/svg+xml" // as a picture, it runs nothing
	}
	switch {
	case data != nil:
		b.WriteString(`<img alt="" src="data:` + mime + `;base64,` + base64.StdEncoding.EncodeToString(data) + `">`)
	case o.HTML() != "":
		// In a sandbox it has no scripts, no origin and nowhere to go.
		page := o.HTML()
		height := min(560, 90+26*strings.Count(strings.ToLower(page), "<tr"))
		if !strings.Contains(strings.ToLower(page), "<tr") {
			height = 240
		}
		fmt.Fprintf(b, `<iframe sandbox="" height="%d" srcdoc="%s"></iframe>`, height,
			html.EscapeString(notebookCSP+`<style>body{font:13px sans-serif}table{border-collapse:collapse}td,th{padding:3px 8px;border:1px solid #DFE4E5}</style>`+page))
	case o.Markdown() != "":
		b.WriteString(`<div class="cell-md">` + markdownHTML(o.Markdown(), assets) + `</div>`)
	default:
		text := o.Plain()
		if len(text) > maxPageOutput {
			text = strings.ToValidUTF8(text[:maxPageOutput], "") + "\n…（输出较长，只显示前面部分）"
		}
		b.WriteString(html.EscapeString(text))
	}
}

var linkScheme = regexp.MustCompile(`^(?i:https?:|mailto:|#)`)

// markdownHTML renders Markdown anyone may have written: its HTML shows as
// text, links go to the web, and pictures come from the notebook's folder.
func markdownHTML(src, assets string) string {
	d := parser.Parse(src)
	var b strings.Builder
	esc := html.EscapeString
	inlines := func(i int) {
		ins := d.Inlines(i)
		var walk func(from, to int)
		walk = func(from, to int) {
			for k := from; k < to; k = ins[k].Next {
				in := ins[k]
				wrap := func(open, shut string) {
					b.WriteString(open)
					walk(k+1, in.Next)
					b.WriteString(shut)
				}
				switch in.Kind {
				case parser.SoftBreak:
					b.WriteString("\n")
				case parser.LineBreak:
					b.WriteString("<br>")
				case parser.Code, parser.Math:
					b.WriteString("<code>" + esc(in.Text) + "</code>")
				case parser.Emphasis:
					wrap("<em>", "</em>")
				case parser.Strong:
					wrap("<strong>", "</strong>")
				case parser.Strikethrough:
					wrap("<del>", "</del>")
				case parser.Link:
					if linkScheme.MatchString(in.Dest) {
						wrap(`<a target="_blank" rel="noopener" href="`+esc(in.Dest)+`">`, "</a>")
					} else {
						wrap("", "")
					}
				case parser.Image:
					alt := esc(parser.PlainText(ins[k+1 : in.Next]))
					if strings.Contains(in.Dest, ":") {
						b.WriteString(alt)
						break
					}
					path := in.Dest
					if p, err := url.PathUnescape(path); err == nil {
						path = p
					}
					b.WriteString(`<img alt="` + alt + `" src="` + esc(assets+url.PathEscape(strings.TrimPrefix(path, "./"))) + `">`)
				default:
					b.WriteString(esc(in.Text))
				}
			}
		}
		walk(0, len(ins))
	}
	var block func(i int)
	block = func(i int) {
		bl := d.Block(i)
		inside := func(open, shut string) {
			b.WriteString(open)
			for k := range d.Children(i) {
				block(k)
			}
			b.WriteString(shut)
		}
		text := func(tag string) {
			b.WriteString("<" + tag + ">")
			inlines(i)
			b.WriteString("</" + tag + ">")
		}
		switch bl.Kind {
		case parser.Paragraph:
			text("p")
		case parser.Heading:
			text(fmt.Sprintf("h%d", bl.Level))
		case parser.ThematicBreak:
			b.WriteString("<hr>")
		case parser.CodeBlock, parser.HTMLBlock, parser.MathBlock:
			b.WriteString("<pre>" + esc(d.Lines(i)) + "</pre>")
		case parser.Quote:
			inside("<blockquote>", "</blockquote>")
		case parser.List:
			if bl.Ordered {
				inside(fmt.Sprintf(`<ol start="%d">`, bl.Number), "</ol>")
			} else {
				inside("<ul>", "</ul>")
			}
		case parser.Item:
			box := map[parser.Task]string{parser.Unchecked: "☐ ", parser.Checked: "☑ "}[bl.Task]
			inside("<li>"+box, "</li>")
		case parser.Table:
			inside("<table>", "</table>")
		case parser.TableRow:
			inside("<tr>", "</tr>")
		case parser.TableCell:
			text("td")
		default:
			inside("", "")
		}
	}
	block(0)
	return b.String()
}
