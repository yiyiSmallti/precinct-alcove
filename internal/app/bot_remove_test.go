package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

func TestRemoveBotEligibility(t *testing.T) {
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	for _, d := range []bots.Def{
		{ID: "elsewhere", Name: "外地", Source: bots.SourceSelf, Home: "another"},
		{ID: "managed", Name: "组织", Source: bots.SourceOrg},
		{ID: "cli", Name: "终端", Source: bots.SourceLocalAgent},
	} {
		if _, err := a.Bots.Put(d, ""); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"maker", "code", "elsewhere", "managed", "cli"} {
		for _, wipe := range []bool{true, false} {
			if err := a.RemoveBot(id, wipe); err == nil {
				t.Fatalf("removed %s withMemory=%v", id, wipe)
			}
			if _, err := a.Bots.Get(id); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestRemoveBotMemory(t *testing.T) {
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	for _, source := range []string{bots.SourceSelf, bots.SourceImported} {
		b, err := a.PutBot(bots.Def{ID: source, Name: "助手", Source: source}, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(b.Dir, "memory", "note"), []byte("remembered"), 0600); err != nil {
			t.Fatal(err)
		}
		wipe := source == bots.SourceImported
		if err := a.RemoveBot(b.ID, wipe); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(b.Dir); !os.IsNotExist(err) {
			t.Fatalf("bot directory still present: %v", err)
		}
		files, err := filepath.Glob(filepath.Join(a.Bots.Dir, ".removed-"+b.ID+"-*", "memory", "note"))
		if err != nil || wipe && len(files) != 0 || !wipe && len(files) != 1 {
			t.Fatalf("archived memory %v, wipe=%v: %v", files, wipe, err)
		}
		if !wipe {
			if data, err := os.ReadFile(files[0]); err != nil || string(data) != "remembered" {
				t.Fatalf("saved note %q: %v", data, err)
			}
		}
	}
}
