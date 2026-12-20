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
		{"find", `{"locator":"role","value":"button","action":"click","name":"Go"}`, true},
		{"find", `{"locator":"label","value":"Name","action":"fill"}`, false},
		{"find", `{"locator":"css","value":"a","action":"click"}`, false},
		{"mouse_click", `{"x":0,"y":0}`, true},
		{"mouse_click", `{"x":1}`, false},
		{"mouse_click", `{"x":1,"y":1,"button":"back"}`, false},
		{"mouse_down", `{}`, true},
		{"mouse_down", `{"x":1}`, false},
		{"click", `{"selector":"a","expectUrl":"https://a.test"}`, true},
		{"click", `{"selector":"a","expectUrl":"a.test"}`, false},
		{"snapshot", `{"expectUrl":"https://a.test"}`, false},
		{"download", `{"selector":"a"}`, false},
		{"eval", `{"expression":"1+1"}`, true},
		{"eval", `{"expression":"` + strings.Repeat("x", maxReviewed+1) + `"}`, false},
		{"goto", `{"url":"javascript:alert(1)"}`, false},
		{"click", `{"selector":"a","aim":true}`, false},
		{"clipboard_read", `{}`, true},
		{"clipboard_write", `{}`, false},
		{"clipboard_write", `{"text":"` + strings.Repeat("x", maxClipboard+1) + `"}`, false},
		{"tab_label", `{"label":"后台","page":"web"}`, true},
		{"tab_label", `{"label":"a\nb"}`, false},
		{"tab_label", `{"label":"` + strings.Repeat("字", 41) + `"}`, false},
		{"dialog", `{"action":"accept","text":"hi"}`, true},
		{"dialog", `{"action":"click"}`, false},
		{"viewport", `{}`, true},
		{"viewport", `{"width":375,"height":667}`, true},
		{"viewport", `{"width":375}`, false},
		{"viewport", `{"width":99,"height":667}`, false},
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

func TestBrowserEval(t *testing.T) {
	thrown := 0
	page := evalFunc(func(_ context.Context, code string) (any, error) {
		// Whatever runs checks in the same turn that the page is still the
		// one it was reviewed for.
		if !strings.Contains(code, "location.href") || !strings.Contains(code, `["https://a.test/"]`) {
			t.Errorf("no address checked in %s", code)
		}
		switch {
		case strings.Contains(code, "(\n1+1\n)"):
			return 2.0, nil
		case strings.Contains(code, "(\nlet n"):
			return nil, errors.New("SyntaxError: Unexpected token")
		case strings.HasSuffix(code, "\nlet n = 3; return n"):
			return 3.0, nil
		case strings.Contains(code, "JSON.parse"):
			thrown++
			return nil, errors.New("mygo: javascript error: SyntaxError")
		}
		return strings.Repeat("x", maxResult), nil
	})
	if _, err := Run(t.Context(), page, Command{Op: "eval", Expression: "1+1"}, ""); err == nil {
		t.Fatal("ran without approval")
	}
	v, err := Run(t.Context(), page, Command{Op: "eval", Expression: "1+1"}, "https://a.test/")
	if err != nil || v.(map[string]any)["result"] != 2.0 {
		t.Fatalf("%v %v", v, err)
	}
	if _, err := Run(t.Context(), page, Command{Op: "eval", Expression: "big"}, "https://a.test/"); err == nil {
		t.Fatal("oversized result")
	}
	v, err = Run(t.Context(), page, Command{Op: "eval", Expression: "let n = 3; return n"}, "https://a.test/")
	if err != nil || v.(map[string]any)["result"] != 3.0 {
		t.Fatalf("statements: %v %v", v, err)
	}
	if _, err := Run(t.Context(), page, Command{Op: "eval", Expression: "JSON.parse('')"}, "https://a.test/"); err == nil || thrown != 1 {
		t.Fatalf("a script that threw ran %d times: %v", thrown, err)
	}
}

func TestSameURL(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		same bool
	}{
		{"https://a.test/", "https://A.test", true}, {"https://a.test/x", "https://a.test/x/", false},
		{"https://a.test/?q=1", "https://a.test/?q=2", false}, {"https://a.test/#a", "https://a.test/", false},
		{"about:blank", "about:blank", true},
	} {
		if SameURL(tc.a, tc.b) != tc.same {
			t.Errorf("%s %s", tc.a, tc.b)
		}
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
