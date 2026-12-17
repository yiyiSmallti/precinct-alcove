package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHostUpdate(t *testing.T) {
	dir := t.TempDir()
	exe, src := filepath.Join(dir, "host"), filepath.Join(dir, "next")
	for path, content := range map[string]string{exe: "before", src: "after"} {
		if err := os.WriteFile(path, []byte(content), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := updateHost(exe, src, strings.Repeat("0", 64)); err == nil {
		t.Fatal("accepted digest mismatch")
	}
	if err := updateHost(exe, src, fmt.Sprintf("%x", sha256.Sum256([]byte("after")))); err == nil {
		t.Fatal("accepted a non-executable")
	}
	if err := replaceHost(exe, src); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(exe + ".bak-*")
	if len(files) != 1 {
		t.Fatal(files)
	}
	old, _ := os.ReadFile(files[0])
	newFile, _ := os.ReadFile(exe)
	if string(old) != "before" || string(newFile) != "after" {
		t.Fatal(string(old), string(newFile))
	}
	if err := hostCommand([]string{"--host", "revoke", "peer"}); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatal("unconfirmed revoke", err)
	}
}
