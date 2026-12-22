package webnative

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/browserctl"
)

// settle is how long the page gets to hear of input that was sent.
const settle = 700 * time.Millisecond

// why says, in the agent's result, why a command was a script's after all.
var why = map[string]string{
	"covered": "元素被其他内容挡住，改由脚本触发",
	"picker":  "真实点击会弹出系统窗口，改由脚本触发",
	"drag":    "可拖动的内容改由脚本触发，避免带动系统的拖放",
	"held":    "鼠标键是由脚本按下的，继续用脚本",
	"field":   "没有聚焦输入框，改由脚本输入",
	"key":     "这个按键没有对应的键位，改由脚本触发",
	"button":  "这个鼠标键改由脚本触发",
	"window":  "网页不在前台窗口，移动鼠标改由脚本触发",
	"none":    "这里发不出真实输入，改由脚本触发",
}

// Act runs a command of the mouse or the keyboard (browserctl.ByHand) as real
// input, and as a script's events where it cannot be. The result's "input"
// says which: "native" or "page", with a note. Nothing is done twice: once
// input was sent there is no going back to a script.
func Act(ctx context.Context, v *mygo.WebView, c browserctl.Command, approved string) (any, error) {
	page, asked := v.Page(), c
	byScript := func(reason string) (any, error) {
		out, err := browserctl.Run(ctx, page, asked, approved)
		if err != nil {
			return nil, err
		}
		return note(out, "page", why[reason]), nil
	}
	aim, err := browserctl.AimAt(ctx, page, c, approved)
	if err != nil {
		return nil, err
	}
	if !aim.Native {
		return byScript(aim.Why)
	}
	if aim.Skip {
		return map[string]any{"ok": true}, nil
	}
	if c.Op == "find" {
		c.Op, c.Button = aim.Op, "" // what is left to do needs no element
	}
	switch aim.Op {
	case "keypress":
		return pressKey(ctx, v, c, aim, byScript)
	case "type", "inserttext":
		return typeText(ctx, v, c, aim, byScript)
	}
	zoom := page.ZoomFactor()
	if zoom <= 0 {
		zoom = 1
	}
	if c.Button == "back" || c.Button == "forward" {
		return byScript("button")
	}
	events, last, count := mouseEvents(c, aim, zoom)
	patience := settle
	if aim.Frame {
		patience = 100 * time.Millisecond
	}
	if err := browserctl.Arm(ctx, page, last, count, patience); err != nil {
		return nil, err
	}
	if err := SendMouse(ctx, v, events...); err != nil {
		browserctl.Settled(context.WithoutCancel(ctx), page, 0)
		if err == ErrUnsupported {
			return byScript("none")
		}
		return nil, err
	}
	landed := browserctl.Settled(ctx, page, patience)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if last == "mousemove" && !landed.Seen && !aim.Frame {
		// WebKit keeps hovering from pages of a window that is not active.
		return byScript("window")
	}
	if aim.Op == "check" || aim.Op == "uncheck" {
		// The script sees that the box is as wanted, and sets it if not.
		if _, err := browserctl.Run(ctx, page, asked, approved); err != nil {
			return nil, err
		}
	}
	out := map[string]any{"ok": true}
	if c.X != nil {
		out["x"], out["y"] = *c.X, *c.Y
	}
	return result(out, landed, aim), nil
}

func note(value any, input, text string) any {
	out, ok := value.(map[string]any)
	if !ok {
		out = map[string]any{"value": value}
	}
	out["input"] = input
	if text != "" {
		out["inputNote"] = text
	}
	return out
}

func result(out map[string]any, l browserctl.Landed, a browserctl.Aim) any {
	text := ""
	switch {
	case l.File:
		text = "网页想打开文件选择窗口，已拦下；请用 browser_upload 选择文件"
	case !l.Seen && !a.Frame:
		text = "输入已经发出，但没有等到网页的反应，请确认结果"
	}
	return note(out, "native", text)
}

// mouseEvents are the events of a command, and the one the page hears last,
// with how often.
func mouseEvents(c browserctl.Command, a browserctl.Aim, zoom float64) (events []Mouse, last string, count int) {
	x, y := a.X*zoom, a.Y*zoom
	move := Mouse{Type: MouseMove, X: x, Y: y}
	press := func(clicks int) {
		events = append(events, Mouse{Type: MouseDown, X: x, Y: y, Button: c.Button, Clicks: clicks}, Mouse{Type: MouseUp, X: x, Y: y, Button: c.Button, Clicks: clicks})
	}
	switch a.Op {
	case "click", "check", "uncheck", "mouse_click":
		events = append(events, move)
		press(1)
		return events, "mouseup", 1
	case "dblclick":
		events = append(events, move)
		press(1)
		press(2)
		return events, "mouseup", 2
	case "mouse_down":
		return []Mouse{move, {Type: MouseDown, X: x, Y: y, Button: c.Button, Clicks: 1}}, "mousedown", 1
	case "mouse_up":
		return []Mouse{{Type: MouseUp, X: x, Y: y, Button: c.Button, Clicks: 1}}, "mouseup", 1
	case "mouse_wheel":
		w := Mouse{Type: MouseWheel, X: x, Y: y}
		if c.DX != nil {
			w.DX = *c.DX * zoom
		}
		if c.DY != nil {
			w.DY = *c.DY * zoom
		}
		return []Mouse{move, w}, "wheel", 1
	case "drag":
		tx, ty := a.ToX*zoom, a.ToY*zoom
		events = append(events, move, Mouse{Type: MouseDown, X: x, Y: y, Clicks: 1})
		for i := 1.0; i <= 8; i++ {
			events = append(events, Mouse{Type: MouseMove, X: x + (tx-x)*i/8, Y: y + (ty-y)*i/8})
		}
		return append(events, Mouse{Type: MouseUp, X: tx, Y: ty, Clicks: 1}), "mouseup", 1
	}
	return []Mouse{move}, "mousemove", 1
}

