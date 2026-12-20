package shell

import (
	"bytes"
	"errors"
	"image"
	_ "image/gif" // DecodeConfig
	_ "image/jpeg"
	_ "image/png"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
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
			label := tx(item.label)
			if item.action == editorx.MDQuote {
				label = txAs("引用", "quote")
			}
			if smallButton(c, btnGhost, label).Key("md-act:" + string(item.action)).Tooltip(tx(item.tooltip)).Clicked() {
				applyMarkdownToolbarAction(e, item.action)
			}
		}
	})
}

// applyMarkdownToolbarAction formats the source being edited: the file's, or
// in the live view the block's, which a click on a button there edits first
// when none is.
func applyMarkdownToolbarAction(e *fileEdit, action editorx.MarkdownAction) {
	if !e.liveOn() {
		applyMarkdownTo(e.buf, e.st, action)
		e.autofocus = true
		return
	}
	a := e.mdLive.act
	if a == nil {
		return
	}
	applyMarkdownTo(a.buf, a.st, action)
	a.focus = true
}

// maxLiveMarkdown is the largest text rendered again at every key.
const maxLiveMarkdown = 256 << 10

// mdPreview is a Markdown edit's rendering beside it.
type mdPreview struct {
	opts *markdown.Options
	at   uint64
	text string
}

// markdownOptions renders text anyone may have written: links open outside,
// pictures come from root alone, and HTML shows as its source.
func (s *Shell) markdownOptions(pal *palette, root, dir string) *markdown.Options {
	return &markdown.Options{
		Theme:     &markdown.Theme{Link: pal.link, CodeBlockBorder: pal.edge},
		LoadImage: imagesWithin(root, dir),
		WrapCode:  true,
		OnLink: func(u string) {
			if isWebPage(u) && s.linkRoutes() {
				s.followLink(nil, u)
			} else if web(u) && s.OpenPath != nil {
				go func() { _ = s.OpenPath(u) }()
			}
		},
	}
}

// maxPictureBytes and maxPicturePixels bound a picture before it is decoded.
const (
	maxPictureBytes  = 20 << 20
	maxPicturePixels = 50_000_000
)

// imagesWithin loads the pictures of a document in dir, as long as they are
// in root once links are followed.
func imagesWithin(root, dir string) func(string) (ui.ImageSource, error) {
	return func(u string) (ui.ImageSource, error) {
		if strings.Contains(u, "://") || strings.HasPrefix(u, "data:") {
			return nil, errors.New("只显示工作区里的图片")
		}
		if p, err := url.PathUnescape(u); err == nil {
			u = p
		}
		u = filepath.FromSlash(u)
		if !filepath.IsAbs(u) {
			u = filepath.Join(dir, u)
		}
		path, err := filepath.EvalSymlinks(u)
		if err != nil {
			return nil, err
		}
		if real, err := filepath.EvalSymlinks(root); err != nil || !editorx.Within(real, path) {
			return nil, errors.New("只显示工作区里的图片")
		}
		data, err := readUpTo(path, maxPictureBytes)
		if err != nil {
			return nil, err
		}
		return decodePicture(data)
	}
}

// decodePicture decodes a picture of a size that fits in memory.
func decodePicture(data []byte) (ui.ImageSource, error) {
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil && cfg.Width*cfg.Height > maxPicturePixels {
		return nil, errors.New("图片太大")
	}
	return ui.DecodeImage(data)
}

// markdownPreviewPane renders the live side-by-side rendered Markdown preview.
func (s *Shell) markdownPreviewPane(c *ui.Context, pal *palette, fp *filePreviewState, e *fileEdit) {
	if e.mdView == nil {
		e.mdView = &mdPreview{opts: s.markdownOptions(pal, e.root, filepath.Dir(fp.path))}
	}
	md := e.mdView
	md.opts.Theme = &markdown.Theme{Link: pal.link, CodeBlockBorder: pal.edge}
	md.opts.Block = s.linkHookFor(md.opts)
	big := e.buf.Len() > maxLiveMarkdown
	if at := e.buf.Version() + 1; md.at != at && !big {
		md.at, md.text = at, e.buf.String()
	}
	side := ui.Column(c).Key("md-split-preview").Grow(1).Basis(0).MinWidth(0).MinHeight(0)
	if e.tight {
		side.BorderWidth(1, 0, 0, 0)
	} else {
		side.BorderWidth(0, 0, 0, 1)
	}
	side.Background(pal.content).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Shrink(0).Padding(4, 12).AlignItems(ui.Center).
			BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Background(pal.card).Children(func() {
			ui.Text(c, tx("实时预览")).FontSize(11.5).FontWeight(600).TextColor(c.Theme().TextMuted)
		})
		if big {
			ui.Text(c, tx("文件较大，不做实时预览；点「完成」看渲染结果")).FontSize(12).TextColor(c.Theme().TextMuted).Padding(16, 20)
			return
		}
		ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(16, 20).Children(func() {
				markdown.View(c, md.text, md.opts)
			})
		})
	})
}
