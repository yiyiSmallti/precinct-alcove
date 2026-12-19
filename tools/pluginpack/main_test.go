package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"io"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
)

const threeSystems = `{"name":"@precinct/t","version":"1.0.0","files":["bin"],"alcove":{"protocol":1,"host":">=0.1.0","profiles":[],
"sidecar":{"darwin":"bin/t-darwin","windows":"bin/t.exe","linux":"bin/t-linux"}}}`

func pack(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		mode := int64(0o644)
		if strings.HasPrefix(name, "bin/") {
			mode = 0o755
		}
		if err := tw.WriteHeader(&tar.Header{Name: "package/" + name, Mode: mode, Size: int64(len(files[name])), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(tw, files[name])
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func packed(t *testing.T, tgz []byte, goos string) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := repack(&b, tgz, goos); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func names(t *testing.T, tgz []byte) []string {
	t.Helper()
	var out []string
	if err := each(tgz, func(h *tar.Header, _ io.Reader) error { out = append(out, h.Name); return nil }); err != nil {
		t.Fatal(err)
	}
	return out
}

// Alcove installs what comes out, with the program of its own system only.
func TestRepackedPluginInstalls(t *testing.T) {
	in := pack(t, map[string]string{"package.json": threeSystems, "README.md": "hi",
		"bin/t-darwin": "mac", "bin/t.exe": "win", "bin/t-linux": "linux"})
	pub, key, _ := ed25519.GenerateKey(nil)
	for goos, program := range map[string]string{"darwin": "mac", "windows": "win"} {
		tgz := filepath.Join(t.TempDir(), "t.tgz")
		if err := os.WriteFile(tgz, packed(t, in, goos), 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := sig.Sign(tgz, key)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(tgz+".sig", []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		h := &host.Host{Dir: filepath.Join(t.TempDir(), "plugins"), AlcoveVersion: "0.1.0", GOOS: goos, TrustedKeys: []ed25519.PublicKey{pub}}
		plan, err := h.Prepare(t.Context(), tgz)
		if err != nil {
			t.Fatal(err)
		}
		if !plan.OK() {
			t.Fatalf("%s: %v", goos, plan.Problems)
		}
		rec, err := h.Install(t.Context(), plan)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(h.SidecarPath(*rec)); err != nil || string(got) != program {
			t.Fatalf("%s runs %q, %v", goos, got, err)
		}
		if left, _ := os.ReadDir(filepath.Join(h.PackageDir(*rec), "bin")); len(left) != 1 {
			t.Fatalf("%s: programs left: %v", goos, left)
		}
	}
}

func TestRepackKeepsWhatElseIsUsed(t *testing.T) {
	// The program for Linux is an MCP server here as well.
	shared := strings.Replace(threeSystems, `"sidecar"`, `"mcp":{"s":{"command":"bin/t-linux"}},"sidecar"`, 1)
	in := pack(t, map[string]string{"package.json": shared, "bin/t-darwin": "", "bin/t.exe": "", "bin/t-linux": ""})
	if got := names(t, packed(t, in, "darwin")); !slices.Equal(got, []string{"package/bin/t-darwin", "package/bin/t-linux", "package/package.json"}) {
		t.Fatal(got)
	}
	for _, manifest := range []string{`{"name":"x","alcove":{}}`, `{"name":"x","alcove":{"sidecar":{"node":"bin/run.mjs"}}}`} {
		in := pack(t, map[string]string{"package.json": manifest, "bin/run.mjs": "1"})
		if got := names(t, packed(t, in, "windows")); len(got) != 2 {
			t.Fatal(manifest, got)
		}
	}
}

func TestRepackRefuses(t *testing.T) {
	good := pack(t, map[string]string{"package.json": threeSystems})
	for name, c := range map[string]struct {
		tgz  []byte
		goos string
	}{
		"another system": {good, "plan9"},
		"cut short":      {good[:len(good)-6], "darwin"},
		"no manifest":    {pack(t, map[string]string{"README.md": ""}), "darwin"},
		"not a plugin":   {pack(t, map[string]string{"package.json": `{"name":"x"}`}), "darwin"},
	} {
		if err := repack(io.Discard, c.tgz, c.goos); err == nil {
			t.Error("accepted", name)
		}
	}
}

// What a delta update relies on: the same plugin packs the same, and a
// small change leaves the rest of the package as it was.
func TestRepackChangesLittle(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	program := make([]byte, 400<<10)
	for i := range program {
		program[i] = byte('a' + r.IntN(8))
	}
	build := func(p []byte) []byte {
		return packed(t, pack(t, map[string]string{"package.json": threeSystems, "bin/t-darwin": string(p)}), "darwin")
	}
	before := build(program)
	if !bytes.Equal(before, build(program)) {
		t.Fatal("packs differently each time")
	}
	program[1000] = 'z'
	after := build(program)
	if len(before) != len(after) {
		t.Fatalf("%d and %d bytes", len(before), len(after))
	}
	changed := 0
	for i := range before {
		if before[i] != after[i] {
			changed++
		}
	}
	if changed == 0 || changed > 16 {
		t.Fatalf("%d bytes changed", changed)
	}
}
