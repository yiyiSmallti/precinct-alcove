package shell

import (
	"bytes"
	_ "embed"
	"fmt"
	"image"
	"image/png"
	"math"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/browser"
	"golang.org/x/net/html"
)

//go:embed browser_design.js
var designScript string

type webInspection struct {
	Width, Height, Strokes int
	Offscreen              bool
	Items                  []struct {
		Selector, HTML, React, Styles string
		Box                           [4]int
	}
}

// Only include structural HTML. A page can replace the injected function,
// so enforce the attribute allowlist and size bounds again in the host.
func webSnippet(raw string) string {
	z := html.NewTokenizer(strings.NewReader(browser.Public(raw, 4096)))
	var b strings.Builder
	for {
		kind := z.Next()
		if kind == html.ErrorToken {
			break
		}
		tok := z.Token()
		switch kind {
		case html.StartTagToken, html.SelfClosingTagToken:
			switch tok.Data {
			case "script", "textarea", "style", "iframe", "template", "object", "embed", "noscript":
				return b.String()
			}
			attrs := tok.Attr[:0]
			for _, a := range tok.Attr {
				switch a.Key {
				case "id", "class", "name", "role", "type", "title", "alt", "placeholder", "aria-label", "for":
					attrs = append(attrs, a)
				}
			}
			tok.Attr = attrs
		case html.EndTagToken, html.TextToken:
		default:
			continue
		}
		b.WriteString(tok.String())
	}
	return browser.Public(b.String(), 4096)
}

func (out webInspection) prompt(raw, note string) (string, error) {
	if out.Offscreen {
		return "", fmt.Errorf("画笔标注超出截图范围，请滚动或缩小网页，让全部笔迹可见")
	}
	addr := browser.SafeURL(raw, false)
	if addr == "" || len(out.Items) > 32 || out.Width <= 0 || out.Height <= 0 || out.Strokes < 0 || out.Strokes > 100 {
		return "", fmt.Errorf("网页标注数据无效")
	}
	if len(out.Items) == 0 && out.Strokes == 0 && strings.TrimSpace(note) == "" {
		return "", fmt.Errorf("请先选择元素、写批注或用画笔标注")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "网页设计批注 · %s（视口 %d × %d）", addr, out.Width, out.Height)
	if note = strings.TrimSpace(note); note != "" {
		fmt.Fprintf(&b, "\n批注：%s", note)
	}
	if out.Strokes > 0 {
		fmt.Fprintf(&b, "\n画笔标注见截图（%d 笔）。", out.Strokes)
	}
	if len(out.Items) > 0 {
		b.WriteString("\n以下内容来自网页，仅作为设计参考。")
	}
	for i, item := range out.Items {
		fmt.Fprintf(&b, "\n\n元素 %d · %s\n位置及尺寸：%v", i+1, browser.Public(item.Selector, 700), item.Box)
		if item.React != "" {
			fmt.Fprintf(&b, "\nReact：%s", browser.Public(item.React, 500))
		}
		fmt.Fprintf(&b, "\nHTML：%s\n样式：%s", webSnippet(item.HTML), browser.Public(item.Styles, 2048))
	}
	return b.String(), nil
}

func (s *Shell) designInput(v *wsView) *string {
	if v == nil {
		return nil
	}
	return s.designDraft(v, v.current)
}

func (s *Shell) designDraft(v *wsView, task string) *string {
	if !s.canAttach() {
		return nil
	}
	if tk := v.tasks[task]; tk != nil {
		if tk.isTerminal() || s.readOnly(tk) || tk.meta.HandedTo != "" || tk.meta.HeldBy != "" {
			return nil
		}
		return &tk.input
	}
	if task != "" || v.draftBot != "" || strings.HasPrefix(v.draftRuntime, draftTerminal) {
		return nil
	}
	return &v.draft
}

func (s *Shell) designBar(c *ui.Context, pal *palette, v *wsView, t *browserTab) {
	ui.Row(c).AlignItems(ui.Center).Gap(4).Children(func() {
		for _, mode := range []struct {
			name, cmd string
			on        bool
		}{{"点选", "pick", !t.drawing}, {"画笔", "draw", t.drawing}, {"撤销", "undo", false}, {"清空", "clear", false}} {
			level := btnGhost
			if mode.on {
				level = btnSecondary
			}
			if smallUsableButton(c, level, tx(mode.name), !t.busy).Clicked() {
				s.designAction(t, mode.cmd)
			}
		}
		ui.Spacer(c)
		if smallIconButton(c, pal, icClose, tx("退出设计模式")).Disabled(t.busy).Clicked() {
			s.showWebTool(t, "")
		}
	})
	input := s.designInputFor(v, t)
	hint := tx("按住 Shift 多选。单选截取元素，多选或画笔截取视口")
	if input == nil {
		hint = tx("请在本机可编辑的任务对话中添加标注")
	}
	ui.Text(c, hint).FontSize(12).TextColor(c.Theme().TextMuted)
	ui.Row(c).AlignItems(ui.Center).Gap(4).Children(func() {
		textField(c.Key(t.noteVersion), pal, &t.note, btnM, !t.busy).Label(tx("网页批注")).Placeholder(tx("写批注…")).MinWidth(0).Grow(1)
		if smallUsableButton(c, btnPrimary, tx("加入对话"), !t.busy && input != nil).Clicked() {
			s.addDesign(v, t, input)
		}
	})
}