// parseKey reads a key as the browser tools name one: Enter, Control+a.
func parseKey(raw string) Key {
	parts := []string{raw}
	if raw != "+" {
		parts = strings.Split(raw, "+")
	}
	name := parts[len(parts)-1]
	if strings.HasSuffix(raw, "++") {
		name, parts = "+", parts[:len(parts)-1]
	}
	k := Key{Name: name}
	if full := map[string]string{"Space": " ", "Esc": "Escape", "Return": "Enter"}[name]; full != "" {
		k.Name = full
	}
	for _, m := range parts[:len(parts)-1] {
		switch m {
		case "Shift":
			k.Shift = true
		case "Control", "Ctrl":
			k.Ctrl = true
		case "Alt":
			k.Alt = true
		case "Meta", "Command":
			k.Super = true
		}
	}
	if k.Shift && len(k.Name) == 1 {
		k.Name = strings.ToUpper(k.Name)
	}
	return k
}

func pressKey(ctx context.Context, v *mygo.WebView, c browserctl.Command, aim browserctl.Aim, byScript func(string) (any, error)) (any, error) {
	k := parseKey(c.Key)
	if !CanSendKey(k) {
		return byScript("key")
	}
	page := v.Page()
	if err := browserctl.Arm(ctx, page, "keyup", 1, settle); err != nil {
		return nil, err
	}
	if err := SendKey(ctx, v, k); err != nil {
		browserctl.Settled(context.WithoutCancel(ctx), page, 0)
		if err == ErrUnsupported {
			return byScript("none")
		}
		return nil, err
	}
	patience := settle
	if aim.Frame {
		patience = 100 * time.Millisecond
	}
	landed := browserctl.Settled(ctx, page, patience)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if (k.Ctrl || k.Super) && strings.EqualFold(k.Name, "a") && landed.Seen && !landed.Prevented && !aim.Frame {
		// The application's menu does this for a person.
		_, _ = page.EvalContext(ctx, `(() => { const e = document.activeElement; e?.select ? e.select() : getSelection().selectAllChildren(e?.isContentEditable ? e : document.body) })()`)
	}
	return result(map[string]any{"ok": true}, landed, aim), nil
}

// pieces cuts text into what has keys and what has to be put in whole, such as
// Chinese.
func pieces(text string) (out []string, keys []bool) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	for _, ch := range text {
		key := ch == '\n' || ch == '\r' || ch == '\t' || ch < 0x80 && CanSendKey(Key{Name: string(ch)})
		if n := len(out); n > 0 && keys[n-1] == key {
			out[n-1] += string(ch)
			continue
		}
		out, keys = append(out, string(ch)), append(keys, key)
	}
	return out, keys
}

func typeText(ctx context.Context, v *mygo.WebView, c browserctl.Command, aim browserctl.Aim, byScript func(string) (any, error)) (any, error) {
	page := v.Page()
	var out []string
	var keys []bool
	if aim.Op == "inserttext" {
		out, keys = []string{c.Text}, []bool{false}
	} else {
		out, keys = pieces(c.Input)
	}
	landed := browserctl.Landed{Seen: true}
	sent := false
	for i, piece := range out {
		event, count := "input", 1
		if keys[i] {
			event, count = "keyup", len([]rune(piece))
		}
		if err := browserctl.Arm(ctx, page, event, count, settle+time.Duration(count)*30*time.Millisecond); err != nil {
			return nil, err
		}
		var err error
		if keys[i] {
			for _, ch := range piece {
				name := string(ch)
				switch ch {
				case '\n', '\r':
					name = "Enter"
				case '\t':
					name = "Tab"
				}
				if err = SendKey(ctx, v, Key{Name: name}); err != nil {
					break
				}
				sent = true
			}
		} else if err = InsertText(ctx, v, piece); err == nil {
			sent = true
		}
		if err != nil {
			browserctl.Settled(context.WithoutCancel(ctx), page, 0)
			if err == ErrUnsupported && !sent {
				return byScript("none")
			}
			return nil, err
		}
		patience := settle + time.Duration(count)*30*time.Millisecond
		if aim.Frame {
			patience = 100 * time.Millisecond
		}
		now := browserctl.Settled(ctx, page, patience)
		landed.Seen = landed.Seen && now.Seen
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return result(map[string]any{"ok": true}, landed, aim), nil
}
