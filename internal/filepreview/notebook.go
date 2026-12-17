package filepreview

import (
	"fmt"
	"html"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/editorx"
)

func renderNotebookPage(meta FileMeta, content string, truncated bool, dark bool) string {
	nb, err := editorx.ParseNotebook(content)
	if err != nil {
		return renderCodePage(meta, content, truncated, dark)
	}
	css := `
.nb { max-width: 860px; margin: 0 auto; padding: 16px 20px 40px; display: flex; flex-direction: column; gap: 14px; }
.cell { border: 1px solid var(--line); border-radius: 10px; background: var(--surface); overflow: hidden; }
.cell-head { display: flex; align-items: center; gap: 8px; padding: 6px 12px; background: var(--well); border-bottom: 1px solid var(--line); font-size: 11.5px; color: var(--ink3); font-family: var(--mono); }
.cell-src { margin: 0; padding: 12px 14px; overflow: auto; font-family: var(--mono); font-size: 12.5px; line-height: 1.55; white-space: pre-wrap; word-break: break-word; background: var(--code-bg); }
.cell-md { padding: 12px 14px; white-space: pre-wrap; line-height: 1.65; }
.cell-out { border-top: 1px solid var(--line); padding: 10px 14px; font-family: var(--mono); font-size: 12px; line-height: 1.5; background: var(--surface); white-space: pre-wrap; word-break: break-word; }
.cell-out.err { color: var(--danger); }
.cell-out img { max-width: 100%; height: auto; display: block; margin: 6px 0; }
`
	var sb strings.Builder
	sb.WriteString(`<div class="subbar"><span>Jupyter 笔记本 · `)
	sb.WriteString(fmt.Sprintf("%d 个单元", len(nb.Cells)))
	sb.WriteString(`</span><span class="spacer"></span><span>`)
	sb.WriteString(html.EscapeString(formatSize(meta.Size)))
	sb.WriteString(`</span></div><div class="nb">`)
	for i, c := range nb.Cells {
		badge := fmt.Sprintf("[%d]", i+1)
		if c.CellType == "code" {
			if c.ExecutionCount != nil {
				badge = fmt.Sprintf("In [%d]", *c.ExecutionCount)
			} else {
				badge = "In [ ]"
			}
		} else if c.CellType == "markdown" {
			badge = "Markdown"
		}
		sb.WriteString(`<section class="cell"><div class="cell-head"><span>`)
		sb.WriteString(html.EscapeString(badge))
		sb.WriteString(`</span></div>`)
		if c.CellType == "markdown" {
			sb.WriteString(`<div class="cell-md">`)
			sb.WriteString(html.EscapeString(c.Source))
			sb.WriteString(`</div>`)
		} else {
			sb.WriteString(`<pre class="cell-src">`)
			sb.WriteString(html.EscapeString(c.Source))
			sb.WriteString(`</pre>`)
		}
		for _, o := range c.Outputs {
			switch o.OutputType {
			case "stream":
				cls := "cell-out"
				if o.Name == "stderr" {
					cls += " err"
				}
				sb.WriteString(`<div class="` + cls + `">`)
				sb.WriteString(html.EscapeString(o.Text))
				sb.WriteString(`</div>`)
			case "execute_result", "display_data":
				if png := strings.TrimSpace(o.Data["image/png"]); png != "" {
					sb.WriteString(`<div class="cell-out"><img src="data:image/png;base64,`)
					sb.WriteString(html.EscapeString(png))
					sb.WriteString(`"></div>`)
				} else if txt := o.Data["text/plain"]; txt != "" {
					sb.WriteString(`<div class="cell-out">`)
					sb.WriteString(html.EscapeString(txt))
					sb.WriteString(`</div>`)
				}
			case "error":
				sb.WriteString(`<div class="cell-out err">`)
				if len(o.Traceback) > 0 {
					sb.WriteString(html.EscapeString(strings.Join(o.Traceback, "\n")))
				} else {
					sb.WriteString(html.EscapeString(o.EName + ": " + o.EValue))
				}
				sb.WriteString(`</div>`)
			}
		}
		sb.WriteString(`</section>`)
	}
	sb.WriteString(`</div>`)
	return pageShell(meta.Name, dark, css, sb.String(), "")
}
