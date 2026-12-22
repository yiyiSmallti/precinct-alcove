package development

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/pkg"
)

// A package whose sidecar, MCP server or avatar was left out cannot start:
// packing says so for every system, and installing for this one.
func TestExtensionMissingFiles(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "src")
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0700); err != nil {
			t.Fatal(err)
		}
	}
	env := pkg.Env{GOOS: "darwin", AlcoveVersion: "1.0.0"}
	out := filepath.Join(base, "p.tgz")
	write("package.json", `{"name":"tool","version":"1.0.0","alcove":{"protocol":1,"host":"*","profiles":["personal"],"sidecar":{"darwin":"bin/mac","windows":"bin/win.exe"}}}`)
	write("bin/mac", "x")
	_, err := Pack(dir, out, env)
	if err == nil || !strings.Contains(err.Error(), "bin/win.exe") || strings.Contains(err.Error(), "bin/mac") {
		t.Fatal("packed without a declared file:", err)
	}
	if _, err := os.Stat(out); err == nil {
		t.Fatal("the failed package was left behind")
	}
	write("bin/win.exe", "x")
	if _, err := Pack(dir, out, env); err != nil {
		t.Fatal(err)
	}
	if _, err := Validate(out, env); err != nil {
		t.Fatal(err)
	}
	h := &host.Host{GOOS: "linux", Dir: filepath.Join(base, "plugins"), AlcoveVersion: "1.0.0", AllowUnsigned: true}
	for goos, ok := range map[string]bool{"darwin": true, "windows": true} {
		h.GOOS = goos
		plan, err := h.Prepare(context.Background(), out)
		if err != nil || plan.OK() != ok {
			t.Fatalf("%s: %+v %v", goos, plan, err)
		}
		h.Discard(plan)
	}
}
