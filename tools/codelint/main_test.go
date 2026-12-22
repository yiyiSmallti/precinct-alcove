package main

import (
	"strings"
	"testing"
)

func rules(t *testing.T, name, src string) string {
	t.Helper()
	fs, err := checkFile(name, []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, f := range fs {
		out = append(out, f.rule)
	}
	return strings.Join(out, " ")
}

func TestRules(t *testing.T) {
	for _, c := range []struct{ what, file, src, want string }{
		{"write then rename", "internal/app/a.go", "package a\nfunc f() { os.WriteFile(tmp, b, 0o600); os.Rename(tmp, p) }", "atomic-write"},
		{"write, rename something else", "internal/app/a.go", "package a\nfunc f() { os.WriteFile(p, b, 0o600); os.Rename(old, q) }", ""},
		{"core imports the window", "internal/core/x/a.go", "package x\nimport _ \"" + modulePrefix + "internal/shell\"", "core-layer"},
		{"core imports below an upper package", "internal/core/x/a.go", "package x\nimport _ \"" + modulePrefix + "internal/mesh/auth\"", "core-layer"},
		{"core imports core", "internal/core/x/a.go", "package x\nimport _ \"" + modulePrefix + "internal/core/fsutil\"", ""},
		{"the window imports the app", "internal/shell/a.go", "package x\nimport _ \"" + modulePrefix + "internal/app\"", ""},
		{"bare sleep", "cmd/a/a.go", "package a\nfunc f() {\n\ttime.Sleep(1)\n}", "sleep"},
		{"reason on the line", "cmd/a/a.go", "package a\nfunc f() {\n\ttime.Sleep(1) // sleep: the device has no ready signal\n}", ""},
		{"reason above", "cmd/a/a.go", "package a\nfunc f() {\n\t// sleep: the device has no ready signal\n\ttime.Sleep(1)\n}", ""},
		{"empty reason", "cmd/a/a.go", "package a\nfunc f() {\n\ttime.Sleep(1) // sleep:\n}", "sleep"},
		{"a reason covers one line", "cmd/a/a.go", "package a\nfunc f() {\n\ttime.Sleep(1) // sleep: why\n\ttime.Sleep(1)\n}", "sleep"},
	} {
		if got := rules(t, c.file, c.src); got != c.want {
			t.Errorf("%s: got %q, want %q", c.what, got, c.want)
		}
	}
}

func TestAllowlist(t *testing.T) {
	s := finding{file: "a.go", line: 3, rule: "sleep", text: "time.Sleep(1)"}
	allow := parseAllowlist(allowlist([]finding{s}))
	if got := apply([]finding{s}, allow); len(got) != 0 {
		t.Errorf("a listed sleep is reported: %v", got)
	}
	if got := apply([]finding{s, s}, allow); len(got) != 1 || got[0].rule != "sleep" {
		t.Errorf("a copied sleep: %v", got)
	}
	if got := apply(nil, allow); len(got) != 1 || got[0].rule != "sleep-stale" {
		t.Errorf("a removed sleep: %v", got)
	}
}
