package shell

// 浏览器标签：页面还没起来时也要有地址栏和细进度条，不能只剩「正在打开…」四个
// 字。(queue-r5-layout 6)

import (
	"testing"
)

// TestBrowserTabOpeningShowsItsToolbar: a browser tab whose page is still
// being made shows the address bar it will fill and the bar under it, not
// the four words alone.
func TestBrowserTabOpeningShowsItsToolbar(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	st := s.sideOf(v)
	st.tab(sideTab{kind: tabBrowser, id: "1"})
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("网址") {
		t.Fatalf("the opening tab has no address bar; texts: %v", tt.Texts())
	}
	// The bar takes the row's width, not the width of four words.
	if r, ok := tt.Find("网址"); !ok || r.W < 120 {
		t.Fatalf("the address bar shows %v wide", r)
	}
	if !tt.HasText("正在打开页面") {
		t.Fatalf("the pane says nothing about opening; texts: %v", tt.Texts())
	}
}
