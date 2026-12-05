//go:build e2e

// Standalone plugin store failure modes:
//   - Reopening a validated dsh profile mutates it while another profile is pending.
//   - Windows path aliases or device names reach the store; a corrupt uninstall
//     record removes shared archives or the plugin root.
//   - Updating or uninstalling removes files referenced by a held runtime, or
//     leaves retired versions behind after that runtime exits.
//   - Offline uninstall loses dsh ownership, still enables the plugin, or makes
//     reinstall conflict with its own bundle; lazy launch never finishes removal.
//   - Legacy migration extracts unbundled dependencies and retries every start
//     instead of preserving the working legacy path with a diagnostic.
//   - A signed Alcove-only plugin needs dsh or pnpm, even when dsh is present.
//   - The host lists a plugin without a complete version directory and current
//     record, or resolves its executable or avatar through a dsh profile.
//   - The app installs a sidecar that never reaches a real host service.
//   - The first Index model request omits the installed plugin's skill catalog
//     or points to a transient path instead of the versioned store.
//   - An update exposes a missing, torn, or premature current record, or a
//     process killed during extraction makes the old sidecar unusable.
//   - Uninstall leaves a current record, payload, or running sidecar.
//   - Signed archives with absolute paths, traversal, links, or an unbundled
//     dependency are accepted, write outside the store, or leave residue.
//   - Restart with a legacy installed.json and kept tarball loses the plugin,
//     launches from the dsh profile, or repeats migration on the next start.
//   - A bundle installed without dsh loses its pending state or fails to join
//     an existing workspace profile on its first dsh launch.
//   - A missing legacy archive prevents app startup or hides a usable sidecar.
//   - A case-insensitive version alias replaces the active directory in place.
//
// Run with go test -tags e2e ./e2e -run '^TestStandalonePlugins$' -count=1 -v.
// The first Index request requires ALCOVE_E2E_NODE, ALCOVE_E2E_INDEX_BIN and
// ALCOVE_RUNTIME_MODULES. Model traffic stays on a local fake endpoint.
// Writes e2e/report/standalone-plugins.md.
package e2e

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakeopenai"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/dsh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

const (
	standaloneStoreV1        = "1.0.0"
	standaloneStoreV2        = "2.0.0"
	standaloneStoreExe       = "bin/sidecar"
	standaloneStoreAvatar    = "avatar.png"
	standaloneStoreSkill     = "standalone-store-skill"
	standaloneStoreSkillMark = "STANDALONE-STORE-SKILL-CATALOG"
	standaloneStoreTail      = "generation.txt"
)

