package shell

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/browserctl"
)

func TestBrowserTakeoverAcrossTabs(t *testing.T) {
	s, _ := newShell(t)
	v := taskPage(t, s, t.TempDir())
	ws := v.ws.ID
	s.mu.Lock()
	tab := &browserTab{title: "second", url: "https://example.test"}
	s.browsers[ws] = &browserTab{}
	s.extraWeb = map[string]*browserTab{ws + "|web:2": tab, "another|web:3": {held: true}}
	v.homeSide.tab(sideTab{kind: tabBrowser, id: "web:2"})
	s.mu.Unlock()
	call := func(op string) (any, error) { return s.ControlBrowser(t.Context(), ws, browserctl.Command{Op: op}) }
	x, err := call("tab_list")
	if err != nil || len(x.([]controlledTab)) != 2 || !x.([]controlledTab)[1].Current {
		t.Fatalf("%v %v", x, err)
	}
	s.mu.Lock()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s.browserQueues[ws].stop = cancel
	s.holdBrowser(ws, tab, true)
	s.mu.Unlock()
	if ctx.Err() == nil {
		t.Fatal("in-flight operation not canceled")
	}
	for _, op := range []string{"tab_create", "tab_close", "tab_list", "screenshot", "wait", "click", "cookie_get", "network"} {
		if _, err := call(op); !errors.Is(err, errHeld) {
			t.Errorf("%s: %v", op, err)
		}
	}
	s.mu.Lock()
	s.holdBrowser(ws, s.browsers[ws], false)
	s.mu.Unlock()
	x, err = call("tab_current")
	if err != nil || x.(controlledTab).Page != "web:2" {
		t.Fatalf("after handback %v %v", x, err)
	}
}

func TestBrowserCookieScope(t *testing.T) {
	for _, tc := range []struct {
		domain, url string
		valid       bool
	}{
		{"", "", true}, {".example.com", "", true}, {".com", "", false}, {"example.net", "", false},
		{"", "https://a.example.com/path", true}, {"", "https://evil.test", false}, {"", "http://a.example.com", false},
	} {
		_, _, err := browserCookieScope("https://a.example.com/", browserctl.Command{Domain: tc.domain, URL: tc.url})
		if (err == nil) != tc.valid {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}

func TestBrowserImageCSSPixels(t *testing.T) {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 80, 60))); err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"png", "jpeg"} {
		data, mime, err := browserImage(b.Bytes(), 40, 30, format)
		if err != nil {
			t.Fatal(err)
		}
		cfg, kind, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || mime != "image/"+format || kind != format || cfg.Width != 40 || cfg.Height != 30 {
			t.Fatalf("%s %v %v", mime, cfg, err)
		}
	}
}
