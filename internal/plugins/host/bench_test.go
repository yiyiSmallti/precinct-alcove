package host

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
)

// benchArchive writes a self-contained plugin package of files files of
// size bytes each (a bundled node_modules tree, roughly) and its .sig.
func benchArchive(b *testing.B, dir string, files, size int, key ed25519.PrivateKey) string {
	b.Helper()
	tgz := filepath.Join(dir, "p.tgz")
	f, err := os.Create(tgz)
	if err != nil {
		b.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	manifest, _ := json.Marshal(map[string]any{"name": "@x/bench", "version": "1.0.0",
		"alcove": map[string]any{"protocol": 1, "host": ">=0.1.0", "profiles": []string{}}})
	write := func(name string, data []byte) {
		if err := tw.WriteHeader(&tar.Header{Name: "package/" + name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg}); err != nil {
			b.Fatal(err)
		}
		tw.Write(data)
	}
	write("package.json", manifest)
	data := make([]byte, size)
	for i := 0; i < files; i++ {
		rand.Read(data[:size/4]) // partly compressible, like source
		write(fmt.Sprintf("node_modules/dep%03d/lib/file%04d.js", i%50, i), data)
	}
	tw.Close()
	gz.Close()
	f.Close()
	s, err := sig.Sign(tgz, key)
	if err != nil {
		b.Fatal(err)
	}
	os.WriteFile(tgz+".sig", []byte(s), 0o644)
	return tgz
}

// BenchmarkInstall is a plugin install without dsh: snapshot, signature
// check, inspection, store copy, extraction and the install record.
func BenchmarkInstall(b *testing.B) {
	for _, n := range []int{20, 400} {
		b.Run(fmt.Sprintf("files=%d", n), func(b *testing.B) {
			pub, priv, _ := ed25519.GenerateKey(nil)
			src := b.TempDir()
			tgz := benchArchive(b, src, n, 8<<10, priv)
			ctx := context.Background()
			b.ReportAllocs()
			for b.Loop() {
				h := &Host{Dir: filepath.Join(b.TempDir(), "plugins"), AlcoveVersion: "0.1.0", GOOS: "linux", TrustedKeys: []ed25519.PublicKey{pub}}
				plan, err := h.Prepare(ctx, tgz)
				if err != nil {
					b.Fatal(err)
				}
				if !plan.OK() || plan.SignedBy != 0 {
					b.Fatalf("plan %+v", plan.Problems)
				}
				if _, err := h.Install(ctx, plan); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkVerify is the Ed25519 check of a package's detached signature.
func BenchmarkVerify(b *testing.B) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	tgz := benchArchive(b, b.TempDir(), 200, 8<<10, priv)
	st, _ := os.Stat(tgz)
	b.SetBytes(st.Size())
	for b.Loop() {
		if _, err := sig.Verify(tgz, tgz+".sig", []ed25519.PublicKey{pub}); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkMigrate is the plugin store's startup pass over installed records.
func BenchmarkMigrate(b *testing.B) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	tgz := benchArchive(b, b.TempDir(), 5, 1<<10, priv)
	h := &Host{Dir: filepath.Join(b.TempDir(), "plugins"), AlcoveVersion: "0.1.0", GOOS: "linux", TrustedKeys: []ed25519.PublicKey{pub}}
	ctx := context.Background()
	plan, err := h.Prepare(ctx, tgz)
	if err != nil {
		b.Fatal(err)
	}
	if _, err := h.Install(ctx, plan); err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if err := h.Migrate(); err != nil {
			b.Fatal(err)
		}
	}
}
