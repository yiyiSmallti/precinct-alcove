package browserctl

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBrowserCommands(t *testing.T) {
	seen := map[string]bool{}
	for _, spec := range Tools() {
		name := spec["name"].(string)
		if seen[name] {
			t.Fatalf("duplicate %s", name)
		}
		seen[name] = true
	}
	for _, tc := range []struct {
		op, raw string
		valid   bool
	}{
		{"fill", `{"element":"@e1","value":""}`, true},
		{"fill", `{"element":"@e1"}`, false},
		{"click", `{"element":"@e1","selector":"a"}`, false},
		{"click", `{"selector":"//button","page":"web:2"}`, true},
		{"wait", `{"selector":"#x","state":"hidden","timeout":2}`, true},
		{"wait", `{"timeout":-1}`, false},
		{"tab_create", `{"url":"file:///etc/passwd"}`, false},
		{"tab_switch", `{"page":"web","index":1}`, false},
		{"snapshot", `{"depth":0,"delta":true}`, true},
		{"snapshot", `{"delta":true,"full":true}`, false},
		{"upload", `{"element":"e1","files":["doc"],"root":"/"}`, false},
		{"get", `{"what":"attr","name":"href","selector":"a"}`, true},
		{"cookie_get", `{"workspaceId":"other"}`, false},
		{"storage_local_clear", `{"foo":true}`, false},
		{"goto", `{"url":"javascript:alert(1)"}`, false},
		{"goto", `{"url":"https://example.test"}`, true},
	} {
		if !seen["browser_"+tc.op] {
			t.Errorf("missing %s", tc.op)
		}
		c, err := Parse("browser_"+tc.op, json.RawMessage(tc.raw))
		if (err == nil) != tc.valid || err == nil && c.Op != tc.op {
			t.Errorf("%s %s: %v", tc.op, tc.raw, err)
		}
	}
}

type evalFunc func(context.Context, string) (any, error)

func (f evalFunc) EvalContext(ctx context.Context, s string) (any, error) { return f(ctx, s) }

func TestBrowserWait(t *testing.T) {
	n := 0
	page := evalFunc(func(ctx context.Context, script string) (any, error) { n++; return n > 1, nil })
	c := Command{Op: "wait", Text: "ready"}
	if _, err := Run(t.Context(), page, c, ""); err != nil || n != 2 {
		t.Fatalf("poll %d: %v", n, err)
	}
	ms := 5
	c.Timeout = &ms
	n = 0
	if _, err := Run(t.Context(), page, c, ""); err == nil || !strings.Contains(err.Error(), "超时") {
		t.Fatalf("timeout: %v", err)
	}
	c.Text = ""
	n = 0
	if _, err := Run(t.Context(), page, c, ""); err != nil || n != 0 {
		t.Fatalf("pause polled %d: %v", n, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	c.Selector = "a"
	_, err := Run(ctx, evalFunc(func(context.Context, string) (any, error) { cancel(); return false, nil }), c, "")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
}

func TestBrowserUpload(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "test.txt")
	if err := os.WriteFile(path, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	c := Command{Op: "upload", Root: root, Files: []string{path}, Selector: "input"}
	var code string
	page := evalFunc(func(_ context.Context, s string) (any, error) { code = s; return true, nil })
	if _, err := Run(t.Context(), page, c, ""); err == nil {
		t.Fatal("no approval")
	}
	if _, err := Run(t.Context(), page, c, "https://local.test/"); err != nil || !strings.Contains(code, "aGVsbG8=") || strings.Contains(code, root) {
		t.Fatalf("upload leaked path or missed contents: %v", err)
	}
	other := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(other, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{other, "../secret", "."} {
		if _, err := readFiles(root, []string{f}); err == nil {
			t.Error(f)
		}
	}
	if os.Symlink(other, filepath.Join(root, "outside")) == nil {
		if _, err := readFiles(root, []string{"outside"}); err == nil {
			t.Error("escaped through symlink")
		}
	}
}
