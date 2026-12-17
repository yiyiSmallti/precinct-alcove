package shell

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/browserctl"
	"github.com/yiyiSmallti/precinct-alcove/internal/webnative"
)

// What the Agent does in a page through the web view itself: the mouse and
// the keyboard, the size of the page, the name of its tab, the clipboard.

// handSpan is when real input of the Agent's reached a page. The page cannot
// tell it from the user's, so the host remembers.
type handSpan struct{ from, to time.Time }

// handSlack is for what reaches the page a little after it was sent.
const handSlack = 300 * time.Millisecond

func (g *downloadGuard) hand() (done func()) {
	from := time.Now()
	g.mu.Lock()
	g.hands = append(g.hands, handSpan{from: from})
	g.hands = g.hands[max(0, len(g.hands)-40):]
	g.mu.Unlock()
	return func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		for i := range g.hands {
			if g.hands[i].from.Equal(from) {
				g.hands[i].to = time.Now()
			}
		}
	}
}

// agentsHand reports whether a touch of the page at that time may have been
// the Agent's.
func (g *downloadGuard) agentsHand(at time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, h := range g.hands {
		if !at.Before(h.from.Truncate(time.Millisecond)) && (h.to.IsZero() || at.Before(h.to.Add(handSlack))) {
			return true
		}
	}
	return false
}

// byHand runs a command of the mouse or the keyboard.
func byHand(ctx context.Context, tab *browserTab, c browserctl.Command, approved string) (any, error) {
	defer tab.downloads.hand()()
	return webnative.Act(ctx, tab.view, c, approved)
}

// name is what the tab of a page says.
func (t *browserTab) name() string { return cmp.Or(t.label, t.title) }

// labeled is the tab of list named label, "" when there is none.
func labeled(list []controlledTab, label string) string {
	for _, t := range list {
		if t.Label != "" && strings.EqualFold(t.Label, label) {
			return t.Page
		}
	}
	return ""
}

func (s *Shell) labelTab(ws, id, label string) (any, error) {
	defer s.post(func() {}) // once the lock is let go
	s.mu.Lock()
	defer s.mu.Unlock()
	tab := s.webTabOf(ws, id)
	if tab == nil {
		return nil, errNoBrowser
	}
	label = strings.TrimSpace(label)
	for _, other := range s.agentBrowserIDs(ws) {
		if t := s.webTabOf(ws, other); other != id && label != "" && strings.EqualFold(t.label, label) {
			return nil, errors.New("另一个标签页已经用了这个名字")
		}
	}
	tab.label = label
	return map[string]string{"page": id, "label": label}, nil
}

// sizePage gives the page a size of its own, or the pane's back, and waits
// for the page to have it.
func (s *Shell) sizePage(ctx context.Context, tab *browserTab, c browserctl.Command) (any, error) {
	w, h := 0, 0
	if c.Width != nil {
		w, h = *c.Width, *c.Height
	}
	s.now(func() { tab.width, tab.height = w, h })
	var got struct{ Width, Height int }
	zoom := tab.view.Page().ZoomFactor()
	if zoom <= 0 {
		zoom = 1
	}
	for i := 0; i < 15; i++ {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
		if err := evalInto(ctx, tab.view.Page(), `({Width:innerWidth,Height:innerHeight})`, &got); err != nil {
			return nil, err
		}
		if w != 0 && near(got.Width, float64(w)/zoom) && near(got.Height, float64(h)/zoom) || w == 0 && i >= 2 {
			return map[string]any{"width": got.Width, "height": got.Height}, nil
		}
	}
	return map[string]any{"width": got.Width, "height": got.Height, "note": "尺寸已记下，网页显示出来后才会生效。请用 tab_switch 切到它"}, nil
}

func near(a int, b float64) bool { d := float64(a) - b; return d > -2 && d < 2 }

// clipboard asks the user each time: what they copied may be a secret, and
// what they copied is lost when it is replaced.
func (s *Shell) clipboard(ctx context.Context, c browserctl.Command) (any, error) {
	opts := mygo.MessageOptions{Type: mygo.MessageWarning, Title: tx("Agent 操作浏览器"),
		Message: tx("允许 Agent 读取剪贴板里的文字？其中可能有密码等隐私内容。"),
		Buttons: []string{tx("允许一次"), tx("取消")}, DefaultButton: 1, CancelButton: 1}
	if c.Op == "clipboard_write" {
		opts.Message = fmt.Sprintf(tx("允许 Agent 把下面的文字放进剪贴板？原有内容会被替换。共 %d 个字"), len([]rune(c.Text)))
		opts.Detail = clip(c.Text, 1000)
	}
	ok := false
	if s.askUser != nil {
		ok = s.askUser(opts)
	} else {
		r, err := mygo.Dialog.Message(opts)
		ok = err == nil && r.Button == 0
	}
	if !ok || ctx.Err() != nil {
		return nil, errors.New("操作已取消")
	}
	if c.Op == "clipboard_write" {
		write := s.writeClip
		if write == nil {
			write = mygo.Clipboard.WriteText
		}
		write(c.Text)
		return map[string]bool{"ok": true}, nil
	}
	read := s.readClip
	if read == nil {
		read = mygo.Clipboard.ReadText
	}
	text := read()
	const limit = 64 << 10
	if cut := len(text) > limit; cut {
		return map[string]any{"text": strings.ToValidUTF8(text[:limit], ""), "truncated": true}, nil
	}
	return map[string]any{"text": text}, nil
}
