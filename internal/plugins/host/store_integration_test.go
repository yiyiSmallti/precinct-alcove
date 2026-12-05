package host

// Failure modes: bundle metadata triggers a dsh dependency; malformed metadata
// bypasses checks; a stale or changed plan commits; failed publication changes
// current; uninstall deletes a live version; migration revives a removal or
// accepts a missing/tampered archive; legacy fields survive migration.

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
)

func storeArchive(t *testing.T, version, engine, patch string) string {
	t.Helper()
	manifest := map[string]any{
		"name": "@x/p", "version": version,
		"engines": map[string]string{"dsh": engine},
		"dsh":     map[string]any{"bundle": map[string]string{"patch": patch}},
		"alcove":  map[string]any{"protocol": 1, "host": "^0.1.0", "profiles": []string{"personal"}},
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "plugin.tgz")
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, file := range []struct{ name, data string }{{"package/package.json", string(raw)}, {"package/patch.yml", "plugins: {}\n"}} {
		if err := tw.WriteHeader(&tar.Header{Name: file.name, Mode: 0644, Size: int64(len(file.data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(file.data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(tw.Close(), gz.Close(), f.Close()); err != nil {
		t.Fatal(err)
	}
	return archive
}

func storeHost(t *testing.T) *Host {
	t.Helper()
	return &Host{Dir: filepath.Join(t.TempDir(), "plugins"), AlcoveVersion: "0.1.0", GOOS: "linux", AllowUnsigned: true}
}

func storePlan(t *testing.T, h *Host, version string) *Plan {
	t.Helper()
	plan, err := h.Prepare(context.Background(), storeArchive(t, version, ">=99.0.0", "patch.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !plan.OK() {
		t.Fatalf("unexpected problems: %v", plan.Problems)
	}
	t.Cleanup(func() { h.Discard(plan) })
	return plan
}

func TestStoreLifecycleWithoutDSH(t *testing.T) {
	h := storeHost(t)
	ctx := context.Background()
	first := storePlan(t, h, "1.0.0")
	stale := storePlan(t, h, "2.0.0")
	old, err := h.Install(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Install(ctx, stale); err == nil {
		t.Fatal("stale plan replaced a committed install")
	}
	next := storePlan(t, h, "2.0.0")
	if next.Replaces == nil || next.Replaces.Version != old.Version {
		t.Fatalf("missing replaced version: %+v", next.Replaces)
	}
	current, err := h.Install(ctx, next)
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range []*Installed{old, current} {
		if _, err := os.Stat(filepath.Join(h.PackageDir(*rec), "package.json")); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.Uninstall(ctx, current.Name); err != nil {
		t.Fatal(err)
	}
	if list, err := h.List(); err != nil || len(list) != 0 {
		t.Fatalf("uninstall records: %+v, %v", list, err)
	}
	if err := h.PruneVersions(func(dir string) bool { return dir == old.StoreDir }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old.StoreDir); err != nil {
		t.Fatalf("live retired version removed: %v", err)
	}
	if _, err := os.Stat(current.StoreDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unused version not reclaimed: %v", err)
	}
}

func TestStoreRejectsChangedPlanAndFailedCommit(t *testing.T) {
	h := storeHost(t)
	ctx := context.Background()
	plan := storePlan(t, h, "1.0.0")
	if err := os.WriteFile(plan.Path, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Install(ctx, plan); err == nil {
		t.Fatal("changed archive installed")
	}
	old, err := h.Install(ctx, storePlan(t, h, "1.0.0"))
	if err != nil {
		t.Fatal(err)
	}
	next := storePlan(t, h, "2.0.0")
	marker := h.currentPath(old.Name)
	if err := os.Rename(marker, marker+".kept"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(marker, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Install(ctx, next); err == nil {
		t.Fatal("install succeeded with an unwritable current marker")
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(marker+".kept", marker); err != nil {
		t.Fatal(err)
	}
	if list, err := h.List(); err != nil || len(list) != 1 || list[0].Version != old.Version {
		t.Fatalf("failed update changed current: %+v, %v", list, err)
	}
}

func TestStoreMetadataChecksWithoutDSH(t *testing.T) {
	for _, tc := range []struct{ name, engine, patch, code string }{
		{"future-engine", ">=99.0.0", "patch.yml", ""},
		{"invalid-engine", "definitely not semver", "patch.yml", "engines"},
		{"missing-patch", "*", "missing.yml", "not-bundle"},
		{"escaping-patch", "*", "../patch.yml", "not-bundle"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := storeHost(t)
			plan, err := h.Prepare(context.Background(), storeArchive(t, "1.0.0", tc.engine, tc.patch))
			if err != nil {
				t.Fatal(err)
			}
			defer h.Discard(plan)
			if tc.code == "" && !plan.OK() {
				t.Fatal(plan.Problems)
			}
			if tc.code != "" {
				for _, problem := range plan.Problems {
					if problem.Code == tc.code {
						return
					}
				}
				t.Fatalf("missing %s problem: %v", tc.code, plan.Problems)
			}
		})
	}
}

func TestStoreLegacyMigrationWithoutDSH(t *testing.T) {
	for _, mode := range []string{"accepted", "removing", "missing", "tampered"} {
		t.Run(mode, func(t *testing.T) {
			h := storeHost(t)
			archive := storeArchive(t, "1.0.0", ">=99.0.0", "patch.yml")
			digest, err := sig.Digest(archive)
			if err != nil {
				t.Fatal(err)
			}
			record := map[string]any{"name": "@x/p", "version": "1.0.0", "stored": archive, "sha256": hex.EncodeToString(digest), "profiles": []string{"ws-old"}, "dshBundle": true, "dshStore": true, "dshPending": true, "dshPendingProfiles": []string{"ws-old"}, "removing": mode == "removing", "incomplete": mode == "removing"}
			if err := atomicJSON(h.recordsPath(), map[string]any{"@x/p": record}); err != nil {
				t.Fatal(err)
			}
			if mode == "missing" {
				if err := os.Remove(archive); err != nil {
					t.Fatal(err)
				}
			} else if mode == "tampered" {
				if err := os.WriteFile(archive, []byte("tampered"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			for range 2 {
				if err := h.Migrate(); err != nil {
					t.Fatal(err)
				}
			}
			list, err := h.List()
			if err != nil {
				t.Fatal(err)
			}
			if mode == "removing" {
				if len(list) != 0 {
					t.Fatalf("pending removal revived: %+v", list)
				}
			} else if len(list) != 1 {
				t.Fatalf("lost legacy record: %+v", list)
			} else if mode == "accepted" {
				if _, err := os.Stat(filepath.Join(h.PackageDir(list[0]), "package.json")); err != nil {
					t.Fatal(err)
				}
			} else if dir := h.PackageDir(list[0]); dir != "" {
				t.Fatalf("unverified legacy store exposed: %s", dir)
			}
			raw, err := os.ReadFile(h.recordsPath())
			if err != nil {
				t.Fatal(err)
			}
			var records map[string]map[string]json.RawMessage
			if err := json.Unmarshal(raw, &records); err != nil {
				t.Fatal(err)
			}
			for _, rec := range records {
				for _, field := range []string{"profiles", "dshBundle", "dshStore", "dshPending", "dshPendingProfiles", "removing"} {
					if _, ok := rec[field]; ok {
						t.Fatalf("legacy field %s persisted", field)
					}
				}
			}
		})
	}
}
