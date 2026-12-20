package main

import (
	"path/filepath"
	"testing"
)

func TestExtensionCommands(t *testing.T) {
	base := t.TempDir()
	dir, tgz := filepath.Join(base, "example"), filepath.Join(base, "example.tgz")
	for _, args := range [][]string{{"create", dir, "demo"}, {"validate", dir}, {"pack", dir, tgz}, {"validate", tgz}} {
		if err := run(args); err != nil {
			t.Fatal(args, err)
		}
	}
	if err := run([]string{"pack", dir, filepath.Join(dir, "out.tgz")}); err == nil {
		t.Fatal("recursive package")
	}
}
