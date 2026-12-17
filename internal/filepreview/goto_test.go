package filepreview

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPagesGoToALine(t *testing.T) {
	if LineFragment(0) != "" || LineFragment(42) != "#L42" {
		t.Error(LineFragment(0), LineFragment(42))
	}
	srv, err := New()
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	dir := t.TempDir()
	for name, has := range map[string]string{"a.go": `id="codeBody"`, "a.md": `id="btnRaw"`, "a.json": "rawEl.source = raw", "a.csv": `id="btnRaw"`, "a.html": `id="btnSrc"`} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		resp, err := http.Get(srv.URL(p, false) + LineFragment(2))
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if !strings.Contains(string(b), has) || !strings.Contains(string(b), gotoJS) {
			t.Errorf("%s cannot go to a line", name)
		}
	}
}
