package app

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// BenchmarkStartup is the core's cold start to ready, without a window:
// New (data directory, identity, device key, stores) and Start (bridge and
// plugin endpoints, plugin store, mesh listener, sidecars), then Close.
// With ALCOVE_E2E_NODE and ALCOVE_E2E_INDEX_BIN set it starts against that Index,
// as an installed Alcove does; otherwise without a runtime.
func BenchmarkStartup(b *testing.B) {
	for _, warm := range []bool{false, true} {
		name := "cold"
		if warm {
			name = "warm"
		}
		b.Run(name, func(b *testing.B) {
			node, indexBin := os.Getenv("ALCOVE_E2E_NODE"), os.Getenv("ALCOVE_E2E_INDEX_BIN")
			sec := &memSecrets{m: map[string][]byte{}}
			data := filepath.Join(b.TempDir(), "data")
			ctx := context.Background()
			b.ReportAllocs()
			for b.Loop() {
				if !warm {
					b.StopTimer()
					os.RemoveAll(data)
					sec = &memSecrets{m: map[string][]byte{}}
					b.StartTimer()
				}
				a, err := New(Config{DataDir: data, AlcoveVersion: "0.1.0", Node: node, IndexBin: indexBin,
					Secrets: sec, MeshListenAddr: "127.0.0.1:0"})
				if err != nil {
					b.Fatal(err)
				}
				if err := a.Start(ctx); err != nil {
					b.Fatal(err)
				}
				a.Close()
				b.StopTimer()
				awaitClosed(b, a)
				b.StartTimer()
			}
		})
	}
}

// BenchmarkStartupSidecars is a restart with four installed plugins that
// each run a Node sidecar (a minimal one: what is measured is Alcove's
// side, process start and handshake). Needs ALCOVE_E2E_NODE.
func BenchmarkStartupSidecars(b *testing.B) {
	node := os.Getenv("ALCOVE_E2E_NODE")
	if node == "" {
		b.Skip("ALCOVE_E2E_NODE not set")
	}
	data := filepath.Join(b.TempDir(), "data")
	sec := &memSecrets{m: map[string][]byte{}}
	cfg := Config{DataDir: data, AlcoveVersion: "0.1.0", Node: node, Secrets: sec, MeshListenAddr: "127.0.0.1:0", AllowUnsigned: true}
	a, err := New(cfg)
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	const plugins = 4
	for i := 0; i < plugins; i++ {
		name := fmt.Sprintf("@bench/side%d", i)
		tgz := sidecarPackage(b, b.TempDir(), name)
		plan, err := a.Plugins.Prepare(ctx, tgz)
		if err != nil || !plan.OK() {
			b.Fatalf("prepare: %v %v", err, plan)
		}
		if _, err := a.Plugins.Install(ctx, plan); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		a, err := New(cfg)
		if err != nil {
			b.Fatal(err)
		}
		if err := a.Start(ctx); err != nil {
			b.Fatal(err)
		}
		for i := 0; i < plugins; i++ {
			name := fmt.Sprintf("@bench/side%d", i)
			if st, _ := a.Sidecars.Status(name); st.State != sidecar.Running {
				b.Fatalf("%s: %+v", name, st)
			}
		}
		b.StopTimer()
		a.Close()
		awaitClosed(b, a)
		b.StartTimer()
	}
}

// awaitClosed waits for a closed App's IPC listeners to go: Close returns
// before they close, and a listener that closes after the next start has
// bound the same path (same identity) unlinks the new socket.
func awaitClosed(b *testing.B, a *App) {
	b.Helper()
	id := a.Identity.ID[:8]
	paths := []string{filepath.Join(os.TempDir(), "alcove-p-"+id+".sock"), filepath.Join(os.TempDir(), "alcove-"+id+".sock")}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		gone := true
		for _, p := range paths {
			if _, err := os.Stat(p); err == nil {
				gone = false
			}
		}
		if gone {
			return
		}
	}
	b.Fatalf("sockets still bound after Close: %v", paths)
}

// sidecarPackage writes a plugin package whose Node sidecar answers hello.
func sidecarPackage(b *testing.B, dir, name string) string {
	b.Helper()
	script := `const rl = require("readline").createInterface({ input: process.stdin });
rl.on("line", (line) => {
  const m = JSON.parse(line);
  if (m.method === "hello") process.stdout.write(JSON.stringify({ jsonrpc: "2.0", id: m.id, result: { name: ` + strconv.Quote(name) + `, version: "1.0.0", uiContributions: [] } }) + "\n");
  else if (m.method === "shutdown") { process.stdout.write(JSON.stringify({ jsonrpc: "2.0", id: m.id, result: {} }) + "\n"); process.exit(0); }
  else if (m.id !== undefined) process.stdout.write(JSON.stringify({ jsonrpc: "2.0", id: m.id, error: { code: -32601, message: "no" } }) + "\n");
});
`
	manifest, _ := json.Marshal(map[string]any{"name": name, "version": "1.0.0",
		"alcove": map[string]any{"protocol": 1, "host": ">=0.1.0", "sidecar": map[string]string{"node": "side.cjs"}}})
	tgz := filepath.Join(dir, "p.tgz")
	f, err := os.Create(tgz)
	if err != nil {
		b.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, file := range []struct {
		name string
		data []byte
	}{{"package.json", manifest}, {"side.cjs", []byte(script)}} {
		tw.WriteHeader(&tar.Header{Name: "package/" + file.name, Mode: 0o644, Size: int64(len(file.data)), Typeflag: tar.TypeReg})
		tw.Write(file.data)
	}
	tw.Close()
	gz.Close()
	f.Close()
	return tgz
}