func TestStandalonePlugins(t *testing.T) {
	r := &report{t: t, title: "Standalone plugin store E2E", file: "standalone-plugins.md"}
	t.Cleanup(func() {
		standaloneStoreResult(t, r)
		r.write(fmt.Sprintf(`Platform: %s/%s

Set ALCOVE_E2E_NODE, ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES for Index. Set ALCOVE_E2E_DSH for the pending-bundle case and ALCOVE_E2E_TOOLDIR for its pnpm if needed.

    go test -tags e2e ./e2e -run '^TestStandalonePlugins$' -count=1 -v
`, runtime.GOOS, runtime.GOARCH))
	})
	if os.PathSeparator != '/' {
		t.Skip("the fixture sidecar and command recorders require a POSIX shell")
	}
	pub, key, err := ed25519.GenerateKey(nil)
	standaloneStoreMust(t, err)
	exe := buildFakePlugin(t, shortTemp(t))

	standaloneStoreCase(t, r, "host-with-dsh-present", func(t *testing.T) {
		ctx := standaloneStoreContext(t)
		work := shortTemp(t)
		traps := standaloneStoreTraps(t, work)
		h := &host.Host{
			Dir: filepath.Join(work, "plugins"), AlcoveVersion: alcoveVersion, GOOS: runtime.GOOS,
			TrustedKeys: []ed25519.PublicKey{pub},
			DSH:         &dsh.CLI{Node: traps.command, Bin: traps.dsh, Home: filepath.Join(work, "dsh-home"), ToolDirs: []string{traps.dir}},
		}
		if !h.DSH.Available() {
			t.Fatal("dsh tripwire must be discoverable")
		}
		archive := standaloneStorePack(t, work, standaloneStoreV1, key, exe, standaloneStoreArchive{engines: true})
		plan, err := h.Prepare(ctx, archive)
		standaloneStoreMust(t, err)
		standaloneStorePlan(t, plan, "")
		rec, err := h.Install(ctx, plan)
		standaloneStoreMust(t, err)
		standaloneStoreInstalled(t, h, *rec, standaloneStoreV1, false)
		standaloneStoreMust(t, h.AddToProfile(ctx, e2ePlugin, "ws-tripwire"))
		standaloneStoreMust(t, h.RemoveFromProfile(ctx, e2ePlugin, "ws-tripwire"))
		standaloneStoreMust(t, h.Uninstall(ctx, e2ePlugin))
		standaloneStoreMust(t, h.PruneVersions(func(string) bool { return false }))
		standaloneStoreAbsent(t, standaloneStoreRoot(h), rec.Stored)
		standaloneStoreMust(t, noProfiles(h.DSH.Home))
	})

	standaloneStoreCase(t, r, "preinstall-bundled-dependency", func(t *testing.T) {
		ctx := standaloneStoreContext(t)
		work := shortTemp(t)
		cfg, inbox := standaloneStoreConfig(t, work, pub)
		cfg.Preinstall = []string{standaloneStorePack(t, work, standaloneStoreV1, key, exe, standaloneStoreArchive{dependency: true, bundled: true})}
		a, _ := standaloneStoreStart(t, ctx, cfg)
		standaloneStoreSidecar(t, a, inbox, standaloneStoreV1)
		recs, err := a.Plugins.List()
		standaloneStoreMust(t, err)
		if len(recs) != 1 {
			t.Fatalf("preinstall records: %+v", recs)
		}
		standaloneStoreInstalled(t, a.Plugins, recs[0], standaloneStoreV1, false)
		_, err = os.Stat(filepath.Join(recs[0].StoreDir, "node_modules", "fixture-dep", "package.json"))
		standaloneStoreMust(t, err)
		standaloneStoreMust(t, noProfiles(a.CLI.Home))
	})

	standaloneStoreCase(t, r, "interrupted-legacy-migration", func(t *testing.T) {
		ctx := standaloneStoreContext(t)
		work := shortTemp(t)
		cfg, inbox := standaloneStoreConfig(t, work, pub)
		a, closeApp := standaloneStoreStart(t, ctx, cfg)
		closeApp()
		keptDir := filepath.Join(a.Plugins.Dir, "packages")
		standaloneStoreMust(t, os.MkdirAll(keptDir, 0755))
		kept := standaloneStorePack(t, keptDir, standaloneStoreV1, key, exe, standaloneStoreArchive{bundle: true})
		digest, err := sig.Digest(kept)
		standaloneStoreMust(t, err)
		legacy := standaloneStoreWriteLegacy(t, a.Plugins.Dir, kept, digest)
		// Persist exactly the state between seeding the legacy marker and
		// committing its extracted store: restart must finish the migration.
		uncommitted := filepath.Join(standaloneStoreRoot(a.Plugins), standaloneStoreV1)
		standaloneStoreMust(t, os.MkdirAll(uncommitted, 0755))
		raw, err := json.Marshal(legacy)
		standaloneStoreMust(t, err)
		standaloneStoreMust(t, os.WriteFile(standaloneStoreCurrent(a.Plugins), raw, 0600))
		a, _ = standaloneStoreStart(t, ctx, cfg)
		recs, err := a.Plugins.List()
		standaloneStoreMust(t, err)
		if len(recs) != 1 {
			t.Fatalf("migration records: %+v", recs)
		}
		standaloneStoreInstalled(t, a.Plugins, recs[0], standaloneStoreV1, true)
		standaloneStoreSidecar(t, a, inbox, standaloneStoreV1)
	})

	standaloneStoreCase(t, r, "lifecycle", func(t *testing.T) {
		ctx := standaloneStoreContext(t)
		work := shortTemp(t)
		cfg, inbox := standaloneStoreConfig(t, work, pub)
		a, closeApp := standaloneStoreStart(t, ctx, cfg)
		v1 := standaloneStoreInstall(t, ctx, a, standaloneStorePack(t, work, standaloneStoreV1, key, exe, standaloneStoreArchive{}), "")
		standaloneStoreInstalled(t, a.Plugins, *v1, standaloneStoreV1, false)
		pidV1 := standaloneStoreSidecar(t, a, inbox, standaloneStoreV1)

		archive := standaloneStorePack(t, work, standaloneStoreV2, key, exe, standaloneStoreArchive{})
		plan, err := a.PreparePlugin(ctx, archive)
		standaloneStoreMust(t, err)
		standaloneStorePlan(t, plan, standaloneStoreV1)
		stopObserver := make(chan struct{})
		observed := make(chan error, 1)
		go func() { observed <- standaloneStoreObserveCurrent(a.Plugins, stopObserver) }()
		v2, err := a.InstallPlugin(ctx, plan)
		close(stopObserver)
		standaloneStoreMust(t, <-observed)
		standaloneStoreMust(t, err)
		standaloneStoreInstalled(t, a.Plugins, *v2, standaloneStoreV2, false)
		standaloneStoreSidecar(t, a, inbox, standaloneStoreV2)
		if !pidGone(pidV1) {
			t.Fatalf("v1 sidecar %d survived the v2 update", pidV1)
		}

		closeApp()
		a, _ = standaloneStoreStart(t, ctx, cfg)
		standaloneStoreInstalled(t, a.Plugins, *v2, standaloneStoreV2, false)
		pidV2 := standaloneStoreSidecar(t, a, inbox, standaloneStoreV2)
		standaloneStoreMust(t, a.UninstallPlugin(ctx, e2ePlugin))
		standaloneStoreEmpty(t, a.Plugins)
		standaloneStoreAbsent(t, standaloneStoreCurrent(a.Plugins), v1.StoreDir, v2.StoreDir, v1.Stored, v2.Stored)
		if !pidGone(pidV2) {
			t.Fatalf("v2 sidecar %d survived uninstall", pidV2)
		}
		standaloneStoreMust(t, noProfiles(a.CLI.Home))
	})

	standaloneStoreCase(t, r, "interrupted-update", func(t *testing.T) {
		ctx := standaloneStoreContext(t)
		work := shortTemp(t)
		cfg, inbox := standaloneStoreConfig(t, work, pub)
		a, closeApp := standaloneStoreStart(t, ctx, cfg)
		v1 := standaloneStoreInstall(t, ctx, a, standaloneStorePack(t, work, standaloneStoreV1, key, exe, standaloneStoreArchive{}), "")
		standaloneStoreInstalled(t, a.Plugins, *v1, standaloneStoreV1, false)
		standaloneStoreSidecar(t, a, inbox, standaloneStoreV1)
		before, err := os.ReadFile(standaloneStoreCurrent(a.Plugins))
		standaloneStoreMust(t, err)

		archive := standaloneStorePack(t, work, standaloneStoreV2, key, exe, standaloneStoreArchive{slow: true})
		standaloneStoreInterrupt(t, ctx, a.Plugins, archive, pub)
		after, err := os.ReadFile(standaloneStoreCurrent(a.Plugins))
		standaloneStoreMust(t, err)
		if !bytes.Equal(before, after) {
			t.Fatal("interrupted extraction changed the current record")
		}
		standaloneStoreAbsent(t, filepath.Join(standaloneStoreRoot(a.Plugins), standaloneStoreV2))
		standaloneStoreInstalled(t, a.Plugins, *v1, standaloneStoreV1, false)
		closeApp()
		a, _ = standaloneStoreStart(t, ctx, cfg)
		standaloneStoreInstalled(t, a.Plugins, *v1, standaloneStoreV1, false)
		standaloneStoreSidecar(t, a, inbox, standaloneStoreV1)
		staged, err := filepath.Glob(filepath.Join(standaloneStoreRoot(a.Plugins), ".extract-*"))
		standaloneStoreMust(t, err)
		if len(staged) != 0 {
			t.Fatalf("startup left partial extraction directories: %v", staged)
		}
		standaloneStoreMust(t, noProfiles(a.CLI.Home))
	})

	standaloneStoreCase(t, r, "cancelled-downgrade-keeps-archive", func(t *testing.T) {
		ctx := standaloneStoreContext(t)
		work := shortTemp(t)
		cfg, inbox := standaloneStoreConfig(t, work, pub)
		a, _ := standaloneStoreStart(t, ctx, cfg)
		firstArchive := standaloneStorePack(t, work, standaloneStoreV1, key, exe, standaloneStoreArchive{bundle: true})
		first := standaloneStoreInstall(t, ctx, a, firstArchive, "")
		standaloneStoreSidecar(t, a, inbox, standaloneStoreV1)
		second := standaloneStoreInstall(t, ctx, a, standaloneStorePack(t, work, standaloneStoreV2, key, exe, standaloneStoreArchive{bundle: true}), standaloneStoreV1)
		standaloneStoreSidecar(t, a, inbox, standaloneStoreV2)
		before, err := sig.Digest(first.Stored)
		standaloneStoreMust(t, err)
		plan, err := a.PreparePlugin(ctx, firstArchive)
		standaloneStoreMust(t, err)
		standaloneStorePlan(t, plan, standaloneStoreV2)
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		_, err = a.Plugins.Install(cancelled, plan)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected cancelled extraction, got %v", err)
		}
		after, err := sig.Digest(first.Stored)
		standaloneStoreMust(t, err)
		if !bytes.Equal(before, after) {
			t.Fatal("failed downgrade changed a kept archive")
		}
		standaloneStoreInstalled(t, a.Plugins, *second, standaloneStoreV2, true)
	})

	standaloneStoreCase(t, r, "first-index-request", func(t *testing.T) {
		node, index, modules := os.Getenv("ALCOVE_E2E_NODE"), os.Getenv("ALCOVE_E2E_INDEX_BIN"), os.Getenv("ALCOVE_RUNTIME_MODULES")
		if node == "" || index == "" || modules == "" {
			t.Skip("set ALCOVE_E2E_NODE, ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES")
		}
		for _, path := range []string{node, index, filepath.Join(modules, "@earendil-works", "pi-ai", "package.json")} {
			_, err := os.Stat(path)
			standaloneStoreMust(t, err)
		}
		ctx := standaloneStoreContext(t)
		work := shortTemp(t)
		cfg, inbox := standaloneStoreConfig(t, work, pub)
		var starts string
		cfg.Node, starts = standaloneNode(t, work, node)
		cfg.IndexBin, cfg.RuntimeModules = index, modules
		if toolDir := os.Getenv("ALCOVE_E2E_TOOLDIR"); toolDir != "" {
			cfg.ToolDirs = append(cfg.ToolDirs, toolDir)
		}
		t.Setenv("ALCOVE_RUNTIME_MODULES", filepath.Join(work, "invalid-inherited-modules"))

		model, err := fakeopenai.Start()
		standaloneStoreMust(t, err)
		defer model.Close()
		a, closeApp := standaloneStoreStart(t, ctx, cfg)
		cred, err := a.Creds.AddCustom("standalone plugin fixture", model.URL+"/v1", "openai-completions", "e2e-local-fixture", "e2e-chat-model")
		standaloneStoreMust(t, err)
		settings, err := a.Settings()
		if !errors.Is(err, os.ErrNotExist) {
			standaloneStoreMust(t, err)
		}
		settings.DefaultCredential = cred.ID
		standaloneStoreMust(t, a.SaveSettings(settings))
		workspace := filepath.Join(work, "workspace")
		standaloneStoreMust(t, os.Mkdir(workspace, 0o700))
		ws, err := a.CreateWorkspace(ctx, "Standalone plugin store", workspace)
		standaloneStoreMust(t, err)
		rec := standaloneStoreInstall(t, ctx, a, standaloneStorePack(t, work, standaloneStoreV1, key, exe, standaloneStoreArchive{}), "")
		standaloneStoreInstalled(t, a.Plugins, *rec, standaloneStoreV1, false)
		standaloneStoreSidecar(t, a, inbox, standaloneStoreV1)

		proc, err := a.OpenWorkspaceRuntime(ctx, ws.ID, a.DefaultRuntimeFor(""))
		standaloneStoreMust(t, err)
		skillDir := filepath.Join(rec.StoreDir, "skills")
		if proc.Spec.Kind != alrt.KindIndex || !slices.Contains(proc.Spec.Env, "ALCOVE_PLUGIN_SKILL_DIRS="+skillDir) {
			t.Fatalf("Index launch must receive skill directory %s (runtime %s)", skillDir, proc.Spec.Kind)
		}
		const prompt = "STANDALONE-STORE-FIRST-TURN"
		const session = "chat-standalone-plugin"
		_, err = proc.PromptText(ctx, session, prompt)
		standaloneStoreMust(t, err)
		standaloneStoreMust(t, proc.Wait(ctx, session))
		standaloneStoreFirstRequest(t, model.Bodies(), prompt, filepath.Join(skillDir, standaloneStoreSkill, "SKILL.md"))
		standaloneStoreCase(t, r, "held-runtime-version-gc", func(t *testing.T) {
			proc.Hold(true)
			v2 := standaloneStoreInstall(t, ctx, a, standaloneStorePack(t, work, standaloneStoreV2, key, exe, standaloneStoreArchive{}), standaloneStoreV1)
			standaloneStoreSidecar(t, a, inbox, standaloneStoreV2)
			skillFile := filepath.Join(skillDir, standaloneStoreSkill, "SKILL.md")
			content, err := os.ReadFile(skillFile)
			standaloneStoreMust(t, err)
			if !strings.Contains(string(content), standaloneStoreV1) || !proc.Held() {
				t.Fatal("held v1 lost its original skill files")
			}
			select {
			case <-proc.Exited():
				t.Fatal("update killed held workspace runtime")
			default:
			}
			_, err = proc.PromptText(ctx, session, "READ-RETAINED-V1")
			standaloneStoreMust(t, err)
			standaloneStoreMust(t, proc.Wait(ctx, session))
			proc.Hold(false)
			standaloneStoreMust(t, proc.Stop(0))
			standaloneStoreWaitAbsent(t, rec.StoreDir)
			_, err = os.Stat(v2.StoreDir)
			standaloneStoreMust(t, err)
			proc, err = a.OpenWorkspaceRuntime(ctx, ws.ID, alrt.KindIndex)
			standaloneStoreMust(t, err)
			proc.Hold(true)
			if !slices.Contains(proc.Spec.Env, "ALCOVE_PLUGIN_SKILL_DIRS="+filepath.Join(v2.StoreDir, "skills")) {
				t.Fatal("new runtime did not pick v2")
			}
			standaloneStoreMust(t, a.UninstallPlugin(ctx, e2ePlugin))
			standaloneStoreEmpty(t, a.Plugins)
			standaloneStoreAbsent(t, standaloneStoreCurrent(a.Plugins))
			content, err = os.ReadFile(filepath.Join(v2.StoreDir, "skills", standaloneStoreSkill, "SKILL.md"))
			standaloneStoreMust(t, err)
			if !strings.Contains(string(content), standaloneStoreV2) {
				t.Fatal("uninstall lost held v2 skills")
			}
			select {
			case <-proc.Exited():
				t.Fatal("uninstall killed held workspace runtime")
			default:
			}
			proc.Hold(false)
			standaloneStoreMust(t, proc.Stop(0))
			standaloneStoreWaitAbsent(t, v2.StoreDir)
		})

		closeApp()
		calls, err := os.ReadFile(starts)
		standaloneStoreMust(t, err)
		lines := strings.Split(strings.TrimSpace(string(calls)), "\n")
		if len(lines) != 2 || !strings.HasPrefix(lines[0], index+" --home ") || !strings.HasPrefix(lines[1], index+" --home ") {
			t.Fatalf("expected exactly two Node launches (Index before/after update), got %q", lines)
		}
		standaloneStoreMust(t, noProfiles(a.CLI.Home))
	})

	standaloneStoreCase(t, r, "reject", func(t *testing.T) {
		for _, name := range []string{"absolute", "traversal", "symlink", "hardlink", "unbundled-dependency"} {
			standaloneStoreCase(t, r, name, func(t *testing.T) {
				standaloneStoreReject(t, name, pub, key, exe)
			})
		}
	})

	standaloneStoreCase(t, r, "migrate-on-restart", func(t *testing.T) {
		ctx := standaloneStoreContext(t)
		work := shortTemp(t)
		cfg, inbox := standaloneStoreConfig(t, work, pub)
		a, closeApp := standaloneStoreStart(t, ctx, cfg)
		closeApp()

		store := a.Plugins.Dir
		keptDir := filepath.Join(store, "packages")
		standaloneStoreMust(t, os.MkdirAll(keptDir, 0o755))
		kept := standaloneStorePack(t, keptDir, standaloneStoreV1, key, exe, standaloneStoreArchive{bundle: true})
		// Legacy installs kept the verified tgz and its digest, without a .sig.
		standaloneStoreMust(t, os.Remove(kept+".sig"))
		digest, err := sig.Digest(kept)
		standaloneStoreMust(t, err)
		legacy := standaloneStoreWriteLegacy(t, store, kept, digest)
		standaloneStoreAbsent(t, standaloneStoreRoot(a.Plugins), a.CLI.PackageDir(host.StoreProfile, e2ePlugin))

		a, closeApp = standaloneStoreStart(t, ctx, cfg)
		recs, err := a.Plugins.List()
		standaloneStoreMust(t, err)
		if len(recs) != 1 {
			t.Fatalf("migration yielded %d records, want 1", len(recs))
		}
		migrated := recs[0]
		standaloneStoreInstalled(t, a.Plugins, migrated, standaloneStoreV1, true)
		if migrated.Stored != kept || migrated.SHA256 != legacy.SHA256 || !migrated.InstalledAt.Equal(legacy.InstalledAt) || !slices.Equal(migrated.Profiles, legacy.Profiles) {
			t.Fatalf("legacy record metadata was lost: %+v", migrated)
		}
		keptDigest, err := sig.Digest(kept)
		standaloneStoreMust(t, err)
		if !bytes.Equal(keptDigest, digest) {
			t.Fatal("migration changed the kept tarball")
		}
		standaloneStoreSidecar(t, a, inbox, standaloneStoreV1)
		before, err := os.Stat(standaloneStoreCurrent(a.Plugins))
		standaloneStoreMust(t, err)
		closeApp()

		a, _ = standaloneStoreStart(t, ctx, cfg)
		standaloneStoreInstalled(t, a.Plugins, migrated, standaloneStoreV1, true)
		standaloneStoreSidecar(t, a, inbox, standaloneStoreV1)
		after, err := os.Stat(standaloneStoreCurrent(a.Plugins))
		standaloneStoreMust(t, err)
		if !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
			t.Fatal("second startup rewrote the migrated current record")
		}
		standaloneStoreMust(t, noProfiles(a.CLI.Home))
	})

	standaloneStoreCase(t, r, "windows-store-boundaries", func(t *testing.T) {
		standaloneStoreBoundaries(t, pub, key, exe)
	})
	standaloneStoreCase(t, r, "legacy-dependency-stays-legacy", func(t *testing.T) {
		for _, unlisted := range []bool{false, true} {
			standaloneStoreCase(t, r, fmt.Sprintf("unlisted-%t", unlisted), func(t *testing.T) {
				standaloneStoreLegacyDependency(t, pub, key, exe, unlisted)
			})
		}
	})
	standaloneStoreCase(t, r, "missing-legacy-archive", func(t *testing.T) {
		standaloneStoreMissingArchive(t, pub, key, exe)
	})
	standaloneStoreCase(t, r, "pending-bundle-lazy-profile", func(t *testing.T) {
		standaloneStorePendingBundle(t, r, pub, key, exe)
	})
	standaloneStoreCase(t, r, "case-insensitive-version-alias", func(t *testing.T) {
		standaloneStoreVersionAlias(t, pub, key, exe)
	})
}

