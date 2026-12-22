package webnative

import (
	"context"
	_ "embed"
	"encoding/json"

	"github.com/egoist/mygo"
)

//go:embed body.js
var bodyScript string

func bodyCall(args ...any) string {
	data, _ := json.Marshal(args)
	return "return (" + bodyScript + ")(..." + string(data) + ")"
}

// KeepBodies has the document now in the page keep what it fetches, for
// ResponseBody. Each document needs telling. Where the web engine keeps
// bodies itself it does nothing.
func KeepBodies(ctx context.Context, v *mygo.WebView, on bool) error {
	if engineKeepsBodies {
		return nil
	}
	op := "start"
	if !on {
		op = "stop"
	}
	_, err := v.Page().EvalContext(ctx, bodyCall(op, MaxBody))
	return err
}

func bodyFromPage(ctx context.Context, v *mygo.WebView, r Request) (Body, error) {
	x, err := v.Page().EvalContext(ctx, bodyCall("read", MaxBody, r.Method, r.URL))
	if err != nil {
		return Body{}, err
	}
	m, _ := x.(map[string]any)
	if m == nil {
		return Body{}, ErrNoBody
	}
	text, isText := m["text"].(string)
	cut, _ := m["cut"].(bool)
	return clipBody(text, !isText, cut), nil
}

func clipBody(text string, binary, cut bool) Body {
	if len(text) > MaxBody {
		n := MaxBody
		for n > 0 && text[n]&0xC0 == 0x80 {
			n-- // not in the middle of a character
		}
		text, cut = text[:n], true
	}
	return Body{Text: text, Binary: binary, Truncated: cut}
}
