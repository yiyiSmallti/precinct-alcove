package catalog

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// TestProp_MaxIsWidestOverBareID: for a model of a catalog route, Max is
// the largest chat window any provider file states for the same bare model
// id ("openai/gpt-x" and "gpt-x" are one model), however the route or the
// caller writes the id, and never below the route's own window. Covers
// fbf3a80 (a namespaced id was looked up as is, so OpenRouter's models never
// found the wider window of the same model elsewhere).
func TestProp_MaxIsWidestOverBareID(t *testing.T) {
	root := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		dir, err := os.MkdirTemp(root, "c")
		if err != nil {
			t.Fatal(err)
		}
		bare := rapid.SampledFrom([]string{"gpt-x", "claude-y", "glm-z"})
		vendor := rapid.SampledFrom([]string{"", "openai/", "anthropic/", "z-ai/"})
		type ent struct {
			id, typ string
			window  int
		}
		files := map[string][]ent{}
		for _, route := range []string{"openrouter", "openai", "vercel"} {
			for i, n := 0, rapid.IntRange(1, 3).Draw(t, "models"); i < n; i++ {
				files[route] = append(files[route], ent{vendor.Draw(t, "vendor") + bare.Draw(t, "bare"), rapid.SampledFrom([]string{"", "chat", "embedding"}).Draw(t, "type"), rapid.IntRange(1, 8).Draw(t, "k") * 65536})
			}
			apis := map[string]map[string]any{"api": {}}
			for i, e := range files[route] {
				apis["api"][fmt.Sprintf("m%d:%s", i, e.id)] = map[string]any{"id": e.id, "type": e.typ, "contextWindow": e.window}
			}
			b, _ := json.Marshal(apis)
			os.WriteFile(filepath.Join(dir, route+".json"), b, 0o644)
		}
		c := &Catalog{Dir: dir}
		route := rapid.SampledFrom([]string{"openrouter", "openai", "vercel"}).Draw(t, "route")
		e := rapid.SampledFrom(files[route]).Draw(t, "model")
		if e.typ == "embedding" {
			return
		}
		strip := func(id string) string { return id[strings.LastIndex(id, "/")+1:] }
		want := 0
		for _, es := range files {
			for _, o := range es {
				if strip(o.id) == strip(e.id) && o.typ != "embedding" {
					want = max(want, o.window)
				}
			}
		}
		m, ok := c.Lookup(route, e.id)
		if !ok {
			t.Fatalf("%s %q not found", route, e.id)
		}
		// Several entries of one route may share an id; Context is one of them.
		if m.Max != max(m.Context, want) || m.Max < m.Context {
			t.Fatalf("Lookup(%s, %q): Context %d, Max %d; widest window for %q is %d (files %+v)", route, e.id, m.Context, m.Max, strip(e.id), want, files)
		}
	})
}
