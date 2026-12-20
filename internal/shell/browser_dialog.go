package shell

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/browserctl"
	"github.com/yiyiSmallti/precinct-alcove/internal/webnative"
)

// A page's alert(), confirm() or prompt() stops its scripts until someone
// answers. While the Agent works in the page, it is the one to: the dialog
// shows as a bar over the page, which the user can answer as well. With the
// page in the user's hands dialogs show as they always do.

// dialogBox holds the dialog a page waits on. Its lock is its own: dialogs
// open on the UI thread, which may not wait for s.mu.
type dialogBox struct {
	mu     sync.Mutex
	open   *webnative.Dialog
	opened chan struct{} // closed and replaced as one opens
	text   string        // the user's answer to a prompt, under s.mu
	textOf *webnative.Dialog
}

func (b *dialogBox) now() *webnative.Dialog {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.open
}

// next is closed when another dialog opens.
func (b *dialogBox) next() <-chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.opened == nil {
		b.opened = make(chan struct{})
	}
	return b.opened
}

func (b *dialogBox) set(d *webnative.Dialog) {
	b.mu.Lock()
	old := b.open
	b.open = d
	if d != nil && b.opened != nil {
		close(b.opened)
		b.opened = nil
	}
	b.mu.Unlock()
	if old != nil && d != nil {
		old.Answer(false, "") // its document is gone
	}
}

// answer ends the dialog d, unless it is over already.
func (b *dialogBox) answer(d *webnative.Dialog, accept bool, text string) bool {
	b.mu.Lock()
	if d == nil || b.open != d {
		b.mu.Unlock()
		return false
	}
	b.open = nil
	b.mu.Unlock()
	d.Answer(accept, text)
	return true
}

// drop ends the dialog of a document that goes.
func (b *dialogBox) drop() { b.answer(b.now(), false, "") }

func (s *Shell) wireDialogs(tab *browserTab) {
	_ = webnative.OnDialog(tab.view, func(d *webnative.Dialog) bool { return s.pageDialog(tab, d) }, func() {
		tab.dialog.set(nil)
		s.post(func() {})
	})
}

// pageDialog takes a dialog for the Agent, on the UI thread.
func (s *Shell) pageDialog(tab *browserTab, d *webnative.Dialog) bool {
	if _, agents := tab.downloads.agents(time.Now()); !agents {
		return false
	}
	tab.dialog.set(d)
	s.post(func() {})
	return true
}

func dialogInfo(d *webnative.Dialog) map[string]any {
	out := map[string]any{"kind": d.Kind, "message": clip(d.Message, 2000)}
	if d.Kind == "prompt" {
		out["default"] = clip(d.Default, 2000)
	}
	return out
}

const dialogNote = "网页弹出了提示，正在等待应答，请用 browser_dialog 处理"

// heeding runs a command that a dialog of the page may stop.
func (t *browserTab) heeding(ctx context.Context, run func(context.Context) (any, error)) (any, error) {
	if t.dialog.now() != nil {
		return nil, errors.New(dialogNote)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	opened := t.dialog.next()
	type result struct {
		value any
		err   error
	}
	done := make(chan result, 1)
	go func() {
		value, err := run(ctx)
		done <- result{value, err}
	}()
	select {
	case r := <-done:
		// It may have opened as the command ended.
		if d := t.dialog.now(); d != nil && r.err == nil {
			out, ok := r.value.(map[string]any)
			if !ok {
				out = map[string]any{"value": r.value}
			}
			out["dialog"], out["note"] = dialogInfo(d), dialogNote
			return out, nil
		}
		return r.value, r.err
	case <-opened:
	}
	d := t.dialog.now()
	if d == nil { // answered by the user meanwhile
		r := <-done
		return r.value, r.err
	}
	return map[string]any{"dialog": dialogInfo(d), "note": dialogNote}, nil
}

func (t *browserTab) answerDialog(ctx context.Context, c browserctl.Command) (any, error) {
	d := t.dialog.now()
	if c.Action == "status" {
		if d == nil {
			return map[string]any{"open": false}, nil
		}
		return map[string]any{"open": true, "dialog": dialogInfo(d)}, nil
	}
	text := c.Text
	opened := t.dialog.next()
	if !t.dialog.answer(d, c.Action == "accept", text) {
		return nil, errors.New("网页现在没有要应答的提示")
	}
	out := map[string]any{"ok": true}
	select {
	case <-ctx.Done():
	case <-time.After(browserSettle):
	case <-opened:
		if d := t.dialog.now(); d != nil {
			out["dialog"], out["note"] = dialogInfo(d), dialogNote
		}
	}
	return out, nil
}

// dialogBar shows the dialog over the page, where the web view does not by
// itself.
func (s *Shell) dialogBar(c *ui.Context, pal *palette, t *browserTab) {
	d := t.dialog.now()
	if d == nil || webnative.DialogsShow {
		return
	}
	b := &t.dialog
	if b.textOf != d {
		b.textOf, b.text = d, d.Default
	}
	ui.Column(c).Key("web-dialog").Shrink(0).Padding(8, 12).Gap(8).Background(pal.hover).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Text(c, tx("网页提示")).FontSize(12).TextColor(c.Theme().TextMuted)
		ui.Scroll(c).MaxHeight(120).Children(func() { ui.Text(c, d.Message).FontSize(13).Selectable() })
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			accept := false
			if d.Kind == "prompt" {
				accept = textField(c, pal, &b.text, btnS, true).Label(tx("网页提示")).Grow(1).MinWidth(0).Submitted()
			} else {
				ui.Spacer(c)
			}
			if d.Kind != "alert" && smallButton(c, btnSecondary, tx("取消")).Clicked() {
				go b.answer(d, false, "")
			}
			if smallButton(c, btnPrimary, tx("确定")).Clicked() || accept {
				go b.answer(d, true, b.text)
			}
		})
	})
}