func standaloneStoreCase(t *testing.T, r *report, name string, run func(*testing.T)) {
	t.Helper()
	t.Run(name, func(t *testing.T) {
		t.Cleanup(func() { standaloneStoreResult(t, r) })
		run(t)
	})
}

func standaloneStoreResult(t *testing.T, r *report) {
	result, detail := "PASS", ""
	if t.Failed() {
		result, detail = "FAIL", "See verbose test output for the failed assertion."
	} else if t.Skipped() {
		result, detail = "SKIP", "See verbose test output for the missing prerequisite."
	}
	row := fmt.Sprintf("| %s | %s | %s |", t.Name(), result, detail)
	r.lines = append(r.lines, row)
	t.Log(row)
}

type standaloneStoreArchive struct {
	bundle, engines, slow, dependency, bundled bool
	invalid                                    *tar.Header
	name                                       string
	previews                                   bool
	unlisted                                   bool
}

func standaloneStorePack(t *testing.T, work, version string, key ed25519.PrivateKey, exe []byte, opts standaloneStoreArchive) string {
	t.Helper()
	f, err := os.CreateTemp(work, "fixture-*.tgz")
	standaloneStoreMust(t, err)
	defer f.Close()
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	add := func(name string, mode int64, content []byte) {
		t.Helper()
		standaloneStoreMust(t, tw.WriteHeader(&tar.Header{Name: "package/" + name, Mode: mode, Size: int64(len(content)), Typeflag: tar.TypeReg}))
		_, err := tw.Write(content)
		standaloneStoreMust(t, err)
	}
	manifest := map[string]any{
		"name": e2ePlugin, "version": version,
		"alcove": map[string]any{
			"protocol": 1, "host": ">=0.1.0", "title": "Standalone E2E", "avatar": standaloneStoreAvatar,
			"capabilities": []string{"inbox"}, "profiles": []string{"personal"}, "skillDirs": []string{"skills"},
			"sidecar": map[string]string{"darwin": standaloneStoreExe, "linux": standaloneStoreExe},
		},
	}
	if opts.name != "" {
		manifest["name"] = opts.name
	}
	if opts.previews {
		manifest["alcove"].(map[string]any)["previews"] = []string{".docx"}
	}
	if opts.bundle {
		manifest["dsh"] = map[string]any{"bundle": map[string]string{"patch": "./cordis.patch.yml"}}
	}
	if opts.bundle || opts.engines {
		manifest["engines"] = map[string]string{"dsh": ">=0.2.1-rc.5 <0.3.0"}
	}
	if opts.dependency {
		manifest["dependencies"] = map[string]string{"fixture-dep": "1.0.0"}
		manifest["bundleDependencies"] = []string{"fixture-dep"}
	}
	if opts.unlisted {
		delete(manifest, "bundleDependencies")
	}
	data, err := json.Marshal(manifest)
	standaloneStoreMust(t, err)
	add("package.json", 0o644, data)
	if opts.bundle {
		add("cordis.patch.yml", 0o644, []byte("[]\n"))
	}
	if opts.bundled {
		add("node_modules/fixture-dep/package.json", 0644, []byte(`{"name":"fixture-dep","version":"1.0.0","main":"index.js"}`))
		add("node_modules/fixture-dep/index.js", 0644, []byte("module.exports = {};\n"))
	}

	add(standaloneStoreExe, 0o755, standaloneStoreLauncher(version))
	add("bin/sidecar-fixture", 0o755, exe)
	var avatar bytes.Buffer
	standaloneStoreMust(t, png.Encode(&avatar, image.NewRGBA(image.Rect(0, 0, 1, 1))))
	add(standaloneStoreAvatar, 0o644, avatar.Bytes())
	skill := fmt.Sprintf("---\nname: %s\ndescription: %s %s\n---\nStandalone fixture instructions.\n", standaloneStoreSkill, standaloneStoreSkillMark, version)
	add("skills/"+standaloneStoreSkill+"/SKILL.md", 0o644, []byte(skill))
	if opts.slow {
		// Bound the archive size on disk while leaving a measurable extraction
		// window after package.json has appeared and before the final entry.
		padding := make([]byte, 4<<20)
		for i := range 12 {
			add(fmt.Sprintf("padding/%02d", i), 0o644, padding)
		}
	}
	if opts.invalid != nil {
		standaloneStoreMust(t, tw.WriteHeader(opts.invalid))
		if opts.invalid.Size > 0 {
			_, err := tw.Write([]byte("test"))
			standaloneStoreMust(t, err)
		}
	}
	add(standaloneStoreTail, 0o644, []byte(version))
	standaloneStoreMust(t, tw.Close())
	standaloneStoreMust(t, gz.Close())
	standaloneStoreMust(t, f.Close())
	signature, err := sig.Sign(f.Name(), key)
	standaloneStoreMust(t, err)
	standaloneStoreMust(t, os.WriteFile(f.Name()+".sig", []byte(signature), 0o600))
	return f.Name()
}

