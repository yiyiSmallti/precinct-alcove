package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/yiyiSmallti/precinct-alcove/internal/openui"
)

// EnableOpenUI creates isolated, temporary pages separate from browser tabs.
func (s *Shell) EnableOpenUI(win *mygo.Window) {
	s.NewOpenUI = openUIFactory(win)
}

func openUIFactory(win *mygo.Window) func() (*mygo.WebView, error) {
	return func() (*mygo.WebView, error) {
		return win.NewWebView(mygo.WebViewOptions{URL: "about:blank", Transparent: true, ScrollToContainer: true,
			Page: mygo.PageOptions{Untrusted: true, Session: mygo.NewEphemeralSession()}})
	}
}

// Accept native OpenUI responses as well as mixed Markdown with fenced blocks.
func openUIMessage(text string, streaming bool) string {
	raw := strings.TrimSpace(text)
	if !strings.HasPrefix(raw, "root") || strings.Contains(raw, "~~~") {
		return text
	}
	name, expr, ok := strings.Cut(raw, "=")
	if !ok || strings.TrimSpace(name) != "root" || !strings.HasPrefix(strings.TrimSpace(expr), "Card(") {
		return text
	}
	end := "\n~~~"
	if streaming {
		end = ""
	}
	return "~~~openui\n" + raw + end
}

type openUIInput struct {
	Code      string `json:"code"`
	Streaming bool   `json:"streaming"`
	Dark      bool   `json:"dark"`
	Writable  bool   `json:"writable"`
}

// Every code block owns its own renderer and transient form state. No
// conversation, credential, filesystem or generic RPC is exposed to the page.
type openUIBlock struct {
	owner                              *deskWindow
	view                               *mygo.WebView
	draft                              func() *string
	input, sent                        openUIInput
	ready, busy, drain, source, failed bool
	height                             float32
	state                              json.RawMessage
	link                               string
}

type openUIEvent struct {
	Ready, Failed      bool
	Height             int
	State, Draft, Link string
}

func (b *openUIBlock) accept(e openUIEvent) {
	if e.Failed {
		b.failed = true
		return
	}
	if e.Ready {
		b.ready = true
	}
	if e.Height > 0 {
		b.height = float32(min(16384, max(56, e.Height+4)))
	}
	if e.State != "" && len(e.State) <= 256<<10 && strings.HasPrefix(e.State, "{") && json.Valid([]byte(e.State)) {
		b.state = json.RawMessage(e.State)
	}
	if b.input.Streaming || b.source || b.failed {
		return
	}
	if e.Link != "" && len(e.Link) <= 4096 {
		if u, err := url.Parse(e.Link); err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil {
			b.link = u.String()
		}
	}
	if e.Draft != "" && len(e.Draft) <= 64<<10 && b.input.Writable && b.draft != nil {
		if input := b.draft(); input != nil {
			appendVisualDraft(input, e.Draft)
		}
	}
}

// Only one evaluation may be outstanding. A fast stream replaces the pending
// snapshot; the final closing fence always re-enables form interactions.
func (b *openUIBlock) pump(s *Shell) {
	v := b.view
	if v == nil || b.busy || b.failed {
		return
	}
	var script string
	drain := b.drain
	if drain {
		b.drain = false
		script = "window.alcoveDrain()"
	} else if b.ready && b.input != b.sent {
		payload := struct {
			openUIInput
			State json.RawMessage `json:"state,omitempty"`
		}{openUIInput: b.input}
		if b.sent.Code == "" {
			payload.State = b.state
		}
		data, err := json.Marshal(payload)
		if err != nil {
			b.failed = true
			return
		}
		script = "window.alcoveRender(" + string(data) + ")"
		b.sent = b.input
	} else {
		return
	}
	b.busy = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		result, err := v.Page().EvalContext(ctx, script)
		var events []openUIEvent
		if err == nil && drain {
			data, _ := result.(string)
			err = json.Unmarshal([]byte(data), &events)
		}
		s.post(func() {
			if b.view != v {
				return
			}
			b.busy = false
			if err != nil {
				b.failed = true
				return
			}
			for _, e := range events {
				b.accept(e)
			}
			b.pump(s)
		})
	}()
}

