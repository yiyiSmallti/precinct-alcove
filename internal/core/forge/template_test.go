package forge

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestTemplate(t *testing.T) {
	dir := t.TempDir()
	if b, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatal(err, string(b))
	}
	if got, err := Template(context.Background(), dir); err != nil || got != "" {
		t.Fatal(got, err)
	}
	if err := os.Mkdir(filepath.Join(dir, ".github"), 0o700); err != nil {
		t.Fatal(err)
	}
	at := filepath.Join(dir, ".github", "PULL_REQUEST_TEMPLATE.md")
	if err := os.WriteFile(at, []byte("## 说明\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := Template(context.Background(), filepath.Join(dir, ".github")); err != nil || got != "## 说明" {
		t.Fatal(got, err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	// A link is not followed out of the repository.
	secret := filepath.Join(t.TempDir(), "secret")
	os.WriteFile(secret, []byte("secret"), 0o600)
	os.Remove(at)
	if err := os.Symlink(secret, at); err != nil {
		t.Fatal(err)
	}
	if got, _ := Template(context.Background(), dir); got != "" {
		t.Fatal(got)
	}
}
