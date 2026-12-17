package shell

import (
	"path/filepath"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/editorx"
)

type mdToolbarItem struct {
	label   string
	tooltip string
	action  editorx.MarkdownAction
}

var mdToolbarItems = []mdToolbarItem{
	{"H1", "一级标题", editorx.MDHeading1},
	{"H2", "二级标题", editorx.MDHeading2},
	{"H3", "三级标题", editorx.MDHeading3},
	{"粗体", "加粗选中文本", editorx.MDBold},
	{"斜体", "斜体选中文本", editorx.MDItalic},
	{"删除线", "添加删除线", editorx.MDStrike},
	{"代码", "行内代码", editorx.MDInlineCode},
	{"代码块", "插入代码块", editorx.MDCodeBlock},
	{"列表", "无序列表", editorx.MDUnordered},
	{"编号", "有序列表", editorx.MDOrdered},
	{"任务", "任务清单", editorx.MDTaskList},
	{"引用", "引用块", editorx.MDQuote},
	{"链接", "插入链接", editorx.MDLink},
	{"分隔线", "插入分隔线", editorx.MDHorizontal},
	{"表格", "插入表格", editorx.MDTable},
}

// markdownFormatToolbar renders the Markdown formatting action bar above the
// source editor.
func (s *Shell) markdownFormatToolbar(c *ui.Context, pal *palette, e *fileEdit) {
	ui.Row(c).Key("md-format-bar").Shrink(0).Padding(4, 12).Gap(4).AlignItems(ui.Center).Wrap().
		Background(pal.content).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		for _, item := range mdToolbarItems {
			if smallButton(c, btnGhost, item.label).Key("md-act:" + string(item.action)).Tooltip(item.tooltip).Clicked() {
				applyMarkdownToolbarAction(e, item.action)
			}
		}
	})
}

func applyMarkdownToolbarAction(e *fileEdit, action editorx.MarkdownAction) {
	if e == nil || e.buf == nil || e.st == nil {
		return
	}
	sel := e.st.Selection()
	start, end := sel.Start(), sel.End()
	src := e.buf.String()
	next, newStart, newEnd := editorx.ApplyMarkdownFormat(src, start, end, action)
	if next == src {
		return
	}
	e.buf.Edit(editor.Edit{Start: 0, End: len(src), Text: next})
	e.st.Select(newStart, newEnd)
	e.autofocus = true
}

// markdownPreviewPane renders the live side-by-side rendered Markdown preview.
func (s *Shell) markdownPreviewPane(c *ui.Context, pal *palette, fp *filePreviewState, e *fileEdit) {
	opts := &markdown.Options{
		Theme:     &markdown.Theme{Link: pal.link, CodeBlockBorder: pal.edge},
		LoadImage: markdown.FileImages(filepath.Dir(fp.path)),
		WrapCode:  true,
		OnLink: func(u string) {
			if web(u) && s.OpenPath != nil {
				go func() { _ = s.OpenPath(u) }()
			}
		},
	}
	ui.Column(c).Key("md-split-preview").Grow(1).Basis(0).MinWidth(0).MinHeight(0).
		Background(pal.content).BorderWidth(0, 0, 0, 1).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Shrink(0).Padding(4, 12).AlignItems(ui.Center).
			BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Background(pal.card).Children(func() {
			ui.Text(c, "实时预览").FontSize(11.5).FontWeight(600).TextColor(c.Theme().TextMuted)
		})
		ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(16, 20).Children(func() {
				markdown.View(c, e.buf.String(), opts)
			})
		})
	})
}
