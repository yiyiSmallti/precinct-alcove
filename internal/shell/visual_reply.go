package shell

import (
	"fmt"
	"html"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/yiyiSmallti/precinct-alcove/internal/openui"
)

// The format request stays in the editable draft. No prompt is silently
// added to other messages or sent when the user chooses a chart.
var visualPrompts = []struct{ label, prompt string }{
	{"智能界面", `请用 smartui 代码块输出原生交互界面，JSON 格式支持 title、state、computed 与 children（可用 metrics、chart、slider、number、input、toggle、select、segmented、tabs、table、timeline、checklist、callout、button 等组件，文本和指标支持 {{ expr | currency:¥ }} 实时联动计算）。`},
	{"OpenUI 交互界面", strings.TrimSpace(openui.Prompt)},
	{"柱状图", `请用 chart 代码块绘制柱状图，JSON 格式为 {"type":"bar","title":"标题","labels":["项目"],"values":[1]}，请替换成实际数据。`},
	{"折线图", `请用 chart 代码块绘制折线图，JSON 格式为 {"type":"line","title":"标题","labels":["项目"],"values":[1]}，请替换成实际数据。`},
	{"饼图", `请用 chart 代码块绘制饼图，JSON 格式为 {"type":"pie","title":"标题","labels":["项目"],"values":[1]}，请替换成实际数据。`},
	{"流程图", "请用 mermaid 代码块绘制流程图，以 flowchart TD 开头，每行用 A[步骤] -->|条件| B[下一步] 格式连接节点，只使用简单节点和箭头。"},
	{"交互页面", "请用一个 html 代码块给出可直接预览的交互页面，内联样式和脚本，不使用外部资源。"},
}

func visualMenu(mn *ui.Menu, input *string) {
	mn.Submenu(tx("可视化回复"), func(menu *ui.Menu) {
		for _, item := range visualPrompts {
			if menu.Item(tx(item.label)).Chosen() {
				appendVisualDraft(input, item.prompt)
			}
		}
	})
}

type figureState struct {
	lang, code string
	fig        *replyFigure
	source     bool
	mode       string
	selected   int
}

func appendVisualDraft(input *string, prompt string) {
	if *input != "" {
		prompt = *input + "\n\n" + prompt
	}
	setDraft(input, prompt)
}

func (st *figureState) question() string {
	f, i := st.fig, st.selected
	if f.flow != nil {
		if i < 0 {
			return "请解释这张流程图的主要步骤和分支条件。"
		}
		return fmt.Sprintf("请解释流程图中「%s」这一步的作用、前置条件和后续分支。", f.flow.names[i])
	}
	title := f.Title
	if title == "" {
		title = tx("图表")
	}
	return fmt.Sprintf("请结合「%s」分析「%s」（%s）这个数据点，并说明可能的原因。", title, f.Labels[i], figureNum(f.Values[i]))
}

