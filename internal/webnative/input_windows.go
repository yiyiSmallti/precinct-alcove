package webnative

import (
	"context"

	"github.com/egoist/mygo"
)

// Input goes through the DevTools protocol: the page gets it as the user's,
// and neither the window nor the system's pointer knows.

var buttonBits = map[string]int{"left": 1, "right": 2, "middle": 4, "back": 8, "forward": 16}

func sendMouse(ctx context.Context, v *mygo.WebView, events []Mouse) error {
	focusPage(ctx, v)
	for _, e := range events {
		p := map[string]any{"x": e.X, "y": e.Y}
		run := ctx
		h := pageOf(v)
		if h == nil {
			return ErrUnsupported
		}
		switch e.Type {
		case MouseWheel:
			p["type"], p["deltaX"], p["deltaY"] = "mouseWheel", e.DX, e.DY
		case MouseDown, MouseUp:
			button := e.Button
			if button == "" {
				button = "left"
			}
			p["button"], p["clickCount"] = button, max(e.Clicks, 1)
			p["type"] = "mousePressed"
			h.buttons |= buttonBits[button]
			if e.Type == MouseUp {
				p["type"] = "mouseReleased"
				h.buttons &^= buttonBits[button]
				run = context.WithoutCancel(ctx) // a button never stays down
			}
		default:
			p["type"], p["button"] = "mouseMoved", "none"
			for name, bit := range buttonBits {
				if h.buttons&bit != 0 {
					p["button"] = name
				}
			}
		}
		p["buttons"] = h.buttons
		if e.Type == MouseUp {
			// Sent, but not waited for past the caller's patience: the page
			// may be in a dialog this very click opened.
			done := make(chan error, 1)
			go func() { _, err := devTools(run, v, "Input.dispatchMouseEvent", p); done <- err }()
			select {
			case err := <-done:
				if err != nil {
					return err
				}
			case <-ctx.Done():
				return ctx.Err()
			}
			continue
		}
		if _, err := devTools(run, v, "Input.dispatchMouseEvent", p); err != nil && ctx.Err() == nil {
			return err
		}
	}
	return ctx.Err()
}

// focusPage has the page act as the focused one while it is worked on, with
// the window's keyboard left where it is.
func focusPage(ctx context.Context, v *mygo.WebView) {
	if h := pageOf(v); h != nil && !h.focused {
		_, err := devTools(ctx, v, "Emulation.setFocusEmulationEnabled", map[string]any{"enabled": true})
		h.focused = err == nil
	}
}

func endInput(v *mygo.WebView) {
	if h := pageOf(v); h != nil && h.focused {
		h.focused = false
		go func() {
			_, _ = devTools(context.Background(), v, "Emulation.setFocusEmulationEnabled", map[string]any{"enabled": false})
		}()
	}
}

func sendKey(ctx context.Context, v *mygo.WebView, k Key) error {
	code, ok := keyOf(k.Name)
	if !ok {
		return ErrUnsupported
	}
	focusPage(ctx, v)
	mods := 0
	for _, m := range []struct {
		on  bool
		bit int
	}{{k.Alt, 1}, {k.Ctrl, 2}, {k.Super, 4}, {k.Shift || code.shift, 8}} {
		if m.on {
			mods |= m.bit
		}
	}
	p := map[string]any{"type": "rawKeyDown", "modifiers": mods, "key": k.Name, "code": code.code, "windowsVirtualKeyCode": code.win, "nativeVirtualKeyCode": code.win}
	if code.text != "" && !k.Ctrl && !k.Alt && !k.Super {
		p["type"], p["text"], p["unmodifiedText"] = "keyDown", code.text, code.text
	}
	if _, err := devTools(ctx, v, "Input.dispatchKeyEvent", p); err != nil {
		return err
	}
	delete(p, "text")
	delete(p, "unmodifiedText")
	p["type"] = "keyUp"
	_, err := devTools(context.WithoutCancel(ctx), v, "Input.dispatchKeyEvent", p)
	return err
}

func insertText(ctx context.Context, v *mygo.WebView, text string) error {
	focusPage(ctx, v)
	_, err := devTools(ctx, v, "Input.insertText", map[string]any{"text": text})
	return err
}
