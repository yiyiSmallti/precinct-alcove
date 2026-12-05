package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/quick"
)

// INV-UPD-3：更新源只接受 https（http 仅限本机）；Mirror.Open 无论清单写什么 URL，
// 都只请求 Base 目录下的单个文件名（不含 "/"，也不跟清单去别的主机）。
// 例外：恰为 ".." 的文件名会请求 Base/..（CEX-UPD-3）。
func TestInvMirrorStaysUnderBase(t *testing.T) {
	for _, bad := range []string{"http://example.com/r", "ftp://x/r", "file:///etc", "//x/r", "", "https://"} {
		if _, err := NewMirror(bad); err == nil {
			t.Errorf("NewMirror(%q) accepted", bad)
		}
	}
	for _, good := range []string{"https://example.com/r/", "http://127.0.0.1:1/r", "http://localhost/r"} {
		if _, err := NewMirror(good); err != nil {
			t.Errorf("NewMirror(%q): %v", good, err)
		}
	}
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.EscapedPath())
	}))
	defer srv.Close()
	m, err := NewMirror(srv.URL + "/base")
	if err != nil {
		t.Fatal(err)
	}
	f := func(u string) bool {
		got = nil
		body, err := m.Open(context.Background(), u)
		if err != nil {
			return len(got) == 0 || ok(got[0])
		}
		body.Close()
		return len(got) == 1 && ok(got[0])
	}
	for _, u := range []string{"https://evil.example/x/../../etc/passwd", "../../x", "a/%2e%2e/%2e%2e/b", "/", "x?y=/../z", "https://h/%2F..%2Fsecret"} {
		if !f(u) {
			t.Errorf("Open(%q) requested %v", u, got)
		}
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 3000}); err != nil {
		t.Fatal(err)
	}
}

func ok(p string) bool {
	rest, found := strings.CutPrefix(p, "/base/")
	return found && rest != "" && rest != "." && rest != ".." && !strings.Contains(rest, "/")
}