// The version embedded in the extracted launcher proves which copy ran.
func standaloneStoreLauncher(version string) []byte {
	return fmt.Appendf(nil, "#!/bin/sh\nexport FAKE_PLUGIN_MODE=\nexport FAKE_PLUGIN_NAME='%s'\nexport FAKE_PLUGIN_CALLS='[{\"method\":\"inbox.post\",\"params\":{\"id\":\"store-%s\",\"kind\":\"message\",\"text\":\"%s\"}}]'\nexec \"${0%%/*}/sidecar-fixture\"\n", e2ePlugin, version, version)
}

type standaloneStoreCommands struct {
	dir, dsh, command string
}

func standaloneStoreTraps(t *testing.T, work string) standaloneStoreCommands {
	t.Helper()
	dir := filepath.Join(work, "tools")
	calls := filepath.Join(work, "unexpected-processes")
	standaloneStoreMust(t, os.Mkdir(dir, 0o700))
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s %%s\\n' \"$0\" \"$*\" >> %q\nexit 99\n", calls)
	for _, name := range []string{"node", "dsh", "pnpm"} {
		standaloneStoreMust(t, os.WriteFile(filepath.Join(dir, name), []byte(script), 0o700))
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Cleanup(func() {
		raw, err := os.ReadFile(calls)
		if !errors.Is(err, os.ErrNotExist) {
			t.Errorf("unexpected dsh/pnpm/Node process invocation: %s (%v)", raw, err)
		}
	})
	return standaloneStoreCommands{dir: dir, dsh: filepath.Join(dir, "dsh"), command: filepath.Join(dir, "node")}
}

type standaloneStoreInbox struct {
	plugin, id, text string
}

func standaloneStoreConfig(t *testing.T, work string, pub ed25519.PublicKey) (app.Config, <-chan standaloneStoreInbox) {
	t.Helper()
	traps := standaloneStoreTraps(t, work)
	inbox := make(chan standaloneStoreInbox, 8)
	return app.Config{
		DataDir: filepath.Join(work, "data"), AlcoveVersion: alcoveVersion, Node: traps.command,
		ToolDirs: []string{traps.dir}, TrustedKeys: []ed25519.PublicKey{pub}, Secrets: &memSecrets{m: map[string][]byte{}},
		Inbox: func(plugin string, raw json.RawMessage) error {
			var msg struct{ ID, Text string }
			if err := json.Unmarshal(raw, &msg); err != nil {
				return err
			}
			inbox <- standaloneStoreInbox{plugin: plugin, id: msg.ID, text: msg.Text}
			return nil
		},
	}, inbox
}

func standaloneStoreContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func standaloneStoreStart(t *testing.T, ctx context.Context, cfg app.Config) (*app.App, func()) {
	t.Helper()
	a, err := app.New(cfg)
	standaloneStoreMust(t, err)
	closed := false
	closeApp := func() {
		if !closed {
			closed = true
			a.Close()
		}
	}
	t.Cleanup(closeApp)
	standaloneStoreMust(t, a.Start(ctx))
	return a, closeApp
}

func standaloneStoreInstall(t *testing.T, ctx context.Context, a *app.App, archive, replaces string) *host.Installed {
	t.Helper()
	plan, err := a.PreparePlugin(ctx, archive)
	standaloneStoreMust(t, err)
	standaloneStorePlan(t, plan, replaces)
	rec, err := a.InstallPlugin(ctx, plan)
	standaloneStoreMust(t, err)
	return rec
}

func standaloneStorePlan(t *testing.T, plan *host.Plan, replaces string) {
	t.Helper()
	if plan == nil || !plan.OK() || plan.SignedBy != 0 || len(plan.Profiles) != 0 {
		t.Fatalf("expected accepted signature and no dsh profiles, got %+v", plan)
	}
	if replaces == "" && plan.Replaces != nil || replaces != "" && (plan.Replaces == nil || plan.Replaces.Version != replaces) {
		t.Fatalf("expected plan to replace %q, got %+v", replaces, plan.Replaces)
	}
}

func standaloneStoreRoot(h *host.Host) string {
	return filepath.Join(h.Dir, filepath.FromSlash(e2ePlugin))
}

func standaloneStoreCurrent(h *host.Host) string {
	return filepath.Join(standaloneStoreRoot(h), "current")
}

func standaloneStoreReadCurrent(h *host.Host) (host.Installed, error) {
	var rec host.Installed
	info, err := os.Lstat(standaloneStoreCurrent(h))
	if err != nil {
		return rec, err
	}
	if !info.Mode().IsRegular() {
		return rec, fmt.Errorf("current has mode %s, want a regular file", info.Mode())
	}
	raw, err := os.ReadFile(standaloneStoreCurrent(h))
	if err != nil {
		return rec, err
	}
	err = json.Unmarshal(raw, &rec)
	return rec, err
}

func standaloneStoreInstalled(t *testing.T, h *host.Host, rec host.Installed, version string, bundle bool) {
	t.Helper()
	wantDir := filepath.Join(standaloneStoreRoot(h), version)
	if rec.Name != e2ePlugin || rec.Version != version || rec.StoreDir != wantDir || h.PackageDir(rec) != wantDir ||
		rec.DshBundle != bundle || rec.DshPending != bundle || rec.SignedBy != 0 || rec.Incomplete ||
		!slices.Equal(rec.SkillDirs, []string{"skills"}) {
		t.Fatalf("unexpected installed record for %s: %+v", wantDir, rec)
	}
	marker, err := standaloneStoreReadCurrent(h)
	standaloneStoreMust(t, err)
	list, err := h.List()
	standaloneStoreMust(t, err)
	if len(list) != 1 || !standaloneStoreSameRecord(marker, rec) || !standaloneStoreSameRecord(list[0], rec) {
		t.Fatalf("marker and list disagree with the installed record: current=%+v list=%+v record=%+v", marker, list, rec)
	}
	exe := h.SidecarPath(rec)
	if exe != filepath.Join(wantDir, standaloneStoreExe) {
		t.Fatalf("sidecar path = %q, want executable in %s", exe, wantDir)
	}
	info, err := os.Stat(exe)
	standaloneStoreMust(t, err)
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("extracted sidecar is not executable: %s", info.Mode())
	}
	avatarPath := h.AvatarPath(rec)
	if avatarPath != filepath.Join(wantDir, standaloneStoreAvatar) {
		t.Fatalf("avatar path = %q, want PNG in %s", avatarPath, wantDir)
	}
	raw, err := os.ReadFile(avatarPath)
	standaloneStoreMust(t, err)
	avatar, err := png.Decode(bytes.NewReader(raw))
	standaloneStoreMust(t, err)
	if avatar.Bounds() != image.Rect(0, 0, 1, 1) {
		t.Fatalf("unexpected avatar bounds %v", avatar.Bounds())
	}
	tail, err := os.ReadFile(filepath.Join(wantDir, standaloneStoreTail))
	standaloneStoreMust(t, err)
	if string(tail) != version {
		t.Fatalf("opened the wrong version payload: %q", tail)
	}
}

func standaloneStoreSameRecord(a, b host.Installed) bool {
	return a.Name == b.Name && a.Version == b.Version && a.StoreDir == b.StoreDir && a.SHA256 == b.SHA256 &&
		a.DshBundle == b.DshBundle && a.DshPending == b.DshPending && a.Stored == b.Stored &&
		a.SignedBy == b.SignedBy && a.Incomplete == b.Incomplete && a.Removing == b.Removing && slices.Equal(a.DshPendingProfiles, b.DshPendingProfiles) && slices.Equal(a.SkillDirs, b.SkillDirs)
}

