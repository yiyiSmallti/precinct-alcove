package screen

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Runs the helper's own checks, on a pasteboard of their own, and compiles
// the helper as installer/stage-runtime.sh does. It is not started.
func TestScreenSwiftHelper(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles Swift")
	}
	swiftc, err := exec.LookPath("swiftc")
	if err != nil {
		t.Skip("swiftc absent")
	}
	src := filepath.Join("..", "..", "macos-helper", "alcove-screen-helper")
	arch := map[string]string{"amd64": "x86_64", "arm64": "arm64"}[runtime.GOARCH]
	build := func(name string, args ...string) string {
		bin := filepath.Join(t.TempDir(), name)
		args = append([]string{"-target", arch + "-apple-macos13.0", "-o", bin}, args...)
		if out, err := exec.CommandContext(t.Context(), swiftc, args...).CombinedOutput(); err != nil {
			t.Fatalf("compile: %v\n%s", err, out)
		}
		return bin
	}
	all, err := filepath.Glob(filepath.Join(src, "*.swift"))
	if err != nil {
		t.Fatal(err)
	}
	build("helper", all...)
	for _, name := range []string{"Clipboard", "Geometry"} {
		bin := build(name, "-D", "SCREEN_"+strings.ToUpper(name)+"_TEST", "-parse-as-library", filepath.Join(src, name+".swift"), filepath.Join(src, name+"Tests.swift"))
		if out, err := exec.CommandContext(t.Context(), bin).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
	}
}