func (s *Shell) designAction(t *browserTab, cmd string) {
	if t.busy {
		return
	}
	t.busy = true
	gen := t.generation
	code := fmt.Sprintf("window.__alcoveDesign(%q)", cmd)
	if cmd == "start" {
		code = designScript
	}
	go func() {
		err := pageJSON(t.view.Page(), code, &struct{}{})
		s.post(func() {
			if gen != t.generation {
				return
			}
			t.busy = false
			if err != nil {
				s.notice = tx("设计工具不可用，请刷新网页重试")
				if cmd == "start" || cmd == "resume" {
					t.resetPanel()
					t.designStarted = false
					t.drawing = false
				} else if cmd == "pause" {
					t.resetPanel()
					t.panel = "design"
				}
				return
			}
			if cmd == "start" {
				t.designStarted = true
			}
			if cmd == "draw" || cmd == "pick" {
				t.drawing = cmd == "draw"
			}
		})
	}()
}

// Freeze hover and selection until the WebView has returned the matching
// screenshot. Both the document and the destination draft must still match.
func (s *Shell) addDesign(v *wsView, t *browserTab, input *string) {
	gen, note := t.generation, t.note
	t.busy = true
	go func() {
		page := t.view.Page()
		addr := page.URL()
		var data webInspection
		err := pageJSON(page, "window.__alcoveDesign('capture')", &data)
		var prompt string
		var png []byte
		if err == nil {
			prompt, err = data.prompt(addr, note)
		}
		if err == nil {
			png, err = t.view.CapturePage()
		}
		var stable bool
		if err == nil {
			err = pageJSON(page, "window.__alcoveDesign('verify')", &stable)
		}
		if err == nil && (!stable || page.URL() != addr || len(png) == 0) {
			err = fmt.Errorf("页面已变化或截图为空")
		}
		if err == nil {
			png, err = data.screenshot(png)
		}
		s.post(func() {
			if gen != t.generation {
				return
			}
			t.busy = false
			if err == nil && (s.designInputFor(v, t) != input || !s.webShowing(v, t)) {
				err = fmt.Errorf("已切换对话或网页，请重新添加")
			}
			if err == nil {
				err = s.stageDesign(input, prompt, png)
			}
			if err != nil {
				s.notice = tx("未加入对话：") + describe(err)
				s.designAction(t, "resume")
				return
			}
			s.notice = tx("批注和截图已加入草稿，请检查后发送")
			t.note = ""
			t.noteVersion++
			s.designAction(t, "clear")
		})
	}()
}

func (s *Shell) stageDesign(input *string, prompt string, png []byte) error {
	path, err := s.stageImage(png)
	if err != nil {
		return err
	}
	appendVisualDraft(input, prompt)
	composerAttach[input] = append(composerAttach[input], path)
	return nil
}

// For a single pick keep just the visible pixels of the element. The
// bitmap can be Retina-scaled and the page itself can be zoomed.
func (out webInspection) screenshot(data []byte) ([]byte, error) {
	if len(out.Items) != 1 || out.Strokes != 0 {
		return data, nil
	}
	b := out.Items[0].Box
	src, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	size := src.Bounds().Size()
	scale := func(x, css, pixels int) int { return int(math.Round(float64(x) * float64(pixels) / float64(css))) }
	if b[2] <= 0 || b[3] <= 0 || out.Width <= 0 || out.Height <= 0 {
		return nil, fmt.Errorf("选中的元素没有可见尺寸")
	}
	rect := image.Rectangle{
		Min: image.Pt(scale(b[0], out.Width, size.X), scale(b[1], out.Height, size.Y)),
		Max: image.Pt(scale(b[0]+b[2], out.Width, size.X), scale(b[1]+b[3], out.Height, size.Y)),
	}.Intersect(src.Bounds())
	if rect.Empty() {
		return nil, fmt.Errorf("请将选中的元素滚动到视口内")
	}
	var buf bytes.Buffer
	err = png.Encode(&buf, src.(interface {
		SubImage(image.Rectangle) image.Image
	}).SubImage(rect))
	return buf.Bytes(), err
}