func standaloneStoreSidecar(t *testing.T, a *app.App, inbox <-chan standaloneStoreInbox, version string) int {
	t.Helper()
	select {
	case msg := <-inbox:
		want := standaloneStoreInbox{plugin: e2ePlugin, id: "store-" + version, text: version}
		if msg != want {
			t.Fatalf("actual inbox.post = %+v, want %+v", msg, want)
		}
	case <-time.After(5 * time.Second):
		st, _ := a.Sidecars.Status(e2ePlugin)
		t.Fatalf("sidecar %s did not call inbox.post: %+v", version, st)
	}
	// inbox.post can arrive before the asynchronous preinstall handshake
	// returns. Wait for the same Running assertion, without accepting Starting.
	deadline := time.Now().Add(5 * time.Second)
	st, ok := a.Sidecars.Status(e2ePlugin)
	for ok && st.State == sidecar.Starting && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		st, ok = a.Sidecars.Status(e2ePlugin)
	}
	pid := a.Sidecars.PID(e2ePlugin)
	if !ok || st.State != sidecar.Running || pid <= 0 {
		t.Fatalf("sidecar %s did not stay running: %+v (PID %d)", version, st, pid)
	}
	return pid
}

func standaloneStoreObserveCurrent(h *host.Host, done <-chan struct{}) error {
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	switched := false
	complete := func(rec host.Installed) error {
		tail, err := os.ReadFile(filepath.Join(rec.StoreDir, standaloneStoreTail))
		if err != nil || string(tail) != rec.Version {
			return fmt.Errorf("%s is current without its final archive entry: %q, %v", rec.Version, tail, err)
		}
		return nil
	}
	read := func() error {
		rec, err := standaloneStoreReadCurrent(h)
		if err != nil {
			return err
		}
		if rec.Name != e2ePlugin || rec.StoreDir != filepath.Join(standaloneStoreRoot(h), rec.Version) || rec.SHA256 == "" {
			return fmt.Errorf("partial or invalid current record: %+v", rec)
		}
		switch rec.Version {
		case standaloneStoreV1:
			if switched {
				return errors.New("current switched from v2 back to v1")
			}
			if err := complete(rec); err != nil {
				// The update may have committed and retired v1 since this read.
				latest, readErr := standaloneStoreReadCurrent(h)
				if readErr != nil {
					return readErr
				}
				if latest.Version != standaloneStoreV2 {
					return err
				}
				switched = true
				return complete(latest)
			}
		case standaloneStoreV2:
			switched = true
			return complete(rec)
		default:
			return fmt.Errorf("unexpected current version %q", rec.Version)
		}
		return nil
	}
	for {
		if err := read(); err != nil {
			return err
		}
		select {
		case <-done:
			if err := read(); err != nil {
				return err
			}
			if !switched {
				return errors.New("current still points to v1 after update")
			}
			return nil
		case <-ticker.C:
		}
	}
}

func standaloneStoreInterrupt(t *testing.T, ctx context.Context, h *host.Host, archive string, pub ed25519.PublicKey) {
	t.Helper()
	self, err := os.Executable()
	standaloneStoreMust(t, err)
	cmd := exec.CommandContext(ctx, self, "-test.run=^TestStandalonePluginInstallerProcess$", "-test.v")
	cmd.Env = append(os.Environ(), "ALCOVE_E2E_STORE_CHILD="+h.Dir, "ALCOVE_E2E_STORE_ARCHIVE="+archive, "ALCOVE_E2E_STORE_KEY="+hex.EncodeToString(pub))
	var log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &log, &log
	standaloneStoreMust(t, cmd.Start())
	wait := make(chan error, 1)
	go func() { wait <- cmd.Wait() }()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	timeout := time.NewTimer(15 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case err := <-wait:
			t.Fatalf("installer exited before interruption: %v\n%s", err, log.String())
		case <-timeout.C:
			_ = cmd.Process.Kill()
			<-wait
			t.Fatalf("installer never reached observable partial extraction\n%s", log.String())
		case <-ticker.C:
			stages, err := filepath.Glob(filepath.Join(standaloneStoreRoot(h), ".extract-*"))
			standaloneStoreMust(t, err)
			if len(stages) != 1 {
				continue
			}
			stage := stages[0]
			if _, err := os.Stat(filepath.Join(stage, "padding", "00")); err != nil {
				continue
			}
			if _, err := os.Stat(filepath.Join(stage, standaloneStoreTail)); !errors.Is(err, os.ErrNotExist) {
				continue
			}
			killErr := cmd.Process.Kill()
			exitErr := <-wait
			var exit *exec.ExitError
			if killErr != nil || !errors.As(exitErr, &exit) || exit.ProcessState.ExitCode() != -1 {
				t.Fatalf("installer was not killed during extraction: kill=%v wait=%v\n%s", killErr, exitErr, log.String())
			}
			// Check again after death. A process that won the race and finished
			// extraction before Kill is a failure of this scenario.
			info, err := os.Stat(filepath.Join(stage, "package.json"))
			standaloneStoreMust(t, err)
			if info.Size() == 0 {
				t.Fatal("no manifest was written before installer death")
			}
			standaloneStoreAbsent(t, filepath.Join(stage, standaloneStoreTail))
			t.Log("installer killed with extracted entries and before the final archive entry")
			return
		}
	}
}

// The test binary child invokes the ordinary host entry points on the parent's
// on-disk store. No signal or pause point is built into production extraction.
func TestStandalonePluginInstallerProcess(t *testing.T) {
	dir := os.Getenv("ALCOVE_E2E_STORE_CHILD")
	if dir == "" {
		t.Skip("installer subprocess entry point")
	}
	pub, err := hex.DecodeString(os.Getenv("ALCOVE_E2E_STORE_KEY"))
	standaloneStoreMust(t, err)
	h := &host.Host{Dir: dir, AlcoveVersion: alcoveVersion, GOOS: runtime.GOOS, TrustedKeys: []ed25519.PublicKey{ed25519.PublicKey(pub)}}
	ctx := standaloneStoreContext(t)
	plan, err := h.Prepare(ctx, os.Getenv("ALCOVE_E2E_STORE_ARCHIVE"))
	standaloneStoreMust(t, err)
	standaloneStorePlan(t, plan, standaloneStoreV1)
	_, err = h.Install(ctx, plan)
	standaloneStoreMust(t, err)
	t.Fatal("interrupted update unexpectedly committed")
}

func standaloneStoreFirstRequest(t *testing.T, bodies []string, prompt, skillFile string) {
	t.Helper()
	if len(bodies) == 0 {
		t.Fatal("the local provider received no Index model request")
	}
	var first struct {
		Messages []struct {
			Role    string
			Content json.RawMessage
		}
	}
	standaloneStoreMust(t, json.Unmarshal([]byte(bodies[0]), &first))
	var system, user strings.Builder
	for _, msg := range first.Messages {
		var content string
		if err := json.Unmarshal(msg.Content, &content); err != nil {
			content = string(msg.Content)
		}
		switch msg.Role {
		case "system", "developer":
			system.WriteString(content)
		case "user":
			user.WriteString(content)
		}
	}
	if !strings.Contains(user.String(), prompt) || !strings.Contains(system.String(), standaloneStoreSkill) ||
		!strings.Contains(system.String(), standaloneStoreSkillMark) || !strings.Contains(system.String(), skillFile) {
		t.Fatalf("first Index provider request lacks the prompt or installed skill catalog entry %q", skillFile)
	}
}

func standaloneStoreReject(t *testing.T, name string, pub ed25519.PublicKey, key ed25519.PrivateKey, exe []byte) {
	t.Helper()
	ctx := standaloneStoreContext(t)
	work := shortTemp(t)
	cfg, _ := standaloneStoreConfig(t, work, pub)
	a, _ := standaloneStoreStart(t, ctx, cfg)
	absolute := filepath.Join(work, "escaped-absolute")
	relative := filepath.Join(work, "escaped-relative")
	var opts standaloneStoreArchive
	switch name {
	case "absolute":
		opts.invalid = &tar.Header{Name: absolute, Typeflag: tar.TypeReg, Mode: 0o644, Size: 4}
	case "traversal":
		opts.invalid = &tar.Header{Name: "package/../escaped-relative", Typeflag: tar.TypeReg, Mode: 0o644, Size: 4}
	case "symlink":
		opts.invalid = &tar.Header{Name: "package/symlink", Typeflag: tar.TypeSymlink, Linkname: "package.json", Mode: 0o777}
	case "hardlink":
		opts.invalid = &tar.Header{Name: "package/hardlink", Typeflag: tar.TypeLink, Linkname: "package/package.json", Mode: 0o644}
	case "unbundled-dependency":
		opts.dependency = true
	default:
		t.Fatalf("unknown rejection case %q", name)
	}
	archive := standaloneStorePack(t, work, standaloneStoreV1, key, exe, opts)
	plan, err := a.PreparePlugin(ctx, archive)
	if opts.dependency {
		standaloneStoreMust(t, err)
		standaloneStoreMust(t, expectProblem(plan, "dependencies"))
		_, err = a.InstallPlugin(ctx, plan)
		var step *host.StepError
		if !errors.As(err, &step) || step.Step != "check" {
			t.Fatalf("expected install to reject the invalid dependency plan, got %v", err)
		}
	} else {
		var step *host.StepError
		if !errors.As(err, &step) || step.Step != "inspect" || !strings.Contains(step.Error(), filepath.Base(opts.invalid.Name)) {
			t.Fatalf("expected signed archive entry %q to fail inspection, got %v", opts.invalid.Name, err)
		}
	}
	standaloneStoreEmpty(t, a.Plugins)
	standaloneStoreAbsent(t, absolute, relative)
	standaloneStoreMust(t, noProfiles(a.CLI.Home))
	standaloneStoreMust(t, filepath.WalkDir(a.Plugins.Dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == a.Plugins.Dir || entry.IsDir() && (path == filepath.Join(a.Plugins.Dir, "staging") || path == filepath.Join(a.Plugins.Dir, "packages")) {
			return nil
		}
		return fmt.Errorf("rejected package left %s", path)
	}))
}

