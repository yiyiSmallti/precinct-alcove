package main

import (
	"archive/tar"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/hostlink"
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
	if err := swapFiles([][2]string{{src, exe}}); err != nil {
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

func writePackage(t *testing.T, path string, files ...tar.Header) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz := gzip.NewWriter(f)
	w := tar.NewWriter(gz)
	for _, h := range files {
		body := "new " + h.Name
		if h.Typeflag != tar.TypeReg {
			body = ""
		}
		h.Mode, h.Size = 0755, int64(len(body))
		if err := w.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(w.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
}

func TestHostReleaseUpdate(t *testing.T) {
	name := "alcove-host-9.9.9-" + runtime.GOOS + "-" + runtime.GOARCH + ".tar.gz"
	www, dir := t.TempDir(), t.TempDir()
	writePackage(t, filepath.Join(www, name),
		tar.Header{Name: "alcove", Typeflag: tar.TypeReg},
		tar.Header{Name: "runtime/", Typeflag: tar.TypeDir},
		tar.Header{Name: "runtime/index/bin.js", Typeflag: tar.TypeReg})
	pkg, _ := os.ReadFile(filepath.Join(www, name))
	sum := fmt.Sprintf("%x", sha256.Sum256(pkg))
	os.WriteFile(filepath.Join(www, "SHA256SUMS"), []byte(sum+"  "+name+"\n"), 0600)
	pub, key, _ := ed25519.GenerateKey(nil)
	os.WriteFile(filepath.Join(www, name+".sig"), []byte(hostlink.SignAsset(key, hostlink.Asset{Name: name, Sum: sum})), 0600)
	srv := httptest.NewServer(http.FileServer(http.Dir(www)))
	defer srv.Close()
	exe := filepath.Join(dir, "alcove")
	os.WriteFile(exe, []byte("old"), 0700)
	os.Mkdir(filepath.Join(dir, "runtime"), 0700)
	os.WriteFile(filepath.Join(dir, "runtime", "stale"), nil, 0600)
	read := func(p string) string { b, _ := os.ReadFile(filepath.Join(dir, p)); return string(b) }
	restarts := 0
	update := func(yes bool, check func(string) error) error {
		rel := hostlink.LatestRelease(srv.URL, t.TempDir())
		rel.Key = pub
		return updateFrom(t.Context(), rel, exe, yes, check, func() error { restarts++; return nil })
	}
	fine := func(string) error { return nil }
	if err := update(false, fine); err != nil || read("alcove") != "old" {
		t.Fatal("changed without --yes", err)
	}
	if err := update(true, checkHostBuild); err == nil || read("alcove") != "old" || restarts != 0 {
		t.Fatal("installed a foreign program", err)
	}
	// Signed by somebody else: the key of this build refuses it.
	if err := updateFrom(t.Context(), hostlink.LatestRelease(srv.URL, t.TempDir()), exe, true, fine, nil); err == nil || read("alcove") != "old" {
		t.Fatal("installed a package with a foreign signature", err)
	}
	// A signed package older than the host does not take it back.
	running := Version
	Version = "10.0.0"
	err := update(true, fine)
	Version = running
	if err != nil || read("alcove") != "old" {
		t.Fatal("went back to an older version", err)
	}
	if err := update(true, fine); err != nil {
		t.Fatal(err)
	}
	if read("alcove") != "new alcove" || read("runtime/index/bin.js") != "new runtime/index/bin.js" || read("runtime/stale") != "" || restarts != 1 {
		t.Fatal(read("alcove"), read("runtime/index/bin.js"), restarts)
	}
	if b, _ := filepath.Glob(filepath.Join(dir, "*.bak-*")); len(b) != 2 {
		t.Fatal("backups", b)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".alcove-*")); len(left) != 0 {
		t.Fatal("left behind", left)
	}
}

func TestExtractRejectsEscapes(t *testing.T) {
	for _, h := range []tar.Header{
		{Name: "../evil", Typeflag: tar.TypeReg},
		{Name: "/etc/evil", Typeflag: tar.TypeReg},
		{Name: "runtime", Typeflag: tar.TypeSymlink, Linkname: "/tmp"},
	} {
		pkg := filepath.Join(t.TempDir(), "p.tar.gz")
		writePackage(t, pkg, h)
		if err := extractPackage(pkg, t.TempDir()); err == nil {
			t.Error("extracted", h.Name)
		}
	}
}

// A failed swap puts back what it had moved.
func TestSwapRollsBack(t *testing.T) {
	dir := t.TempDir()
	p := func(n string) string { return filepath.Join(dir, n) }
	os.WriteFile(p("a"), []byte("a1"), 0600)
	os.WriteFile(p("a.new"), []byte("a2"), 0600)
	os.WriteFile(p("b"), []byte("b1"), 0600)
	if err := swapFiles([][2]string{{p("a.new"), p("a")}, {p("missing"), p("b")}}); err == nil {
		t.Fatal("no error")
	}
	a, _ := os.ReadFile(p("a"))
	b, _ := os.ReadFile(p("b"))
	if string(a) != "a1" || string(b) != "b1" {
		t.Fatal(string(a), string(b))
	}
}

func TestHostCommandsAskFirst(t *testing.T) {
	t.Setenv("ALCOVE_DATA_DIR", t.TempDir())
	for _, args := range []string{"stop", "stop --force", "service uninstall", "revoke x", "update a b"} {
		if err := hostCommand(append([]string{"--host"}, strings.Fields(args)...)); err == nil || !strings.Contains(err.Error(), "--yes") {
			t.Errorf("%s: %v", args, err)
		}
	}
}
