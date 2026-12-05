package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// BenchmarkStartup is the core's cold start to ready, without a window:
// New (data directory, identity, device key, stores) and Start (bridge and
// plugin endpoints, plugin store, mesh listener, sidecars), then Close.
// With ALCOVE_E2E_NODE and ALCOVE_E2E_DSH set it starts against that dsh,
// as an installed Alcove does; otherwise without a runtime.
func BenchmarkStartup(b *testing.B) {
	for _, warm := range []bool{false, true} {
		name := "cold"
		if warm {
			name = "warm"
		}
		b.Run(name, func(b *testing.B) {
			node, dshBin := os.Getenv("ALCOVE_E2E_NODE"), os.Getenv("ALCOVE_E2E_DSH")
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
				a, err := New(Config{DataDir: data, AlcoveVersion: "0.1.0", Node: node, DSHBin: dshBin,
					Secrets: sec, MeshListenAddr: "127.0.0.1:0"})
				if err != nil {
					b.Fatal(err)
				}
				if err := a.Start(ctx); err != nil {
					b.Fatal(err)
				}
				a.Close()
			}
		})
	}
}