func standaloneStoreEmpty(t *testing.T, h *host.Host) {
	t.Helper()
	list, err := h.List()
	standaloneStoreMust(t, err)
	if len(list) != 0 {
		t.Fatalf("plugin records remain: %+v", list)
	}
}

func standaloneStoreAbsent(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if path == "" {
			continue
		}
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("expected %s to be absent, got %v", path, err)
		}
	}
}

func standaloneStoreMust(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func standaloneStoreWriteLegacy(t *testing.T, dir, archive string, digest []byte) host.Installed {
	t.Helper()
	legacy := host.Installed{
		Name: e2ePlugin, Version: standaloneStoreV1, SHA256: hex.EncodeToString(digest),
		Stored: archive, Profiles: []string{"ws-legacy"}, Targets: []string{"personal"},
		Capabilities: []string{"inbox"}, Sidecar: standaloneStoreExe, Avatar: standaloneStoreAvatar,
		Title: "Standalone E2E", SignedBy: 0, InstalledAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}
	raw, err := json.Marshal(map[string]host.Installed{e2ePlugin: legacy})
	standaloneStoreMust(t, err)
	standaloneStoreMust(t, os.WriteFile(filepath.Join(dir, "installed.json"), raw, 0o600))
	return legacy
}

func standaloneStoreMissingArchive(t *testing.T, pub ed25519.PublicKey, key ed25519.PrivateKey, exe []byte) {
	t.Helper()
	ctx := standaloneStoreContext(t)
	work := shortTemp(t)
	cfg, inbox := standaloneStoreConfig(t, work, pub)
	a, closeApp := standaloneStoreStart(t, ctx, cfg)
	closeApp()
	keptDir := filepath.Join(a.Plugins.Dir, "packages")
	standaloneStoreMust(t, os.MkdirAll(keptDir, 0o755))
	kept := standaloneStorePack(t, keptDir, standaloneStoreV1, key, exe, standaloneStoreArchive{bundle: true})
	digest, err := sig.Digest(kept)
	standaloneStoreMust(t, err)
	legacy := standaloneStoreWriteLegacy(t, a.Plugins.Dir, kept, digest)
	standaloneStoreMust(t, os.Remove(kept))
	standaloneStoreMust(t, os.Remove(kept+".sig"))

	legacyDir := a.CLI.PackageDir(host.StoreProfile, e2ePlugin)
	bin := filepath.Join(legacyDir, "bin")
	standaloneStoreMust(t, os.MkdirAll(bin, 0o755))
	standaloneStoreMust(t, os.WriteFile(filepath.Join(bin, "sidecar"), standaloneStoreLauncher(standaloneStoreV1), 0o755))
	standaloneStoreMust(t, os.WriteFile(filepath.Join(bin, "sidecar-fixture"), exe, 0o755))

	a, _ = standaloneStoreStart(t, ctx, cfg)
	list, err := a.Plugins.List()
	standaloneStoreMust(t, err)
	if len(list) != 1 || !standaloneStoreSameRecord(list[0], legacy) || !slices.Equal(list[0].Profiles, legacy.Profiles) ||
		a.Plugins.PackageDir(list[0]) != legacyDir {
		t.Fatalf("missing archive lost the legacy record or profile fallback: %+v", list)
	}
	standaloneStoreAbsent(t, standaloneStoreRoot(a.Plugins), kept)
	standaloneStoreSidecar(t, a, inbox, standaloneStoreV1)
	raw, err := os.ReadFile(filepath.Join(a.Layout.Logs(), "plugins.log"))
	standaloneStoreMust(t, err)
	if !strings.Contains(string(raw), "store migration skipped") || !strings.Contains(string(raw), e2ePlugin) {
		t.Fatal("missing archive was not diagnosed in plugins.log")
	}
}

func standaloneStorePendingBundle(t *testing.T, r *report, pub ed25519.PublicKey, key ed25519.PrivateKey, exe []byte) {
	t.Helper()
	node, dshBin := os.Getenv("ALCOVE_E2E_NODE"), os.Getenv("ALCOVE_E2E_DSH")
	if node == "" || dshBin == "" {
		t.Skip("set ALCOVE_E2E_NODE and ALCOVE_E2E_DSH for the lazy profile case")
	}
	for _, path := range []string{node, dshBin} {
		_, err := os.Stat(path)
		standaloneStoreMust(t, err)
	}
	ctx := standaloneStoreContext(t)
	work := shortTemp(t)
	systemPath := os.Getenv("PATH")
	cfg, inbox := standaloneStoreConfig(t, work, pub)
	model, err := fakeopenai.Start()
	standaloneStoreMust(t, err)
	defer model.Close()
	a, closeApp := standaloneStoreStart(t, ctx, cfg)
	cred, err := a.Creds.AddCustom("pending bundle fixture", model.URL+"/v1", "openai-completions", "e2e-local-fixture", "e2e-chat-model")
	standaloneStoreMust(t, err)
	standaloneStoreMust(t, a.SaveSettings(app.Settings{DefaultCredential: cred.ID}))
	workspace := filepath.Join(work, "workspace")
	standaloneStoreMust(t, os.Mkdir(workspace, 0o700))
	ws, err := a.CreateWorkspace(ctx, "Existing standalone workspace", workspace)
	standaloneStoreMust(t, err)
	workspace2 := filepath.Join(work, "workspace2")
	standaloneStoreMust(t, os.Mkdir(workspace2, 0700))
	ws2, err := a.CreateWorkspace(ctx, "Second standalone workspace", workspace2)
	standaloneStoreMust(t, err)
	archive := standaloneStorePack(t, work, standaloneStoreV1, key, exe, standaloneStoreArchive{bundle: true, previews: true})
	rec := standaloneStoreInstall(t, ctx, a, archive, "")
	standaloneStoreInstalled(t, a.Plugins, *rec, standaloneStoreV1, true)
	standaloneStoreSidecar(t, a, inbox, standaloneStoreV1)
	standaloneStoreMust(t, noProfiles(a.CLI.Home))
	standaloneStoreMust(t, os.Remove(archive))
	closeApp()
	// Old releases stored only the plugin bool. Read/migration must seed both
	// concrete profiles, then persist completion individually.
	raw, err := os.ReadFile(standaloneStoreCurrent(a.Plugins))
	standaloneStoreMust(t, err)
	var oldRecord map[string]any
	standaloneStoreMust(t, json.Unmarshal(raw, &oldRecord))
	delete(oldRecord, "dshPendingProfiles")
	raw, err = json.Marshal(oldRecord)
	standaloneStoreMust(t, err)
	standaloneStoreMust(t, os.WriteFile(standaloneStoreCurrent(a.Plugins), raw, 0600))

	t.Setenv("PATH", systemPath)
	var nodeCalls string
	cfg.Node, nodeCalls = standaloneNode(t, work, node)
	cfg.DSHBin = dshBin
	cfg.ToolDirs = nil
	if toolDir := os.Getenv("ALCOVE_E2E_TOOLDIR"); toolDir != "" {
		cfg.ToolDirs = []string{toolDir}
	}
	cfg.BridgeTgz, err = packDir(filepath.Join("..", "bridge"), work)
	standaloneStoreMust(t, err)
	a, closeApp = standaloneStoreStart(t, ctx, cfg)
	standaloneStoreInstalled(t, a.Plugins, *rec, standaloneStoreV1, true)
	standaloneStoreSidecar(t, a, inbox, standaloneStoreV1)
	standaloneStoreMust(t, noProfiles(a.CLI.Home))

	proc, err := a.OpenWorkspaceRuntime(ctx, ws.ID, alrt.KindDSH)
	standaloneStoreMust(t, err)
	manifest, err := a.CLI.ReadProfile(ws.Profile)
	standaloneStoreMust(t, err)
	if proc.Spec.Kind != alrt.KindDSH || !manifest.HasBundle(e2ePlugin) || !manifest.HasDependency(e2ePlugin) {
		t.Fatalf("first dsh launch did not install the bundle in profile %s", ws.Profile)
	}
	list, err := a.Plugins.List()
	standaloneStoreMust(t, err)
	current, err := standaloneStoreReadCurrent(a.Plugins)
	standaloneStoreMust(t, err)
	if len(list) != 1 || !standaloneStoreSameRecord(list[0], current) || !current.DshBundle || !current.DshPending || !slices.Equal(current.DshPendingProfiles, []string{ws2.Profile}) ||
		!slices.Equal(current.Profiles, []string{ws.Profile}) || !slices.Equal(list[0].Profiles, current.Profiles) || current.StoreDir != rec.StoreDir {
		t.Fatalf("lazy attachment did not retain only the second pending profile: current=%+v list=%+v", current, list)
	}
	profileManifest := filepath.Join(a.CLI.ProfileDir(ws.Profile), "package.json")
	before, err := os.Stat(profileManifest)
	standaloneStoreMust(t, err)
	marker, err := os.ReadFile(standaloneStoreCurrent(a.Plugins))
	standaloneStoreMust(t, err)
	callsBefore, err := os.ReadFile(nodeCalls)
	standaloneStoreMust(t, err)
	proc.Hold(true)
	reopened, err := a.OpenWorkspaceRuntime(ctx, ws.ID, alrt.KindDSH)
	standaloneStoreMust(t, err)
	after, err := os.Stat(profileManifest)
	standaloneStoreMust(t, err)
	afterMarker, err := os.ReadFile(standaloneStoreCurrent(a.Plugins))
	standaloneStoreMust(t, err)
	callsAfter, err := os.ReadFile(nodeCalls)
	standaloneStoreMust(t, err)
	if !bytes.Equal(callsBefore, callsAfter) {
		t.Fatal("reopening validated profile invoked dsh/Node again")
	}
	if reopened != proc || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) || !bytes.Equal(marker, afterMarker) {
		t.Fatal("reopening validated profile changed its installation while second profile was pending")
	}
	_, err = a.OpenWorkspaceRuntime(ctx, ws2.ID, alrt.KindDSH)
	standaloneStoreMust(t, err)
	current, err = standaloneStoreReadCurrent(a.Plugins)
	standaloneStoreMust(t, err)
	if current.DshPending || len(current.DshPendingProfiles) != 0 || !slices.Contains(current.Profiles, ws2.Profile) {
		t.Fatalf("second launch did not finish pending profiles: %+v", current)
	}
	standaloneStoreAbsent(t, a.CLI.ProfileDir(host.StoreProfile))
	const prompt = "STANDALONE-PENDING-BUNDLE-FIRST-TURN"
	const session = "chat-pending-bundle"
	_, err = proc.PromptText(ctx, session, prompt)
	standaloneStoreMust(t, err)
	standaloneStoreMust(t, proc.Wait(ctx, session))
	bodies := model.Bodies()
	if len(bodies) == 0 || !strings.Contains(bodies[0], prompt) {
		t.Fatal("newly attached dsh runtime did not send the first model prompt")
	}
	closeApp()
	standaloneStoreCase(t, r, "offline-removal-reinstall-and-resume", func(t *testing.T) {
		cfg.DSHBin = ""
		cfg.IndexBin, cfg.RuntimeModules = os.Getenv("ALCOVE_E2E_INDEX_BIN"), os.Getenv("ALCOVE_RUNTIME_MODULES")
		a, closeApp = standaloneStoreStart(t, ctx, cfg)
		standaloneStoreSidecar(t, a, inbox, standaloneStoreV1)
		standaloneStoreMust(t, a.UninstallPlugin(ctx, e2ePlugin))
		removing, err := standaloneStoreReadCurrent(a.Plugins)
		standaloneStoreMust(t, err)
		if !removing.Removing || !removing.Incomplete || len(removing.Profiles) != 2 {
			t.Fatalf("offline uninstall lost ownership: %+v", removing)
		}
		standaloneStoreEmpty(t, a.Plugins)
		if a.Sidecars.PID(e2ePlugin) != 0 || a.Previews(ws.ID, "document.docx") || a.RestartPlugin(ctx, e2ePlugin) == nil {
			t.Fatal("pending removal still enables plugin services")
		}
		closeApp()
		a, closeApp = standaloneStoreStart(t, ctx, cfg)
		standaloneStoreEmpty(t, a.Plugins)
		if a.Sidecars.PID(e2ePlugin) != 0 || a.Previews(ws.ID, "document.docx") {
			t.Fatal("restart enabled a removing plugin")
		}
		// Without dsh, Index is the only runtime that could mount the skills.
		if cfg.IndexBin != "" && cfg.RuntimeModules != "" {
			indexProc, err := a.OpenWorkspaceRuntime(ctx, ws.ID, alrt.KindIndex)
			standaloneStoreMust(t, err)
			for _, value := range indexProc.Spec.Env {
				if strings.Contains(value, rec.StoreDir) {
					t.Fatal("pending removal still mounts plugin skills")
				}
			}
			standaloneStoreMust(t, indexProc.Stop(0))
		} else {
			t.Log("ALCOVE_E2E_INDEX_BIN or ALCOVE_RUNTIME_MODULES unset: skill-mount check skipped")
		}
		// Identical archive bytes allow the same version to resume; use the retained
		// signed archive to avoid changing a version's immutable payload.
		signature, err := sig.Sign(rec.Stored, key)
		standaloneStoreMust(t, err)
		standaloneStoreMust(t, os.WriteFile(rec.Stored+".sig", []byte(signature), 0600))
		plan, err := a.PreparePlugin(ctx, rec.Stored)
		standaloneStoreMust(t, err)
		if !plan.OK() || plan.Replaces == nil || !plan.Replaces.Removing {
			t.Fatalf("offline reinstall cannot take ownership: %+v", plan)
		}
		_, err = a.InstallPlugin(ctx, plan)
		standaloneStoreMust(t, err)
		standaloneStoreSidecar(t, a, inbox, standaloneStoreV1)
		standaloneStoreMust(t, a.UninstallPlugin(ctx, e2ePlugin))
		closeApp()
		cfg.DSHBin = dshBin
		a, closeApp = standaloneStoreStart(t, ctx, cfg)
		standaloneStoreEmpty(t, a.Plugins)
		plan, err = a.PreparePlugin(ctx, rec.Stored)
		standaloneStoreMust(t, err)
		if !plan.OK() || plan.Replaces == nil || !plan.Replaces.Removing {
			t.Fatalf("online reinstall mistakes owned profiles for manual packages: %+v", plan)
		}
		_, err = a.InstallPlugin(ctx, plan)
		standaloneStoreMust(t, err)
		standaloneStoreSidecar(t, a, inbox, standaloneStoreV1)
		current, err = standaloneStoreReadCurrent(a.Plugins)
		standaloneStoreMust(t, err)
		if current.Removing || current.Incomplete || current.DshPending || !current.DshStore {
			t.Fatalf("online reinstall did not finish: %+v", current)
		}
		closeApp()
		cfg.DSHBin = ""
		a, closeApp = standaloneStoreStart(t, ctx, cfg)
		standaloneStoreSidecar(t, a, inbox, standaloneStoreV1)
		standaloneStoreMust(t, a.UninstallPlugin(ctx, e2ePlugin))
		closeApp()
		cfg.DSHBin = dshBin
		a, closeApp = standaloneStoreStart(t, ctx, cfg)
		standaloneStoreEmpty(t, a.Plugins)
		_, err = a.OpenWorkspaceRuntime(ctx, ws.ID, alrt.KindDSH)
		standaloneStoreMust(t, err)
		for _, profile := range []string{ws.Profile, ws2.Profile, host.StoreProfile} {
			manifest, err := a.CLI.ReadProfile(profile)
			standaloneStoreMust(t, err)
			if manifest.HasBundle(e2ePlugin) || manifest.HasDependency(e2ePlugin) {
				t.Fatalf("lazy removal left bundle in %s", profile)
			}
		}
		standaloneStoreEmpty(t, a.Plugins)
		standaloneStoreAbsent(t, standaloneStoreCurrent(a.Plugins), rec.StoreDir, rec.Stored)
		closeApp()
	})
	// A fresh lazy install owns only workspace profiles. Preserve a manual
	// same-name package later put into the compatibility store.
	cfg.DSHBin = ""
	a, closeApp = standaloneStoreStart(t, ctx, cfg)
	fresh := standaloneStorePack(t, work, standaloneStoreV1, key, exe, standaloneStoreArchive{bundle: true})
	standaloneStoreInstall(t, ctx, a, fresh, "")
	standaloneStoreSidecar(t, a, inbox, standaloneStoreV1)
	closeApp()
	cfg.DSHBin = dshBin
	a, _ = standaloneStoreStart(t, ctx, cfg)
	standaloneStoreSidecar(t, a, inbox, standaloneStoreV1)
	_, err = a.OpenWorkspaceRuntime(ctx, ws.ID, alrt.KindDSH)
	standaloneStoreMust(t, err)
	manual := []byte(`{"dependencies":{"@precinct/alcove-e2e":"manual-reference"},"dsh":{"profile":{"bundles":["@precinct/alcove-e2e"]}}}`)
	manualPath := filepath.Join(a.CLI.ProfileDir(host.StoreProfile), "package.json")
	standaloneStoreMust(t, os.MkdirAll(filepath.Dir(manualPath), 0755))
	standaloneStoreMust(t, os.WriteFile(manualPath, manual, 0644))
	standaloneStoreMust(t, a.UninstallPlugin(ctx, e2ePlugin))
	stillManual, err := os.ReadFile(manualPath)
	standaloneStoreMust(t, err)
	if !bytes.Equal(manual, stillManual) {
		t.Fatal("uninstall changed the unowned compatibility profile")
	}
}