func (s *Shell) replyBlocks(pal *palette, draft func() *string, streaming bool) map[string]func(*ui.Context, *markdown.CodeBlockView) {
	render := func(c *ui.Context, b *markdown.CodeBlockView) {
		if b.Open || b.Language != "html" && s.chatPrefs().PlainFigures {
			markdown.DefaultCodeBlock(c, b)
			return
		}
		code := b.Code()
		if b.Language == "html" {
			if len(code) <= 512<<10 && strings.TrimSpace(code) != "" {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Padding(0, 0, 8).Children(func() {
					if smallButton(c, btnSecondary, tx("预览 HTML")).Clicked() {
						go openReplyHTML(code)
					}
					ui.Text(c, tx("隔离运行页面脚本")).FontSize(12).TextColor(pal.subtle)
				})
			}
			markdown.DefaultCodeBlock(c, b)
			return
		}
		box := ui.Column(c).Key(fmt.Sprintf("figure:%d", b.Index)).MinWidth(0)
		state := blockState(s, box, "figure", b.Index, func() figureState { return figureState{} })
		if state.lang != b.Language || state.code != code {
			*state = figureState{lang: b.Language, code: code, fig: parseFigure(b.Language, code), selected: -1}
			if state.fig != nil {
				state.mode = state.fig.Type
				if state.mode != "flow" {
					state.selected = len(state.fig.Values) - 1
				}
			}
		}
		f := state.fig
		if f == nil {
			markdown.DefaultCodeBlock(c, b)
			return
		}
		box.Background(pal.card).Border(1, pal.hairline).Radius(radL).Clip().Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(8).Padding(12, 16, 8).Children(func() {
				glyph := figureIcon[state.mode]
				ui.Icon(c, glyph).Size(18, 18).TextColor(pal.running).Shrink(0)
				title := f.Title
				if title == "" {
					title = map[string]string{"bar": tx("柱状图"), "line": tx("折线图"), "pie": tx("饼图"), "flow": tx("流程图")}[state.mode]
				}
				panelTitle(c, title).Grow(1).Tooltip(title)
				if draft != nil && !state.source {
					if input := draft(); input != nil && iconButton(c, pal, icChat, tx("追问"), false).Clicked() {
						appendVisualDraft(input, state.question())
					}
				}
				label, ic := tx("查看源码"), icCode
				if state.source {
					label, ic = tx("查看图形"), icImage
				}
				if iconButton(c, pal, ic, label, false).Clicked() {
					state.source = !state.source
				}
			})
			if state.source {
				markdown.DefaultCodeBlock(c, b)
				return
			}
			if f.flow != nil {
				f.flow.draw(c, pal, &state.selected)
				return
			}
			ui.Column(c).Padding(0, 16, 16).MinWidth(0).Gap(8).Children(func() {
				state.header(c, pal)
				if state.mode == "pie" {
					state.pie(c, pal)
				} else {
					state.plot(c, pal)
				}
			})
		})
	}
	interactive := func(c *ui.Context, b *markdown.CodeBlockView) {
		if b.Open && !streaming || s.chatPrefs().PlainFigures {
			markdown.DefaultCodeBlock(c, b)
			return
		}
		s.openUI(c, pal, b, draft)
	}
	onPrompt := func(prompt string) {
		if draft == nil || strings.TrimSpace(prompt) == "" {
			return
		}
		if input := draft(); input != nil {
			appendVisualDraft(input, prompt)
		}
	}
	smartFull := func(c *ui.Context, b *markdown.CodeBlockView) {
		if b.Open && !streaming || s.chatPrefs().PlainFigures {
			markdown.DefaultCodeBlock(c, b)
			return
		}
		renderSmartUIBlock(c, pal, b, false, onPrompt)
	}
	smartChart := func(c *ui.Context, b *markdown.CodeBlockView) {
		if b.Open && !streaming || s.chatPrefs().PlainFigures {
			markdown.DefaultCodeBlock(c, b)
			return
		}
		renderSmartUIBlock(c, pal, b, true, onPrompt)
	}
	return map[string]func(*ui.Context, *markdown.CodeBlockView){
		"chart": render, "mermaid": render, "html": render,
		"openui": interactive, "openui-lang": interactive,
		"smartui": smartFull, "ui": smartFull, "widget": smartFull, "alcove-ui": smartFull,
		"alcove-chart": smartChart,
	}
}

// Keep the reply out of the application origin and the signed-in browser.
// Only the opaque-origin frame runs the user's explicitly opened example.
func previewDocument(code string) string {
	return "<!doctype html><meta charset=utf-8><meta http-equiv=\"Content-Security-Policy\" content=\"default-src 'none'; frame-src about:; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; form-action 'none'; base-uri 'none'\"><style>body{margin:0}iframe{display:block;border:0;width:100%;height:100vh}</style><iframe sandbox=\"allow-scripts\" referrerpolicy=\"no-referrer\" srcdoc=\"" + html.EscapeString(code) + "\"></iframe>"
}

func openReplyHTML(code string) {
	w := mygo.NewWindow(mygo.WindowOptions{Title: tx("HTML 预览 · Alcove"), Width: 900, Height: 680, Page: mygo.PageOptions{Untrusted: true, Session: mygo.NewEphemeralSession(), PinchZoom: true}})
	w.Page().OnWillNavigate(func(e *mygo.NavigateEvent) {
		if e.URL != "about:blank" {
			e.PreventDefault()
		}
	})
	w.Page().LoadHTML(previewDocument(code), "")
}
