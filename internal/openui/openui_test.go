package openui

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"strings"
	"testing"
)

func TestLocalRenderer(t *testing.T) {
	r, err := gzip.NewReader(bytes.NewReader(runtime))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var parts []string
	if err = json.NewDecoder(r).Decode(&parts); err != nil {
		t.Fatal(err)
	}
	if len(parts) != 2 || !strings.Contains(parts[0], "__OpenUI") || !strings.Contains(parts[1], "--openui-") {
		t.Fatal("expected official renderer and styles")
	}
	doc := Document()
	if len(doc) > 2<<20 || strings.Contains(doc, "__RUNTIME_GZIP__") || !strings.Contains(doc, "connect-src 'none'") || strings.Contains(doc, "<script src=") {
		t.Fatal("document must be standalone and fit WebView2")
	}
}