func standaloneStoreVersionAlias(t *testing.T, pub ed25519.PublicKey, key ed25519.PrivateKey, exe []byte) {
	t.Helper()
	const activeVersion, aliasVersion = "1.0.0-RC", "1.0.0-rc"
	ctx := standaloneStoreContext(t)
	work := shortTemp(t)
	cfg, inbox := standaloneStoreConfig(t, work, pub)
	a, _ := standaloneStoreStart(t, ctx, cfg)
	old := standaloneStoreInstall(t, ctx, a, standaloneStorePack(t, work, activeVersion, key, exe, standaloneStoreArchive{}), "")
	standaloneStoreSidecar(t, a, inbox, activeVersion)
	active, err := os.Stat(old.StoreDir)
	standaloneStoreMust(t, err)
	alias, err := os.Stat(filepath.Join(standaloneStoreRoot(a.Plugins), aliasVersion))
	if errors.Is(err, os.ErrNotExist) {
		t.Skip("the store filesystem distinguishes case in version directories")
	}
	standaloneStoreMust(t, err)
	if !os.SameFile(active, alias) {
		t.Fatal("version alias did not resolve to the active inode")
	}
	before, err := os.ReadFile(standaloneStoreCurrent(a.Plugins))
	standaloneStoreMust(t, err)

	archive := standaloneStorePack(t, work, aliasVersion, key, exe, standaloneStoreArchive{})
	plan, err := a.PreparePlugin(ctx, archive)
	standaloneStoreMust(t, err)
	standaloneStorePlan(t, plan, activeVersion)
	_, err = a.InstallPlugin(ctx, plan)
	var step *host.StepError
	if !errors.As(err, &step) || step.Step != "store" || !strings.Contains(step.Error(), "aliases the current store") {
		t.Fatalf("expected version alias rejection, got %v", err)
	}
	after, err := os.ReadFile(standaloneStoreCurrent(a.Plugins))
	standaloneStoreMust(t, err)
	stillActive, err := os.Stat(old.StoreDir)
	standaloneStoreMust(t, err)
	if !bytes.Equal(before, after) || !os.SameFile(active, stillActive) {
		t.Fatal("alias attempt changed the active record or inode")
	}
	standaloneStoreInstalled(t, a.Plugins, *old, activeVersion, false)
	standaloneStoreSidecar(t, a, inbox, activeVersion)
}

