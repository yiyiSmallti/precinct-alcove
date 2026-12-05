//go:build invariants_cex

package update

// 反例测试：go test -tags invariants_cex -run TestCex -v ./internal/update/

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

// CEX-UPD-1：降级/回滚。mygo 用清单里未签名的 version 字段决定“有更新”
// （updater.go:200 Compare(m.Version, current) > 0），签名只覆盖归档的 SHA-256
// （updater.go:349-391 download → update.Verify），version 与归档内容之间没有绑定，
// 解包后也不核对版本。于是更新源（更新源设置指向的镜像，或其被攻破的主机）把一份
// 早先正式签名的旧版归档（清单的 previous 字段本来就公开列出它们）标成 99.0.0，
// Check 报告“有新版本 99.0.0”，Install 验签通过并装上旧版。
// 包注释承诺 “a mirror can serve updates but not change them”。
// 这里走真实代码：update.Mirror → mygo.checkUpdate → mygo.download（go:linkname）。
func TestCexMirrorCanDowngrade(t *testing.T) {
	seed := make([]byte, 32)
	seed[0] = 42
	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)
	key := base64.StdEncoding.EncodeToString(pub)

	old := []byte("alcove 0.0.9 release archive (officially signed, known vulnerable)")
	sum := sha256.Sum256(old)
	signature := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, sum[:]))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/update-linux-amd64.json":
			json.NewEncoder(w).Encode(map[string]any{
				"version": "99.0.0", "url": "https://example.invalid/alcove-0.0.9.tar.gz",
				"size": len(old), "signature": signature,
			})
		case "/alcove-0.0.9.tar.gz":
			w.Write(old)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	m, err := NewMirror(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	m.Target = "linux-amd64"

	up, err := mygoCheckUpdate(context.Background(), m, key, "0.2.0", false)
	if err != nil || up == nil {
		t.Fatalf("check: %v %v", up, err)
	}
	dst := filepath.Join(t.TempDir(), "update.tar.gz")
	err = mygoDownload(context.Background(), m.Open, "https://example.invalid/alcove-0.0.9.tar.gz", int64(len(old)), signature, pub, dst, nil)
	if err == nil {
		t.Fatalf("running 0.2.0: Check offered %q and Install's download verified the archive of 0.0.9 — a downgrade the signature does not prevent", up.Version)
	}
}

// CEX-UPD-2：Compare 把超出 int 的数字段当“单词”按字典序比较，
// 1.0.100000000000000000000 被判为早于 1.0.99999999999999999999。
// 在 TestInvCompareIsTotalPreorder 证明的域（每段 ≤5 字符）之外；仍是全预序，但不是数值序。
func TestCexCompareHugeNumbers(t *testing.T) {
	if c := mygoCompare("1.0.100000000000000000000", "1.0.99999999999999999999"); c <= 0 {
		t.Fatalf("Compare(1.0.1e20, 1.0.99999999999999999999) = %d, want > 0", c)
	}
}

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