func (b *openUIBlock) mount(s *Shell) {
	b.owner = s.deskFrame
	create := s.openUIFactory()
	v, err := create()
	if err != nil || v == nil {
		b.failed = true
		return
	}
	b.view = v
	b.sent = openUIInput{}
	b.ready, b.busy, b.drain = false, false, false
	p := v.Page()
	p.OnWillNavigate(func(e *mygo.NavigateEvent) {
		if e.URL != "about:blank" {
			e.PreventDefault()
		}
	})
	p.SetWindowOpenHandler(func(mygo.WindowOpenRequest) *mygo.WindowOptions { return nil })
	p.OnPageTitleUpdated(func(e *mygo.TitleEvent) {
		if strings.HasPrefix(e.Title, "alcove-openui-") {
			s.post(func() {
				if b.view == v {
					b.drain = true
					b.pump(s)
				}
			})
		}
	})
	failed := func() {
		s.post(func() {
			if b.view == v {
				b.failed = true
			}
		})
	}
	p.OnRenderProcessGone(func(string) { failed() })
	p.OnDidFailLoad(func(*mygo.LoadError) { failed() })
	time.AfterFunc(12*time.Second, func() {
		s.post(func() {
			if b.view == v && !b.ready {
				b.failed = true
			}
		})
	})
	p.LoadHTML(openui.Document(), "")
}

// Drop native pages when their card scrolls away or its conversation closes.
// The small snapshot stays with the keyed markdown element, not the WebView.
func (s *Shell) releaseOpenUI() {
	s.sweepOpenUI(s.deskFrame, false)
}

func (s *Shell) openUIFactory() func() (*mygo.WebView, error) {
	if w := s.deskFrame; w != nil {
		return w.newOpenUI
	}
	return s.NewOpenUI
}

func (s *Shell) sweepOpenUI(owner *deskWindow, closing bool) {
	for b, used := range s.openUIViews {
		if b.owner != owner {
			continue
		}
		if used && !closing {
			s.openUIViews[b] = false
		} else {
			delete(s.openUIViews, b)
			v := b.view
			b.view = nil
			if v != nil {
				v.Destroy()
			}
		}
	}
}

func (s *Shell) openUI(c *ui.Context, pal *palette, cb *markdown.CodeBlockView, draft func() *string) {
	code := cb.Code()
	if s.openUIFactory() == nil || len(code) > 256<<10 || strings.TrimSpace(code) == "" {
		markdown.DefaultCodeBlock(c, cb)
		return
	}
	box := ui.Column(c).Key(fmt.Sprintf("openui:%d", cb.Index)).MinWidth(0).Background(pal.card).Border(1, pal.hairline).Radius(radL).Clip()
	b := blockState(s, box, "openui", cb.Index, func() openUIBlock { c.AnimationFrame(); return openUIBlock{height: 180} })
	if b.input.Code != "" && b.input.Code != code && !(b.input.Streaming && strings.HasPrefix(code, strings.TrimRight(b.input.Code, "\n"))) {
		// A replacement message cannot inherit another form's values.
		if b.view != nil {
			delete(s.openUIViews, b)
			b.view.Destroy()
		}
		*b = openUIBlock{height: 180}
	}
	b.input = openUIInput{code, cb.Open, c.Theme().Dark, draft != nil && draft() != nil}
	b.draft = draft
	box.Children(func() {
		ui.Row(c).Gap(8).Padding(8, 12).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icBranch).Size(16, 16).TextColor(pal.running)
			ui.Text(c, "OpenUI").FontSize(13).FontWeight(600).Grow(1)
			if b.failed {
				ui.Text(c, tx("加载失败")).FontSize(12).TextColor(pal.subtle)
				if smallButton(c, btnGhost, tx("重试")).Clicked() {
					b.failed = false
					b.source = false
				}
			} else {
				if cb.Open {
					ui.Text(c, tx("生成中")).FontSize(12).TextColor(pal.subtle)
				}
				label, ic := tx("查看源码"), icCode
				if b.source {
					label, ic = tx("查看界面"), icImage
				}
				if iconButton(c, pal, ic, label, false).Clicked() {
					b.source = !b.source
				}
			}
		})
		if b.source || b.failed {
			markdown.DefaultCodeBlock(c, cb)
			return
		}
		if b.link != "" {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(8, 12).Children(func() {
				ui.Text(c, b.link).MinWidth(0).Grow(1).SingleLine().Ellipsis("…").Tooltip(b.link).FontSize(12)
				if smallButton(c, btnSecondary, tx("打开链接")).Clicked() {
					_ = mygo.Shell.OpenExternal(b.link)
					b.link = ""
				}
				if smallButton(c, btnGhost, tx("取消")).Clicked() {
					b.link = ""
				}
			})
		}
		if !box.InView() {
			ui.Box(c).Height(b.height)
			return
		}
		if b.view == nil {
			b.mount(s)
		}
		if b.view == nil {
			c.AnimationFrame()
			return
		}
		if s.openUIViews == nil {
			s.openUIViews = make(map[*openUIBlock]bool)
		}
		s.openUIViews[b] = true
		b.pump(s)
		ui.WebView(c, b.view).Height(b.height).AlignSelf(ui.Stretch)
	})
}