func standaloneStoreWaitAbsent(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("runtime exit did not reclaim %s", path)
}

func standaloneStoreBoundaries(t *testing.T, pub ed25519.PublicKey, key ed25519.PrivateKey, exe []byte) {
	ctx := standaloneStoreContext(t)
	work := shortTemp(t)
	cfg, _ := standaloneStoreConfig(t, work, pub)
	a, _ := standaloneStoreStart(t, ctx, cfg)
	names := []string{"packages.", "packages ", "@scope./name", "@scope /name", "@scope/name.", "@scope/name ",
		// Entries Alcove keeps under plugins/ itself.
		"packages", "staging", "installed.json", "preinstalled.json", "task-grants.json", "Task-Grants.json", "inbox", "settings"}
	for _, base := range []string{"CON", "PRN", "AUX", "NUL", "COM1", "COM9", "LPT1", "LPT9"} {
		names = append(names, base, strings.ToLower(base)+".txt", "@"+base+"/name", "@scope/"+base+".json")
	}
	for _, name := range names {
		archive := standaloneStorePack(t, work, standaloneStoreV1, key, exe, standaloneStoreArchive{name: name})
		plan, err := a.PreparePlugin(ctx, archive)
		standaloneStoreMust(t, err)
		standaloneStoreMust(t, expectProblem(plan, "name"))
		if _, err := a.InstallPlugin(ctx, plan); err == nil {
			t.Fatalf("accepted Windows alias %q", name)
		}
	}
	for _, version := range []string{"1.0.0.", "1.0.0 ", "CON", "nul.json", "COM1", "LPT9.txt"} {
		plan, err := a.PreparePlugin(ctx, standaloneStorePack(t, work, version, key, exe, standaloneStoreArchive{}))
		standaloneStoreMust(t, err)
		standaloneStoreMust(t, expectProblem(plan, "version"))
		if _, err := a.InstallPlugin(ctx, plan); err == nil {
			t.Fatalf("accepted directory version %q", version)
		}
	}
	standaloneStoreEmpty(t, a.Plugins)
	rec := standaloneStoreInstall(t, ctx, a, standaloneStorePack(t, work, standaloneStoreV1, key, exe, standaloneStoreArchive{}), "")
	original, err := os.ReadFile(standaloneStoreCurrent(a.Plugins))
	standaloneStoreMust(t, err)
	archive, err := os.ReadFile(rec.Stored)
	standaloneStoreMust(t, err)
	for _, outside := range []string{filepath.Join(a.Plugins.Dir, "packages", "1.0.0"), filepath.Join(a.Plugins.Dir, "1.0.0"), standaloneStoreRoot(a.Plugins)} {
		corrupt := *rec
		corrupt.StoreDir = outside
		raw, err := json.Marshal(corrupt)
		standaloneStoreMust(t, err)
		standaloneStoreMust(t, os.WriteFile(standaloneStoreCurrent(a.Plugins), raw, 0600))
		err = a.Plugins.Uninstall(ctx, e2ePlugin)
		if err == nil || !strings.Contains(err.Error(), "refusing store deletion") {
			t.Fatalf("unsafe uninstall path %s: %v", outside, err)
		}
		after, err := os.ReadFile(rec.Stored)
		standaloneStoreMust(t, err)
		if !bytes.Equal(archive, after) {
			t.Fatal("unsafe uninstall changed shared archive")
		}
		_, err = os.Stat(filepath.Join(rec.StoreDir, standaloneStoreTail))
		standaloneStoreMust(t, err)
	}
	standaloneStoreMust(t, os.WriteFile(standaloneStoreCurrent(a.Plugins), original, 0600))
	standaloneStoreMust(t, a.UninstallPlugin(ctx, e2ePlugin))
	standaloneStoreEmpty(t, a.Plugins)
}

func standaloneStoreLegacyDependency(t *testing.T, pub ed25519.PublicKey, key ed25519.PrivateKey, exe []byte, unlisted bool) {
	ctx := standaloneStoreContext(t)
	work := shortTemp(t)
	cfg, inbox := standaloneStoreConfig(t, work, pub)
	a, closeApp := standaloneStoreStart(t, ctx, cfg)
	closeApp()
	keptDir := filepath.Join(a.Plugins.Dir, "packages")
	standaloneStoreMust(t, os.MkdirAll(keptDir, 0755))
	kept := standaloneStorePack(t, keptDir, standaloneStoreV1, key, exe, standaloneStoreArchive{bundle: true, dependency: true, bundled: unlisted, unlisted: unlisted})
	digest, err := sig.Digest(kept)
	standaloneStoreMust(t, err)
	standaloneStoreWriteLegacy(t, a.Plugins.Dir, kept, digest)
	legacyDir := a.CLI.PackageDir(host.StoreProfile, e2ePlugin)
	standaloneStoreMust(t, os.MkdirAll(filepath.Join(legacyDir, "bin"), 0755))
	standaloneStoreMust(t, os.WriteFile(filepath.Join(legacyDir, standaloneStoreExe), standaloneStoreLauncher(standaloneStoreV1), 0755))
	standaloneStoreMust(t, os.WriteFile(filepath.Join(legacyDir, "bin", "sidecar-fixture"), exe, 0755))
	a, closeApp = standaloneStoreStart(t, ctx, cfg)
	recs, err := a.Plugins.List()
	standaloneStoreMust(t, err)
	if len(recs) != 1 || recs[0].StoreDir != "" || recs[0].LegacyCheckedVersion != standaloneStoreV1 || a.Plugins.PackageDir(recs[0]) != legacyDir {
		t.Fatalf("migration lost legacy dependency state: %+v", recs)
	}
	standaloneStoreSidecar(t, a, inbox, standaloneStoreV1)
	standaloneStoreAbsent(t, standaloneStoreRoot(a.Plugins))
	logPath := filepath.Join(a.Layout.Logs(), "plugins.log")
	raw, err := os.ReadFile(logPath)
	standaloneStoreMust(t, err)
	if !strings.Contains(string(raw), e2ePlugin) || !strings.Contains(string(raw), "fixture-dep") || !strings.Contains(string(raw), "self-contained dependency check") {
		t.Fatalf("missing dependency migration diagnostic: %s", raw)
	}
	before, err := os.ReadFile(filepath.Join(a.Plugins.Dir, "installed.json"))
	standaloneStoreMust(t, err)
	closeApp()
	a, _ = standaloneStoreStart(t, ctx, cfg)
	standaloneStoreSidecar(t, a, inbox, standaloneStoreV1)
	after, err := os.ReadFile(filepath.Join(a.Plugins.Dir, "installed.json"))
	standaloneStoreMust(t, err)
	raw, err = os.ReadFile(logPath)
	standaloneStoreMust(t, err)
	if !bytes.Equal(before, after) || strings.Count(string(raw), "self-contained dependency check") != 1 {
		t.Fatal("restart repeated failed dependency migration")
	}
	standaloneStoreAbsent(t, standaloneStoreRoot(a.Plugins))
}
