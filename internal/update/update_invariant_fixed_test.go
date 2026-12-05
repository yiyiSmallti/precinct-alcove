package update

// 原反例测试（CEX-UPD-3），修复后转正：go test -run TestCex -v ./internal/update/
// （CEX-UPD-1、CEX-UPD-2 未修，仍在 update_invariant_cex_test.go。）

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// CEX-UPD-3：Mirror.Open 取 path.Base(url) 作文件名，只排除 ""、"."、"/"；
// 清单 URL 以 ".." 结尾时请求 Base + "/.."，多数 HTTP 服务器把它规范化成 Base 的上一级目录。
// 不变量：只从 Base 目录内取文件。影响低：取到的内容仍须通过签名校验。
func TestCexMirrorOpenDotDot(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = r.URL.EscapedPath() }))
	defer srv.Close()
	m, _ := NewMirror(srv.URL + "/base")
	if body, err := m.Open(context.Background(), "https://x/a/.."); err == nil {
		body.Close()
		t.Fatalf("Open(\"https://x/a/..\") requested %q, outside /base/", got)
	}
}
