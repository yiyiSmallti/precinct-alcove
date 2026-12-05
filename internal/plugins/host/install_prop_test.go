//go:build !windows

package host

import (
	"context"
	"encoding/hex"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"pgregory.net/rapid"

	"github.com/yiyiSmallti/precinct-alcove/internal/dsh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/pkg"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
)

// faultyDsh is stubDsh with injectable faults: an add to a profile listed in
// $FAIL_ADD changes the manifest and then fails (a half-done add), the
// boot check (--profile) fails for profiles in $BROKEN, and every remove
// fails while $STUCK exists.
const faultyDsh = `
home="$DSH_HOME"
case "$1" in
--version) echo 0.2.1-rc.5 ;;
plugin)
  prof="$3"; dir="$home/profiles/$prof"; mkdir -p "$dir"
  if [ "$4" = add ]; then
    printf '{"dependencies":{"@x/p":"file:%s"},"dsh":{"profile":{"bundles":["@x/p"]}}}' "$5" > "$dir/package.json"
    case ":$FAIL_ADD:" in *":$prof:"*) echo "add failed half-way" >&2; exit 1 ;; esac
  else
    [ -e "$STUCK" ] && { echo "remove failed" >&2; exit 1; }
    echo '{}' > "$dir/package.json"
  fi ;;
--profile) case ":$BROKEN:" in *":$2:"*) echo "bad patch" >&2; exit 1 ;; esac ;;
esac
`

// TestProp_InstallRollsBackOrKeepsAnIncompleteRecord: over random target
// profiles, hand-installed copies, adds that fail half-way, profiles whose
// boot check fails and removes that fail, an install followed by an
// uninstall (with removes failing or not) keeps the store and the records
// consistent with the profiles:
//   - a profile that already has the package outside Alcove makes the install
//     refuse at the check, and that profile's manifest is left byte-for-byte;
//   - a successful install records a complete package that every target and
//     the store profile has;
//   - a failed install either rolls back fully (no record, no profile left
//     referencing the package, the half-changed profile included, no stored
//     archive) or, when the rollback itself fails, keeps an incomplete record
//     that names every profile still referencing it and does not satisfy
//     another package's requires;
//   - an uninstall that fails leaves an incomplete record; one that succeeds
//     leaves no record and no profile referencing the package.
//
// Covers 4b77750 (refuse hand-installed copies, mark partial uninstalls),
// e8d7120 (roll back the profile whose add failed; leftovers do not satisfy
// requires), 75bbff2 (uninstall marks the record incomplete before removing)
// and the rollback half of fbf3a80.
func TestProp_InstallRollsBackOrKeepsAnIncompleteRecord(t *testing.T) {
	if f := flag.Lookup("rapid.checks"); f != nil && f.Value.String() == "100" {
		f.Value.Set("50") // each check runs dozens of shell processes
		defer f.Value.Set("100")
	}
	outer := t
	rapid.Check(t, func(t *rapid.T) {
		dir, err := os.MkdirTemp(outer.TempDir(), "inst")
		if err != nil {
			t.Fatal(err)
		}
		script := filepath.Join(dir, "dsh.sh")
		os.WriteFile(script, []byte(faultyDsh), 0o755)
		stuck := filepath.Join(dir, "stuck")

		targets := rapid.SliceOfNDistinct(rapid.SampledFrom([]string{"w1", "w2", "w3"}), 0, 3, rapid.ID[string]).Draw(t, "targets")
		all := append([]string{StoreProfile}, targets...)
		none := rapid.Just("")
		hand := rapid.OneOf(none, none, rapid.SampledFrom(all)).Draw(t, "handInstalledIn")
		failAdd := rapid.OneOf(none, rapid.SampledFrom(all)).Draw(t, "addFailsIn")
		broken := ""
		if len(targets) > 0 {
			broken = rapid.OneOf(none, rapid.SampledFrom(targets)).Draw(t, "bootFailsIn")
		}
		stuckInstall := rapid.Bool().Draw(t, "removesFailDuringInstall")
		stuckUninstall := rapid.Bool().Draw(t, "removesFailDuringUninstall")
		setStuck := func(on bool) {
			if on {
				os.WriteFile(stuck, nil, 0o644)
			} else {
				os.Remove(stuck)
			}
		}

		cli := &dsh.CLI{Node: "/bin/sh", Bin: script, Home: filepath.Join(dir, "home"),
			Env: []string{"STUCK=" + stuck, "FAIL_ADD=" + failAdd, "BROKEN=" + broken}}
		h := &Host{DSH: cli, Dir: filepath.Join(dir, "plugins"), AlcoveVersion: "0.1.0", GOOS: "linux"}

		manual := `{"dependencies":{"@x/p":"1.0.0"},"dsh":{"profile":{"bundles":["@x/p"]}}}`
		before := map[string]string{}
		for _, prof := range all {
			body := ""
			switch {
			case prof == hand:
				body = manual
			case rapid.Bool().Draw(t, "exists "+prof):
				body = `{}`
			default:
				continue
			}
			os.MkdirAll(cli.ProfileDir(prof), 0o755)
			os.WriteFile(filepath.Join(cli.ProfileDir(prof), "package.json"), []byte(body), 0o644)
			before[prof] = body
		}
		refs := func() []string { // profiles referencing the package
			var out []string
			for _, prof := range all {
				m, err := cli.ReadProfile(prof)
				if err == nil && (m.HasDependency("@x/p") || m.HasBundle("@x/p")) {
					out = append(out, prof)
				}
			}
			return out
		}
		stored := func() []string {
			ents, _ := os.ReadDir(filepath.Join(h.Dir, "packages"))
			var out []string
			for _, e := range ents {
				out = append(out, e.Name())
			}
			return out
		}
		records := func() map[string]Installed {
			recs, err := h.load()
			if err != nil {
				t.Fatalf("records unreadable: %v", err)
			}
			return recs
		}
		// a dependent package requiring @x/p
		dep := &pkg.Package{Name: "@x/q", Version: "1.0.0", Alcove: &pkg.Alcove{Requires: []string{"@x/p@^1.0.0"}}}
		checkIncomplete := func(when string) {
			recs := records()
			rec, ok := recs["@x/p"]
			if !ok || !rec.Incomplete {
				t.Fatalf("%s: want an incomplete record, got %+v", when, recs)
			}
			if probs := stateProblems(dep, recs, nil); len(probs) != 1 || probs[0].Code != "requires" {
				t.Fatalf("%s: an incomplete package satisfies requires: %v", when, probs)
			}
			owned := append(slices.Clone(rec.Profiles), StoreProfile)
			for _, prof := range refs() {
				if !slices.Contains(owned, prof) {
					t.Fatalf("%s: profile %s still references the package but the record (%v) does not name it", when, prof, rec.Profiles)
				}
			}
		}

		tgz := filepath.Join(dir, "p.tgz")
		manifest := rollbackArchive(outer, tgz)
		d, _ := sig.Digest(tgz)
		plan := &Plan{Path: tgz, Package: manifest, Profiles: targets, SignedBy: -1, SHA256: hex.EncodeToString(d)}
		setStuck(stuckInstall)
		rec, err := h.Install(context.Background(), plan)

		if hand != "" {
			se, ok := err.(*StepError)
			if !ok || se.Step != "check" {
				t.Fatalf("hand-installed copy in %s: want a check error, got %v", hand, err)
			}
			for prof, body := range before {
				if got, _ := os.ReadFile(filepath.Join(cli.ProfileDir(prof), "package.json")); string(got) != body {
					t.Fatalf("profile %s changed by a refused install: %s", prof, got)
				}
			}
			if len(records()) != 0 || len(stored()) != 0 {
				t.Fatalf("refused install left records %v or archives %v", records(), stored())
			}
			return
		}
		failing := failAdd != "" || broken != ""
		if !failing {
			if err != nil {
				t.Fatalf("install failed with no fault injected: %v", err)
			}
			if rec.Incomplete {
				t.Fatalf("successful install recorded as incomplete")
			}
			got := refs()
			slices.Sort(got)
			want := slices.Clone(all)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Fatalf("installed into %v, want %v", got, want)
			}
		} else {
			se, ok := err.(*StepError)
			if !ok {
				t.Fatalf("faulty install (add fails in %q, boot fails in %q): want a step error, got %v (record %+v)", failAdd, broken, err, rec)
			}
			if se.RolledBack {
				if len(records()) != 0 || len(refs()) != 0 || len(stored()) != 0 {
					t.Fatalf("rolled back after %s in %s, but records %v, profiles %v, archives %v remain", se.Step, se.Profile, records(), refs(), stored())
				}
				return
			}
			if !stuckInstall {
				t.Fatalf("rollback after %s in %s failed although removes work: %v (profiles still referencing: %v)", se.Step, se.Profile, err, refs())
			}
			checkIncomplete("after a failed rollback")
		}

		// Uninstall (removes failing or not).
		setStuck(stuckUninstall)
		err = h.Uninstall(context.Background(), "@x/p")
		if stuckUninstall {
			if err == nil {
				t.Fatalf("uninstall succeeded although removes fail")
			}
			checkIncomplete("after a failed uninstall")
			setStuck(false)
			if err := h.Uninstall(context.Background(), "@x/p"); err != nil {
				t.Fatalf("retried uninstall: %v", err)
			}
		} else if err != nil {
			t.Fatalf("uninstall: %v", err)
		}
		if len(records()) != 0 || len(refs()) != 0 || len(stored()) != 0 {
			t.Fatalf("after uninstall: records %v, profiles %v, archives %v", records(), refs(), stored())
		}
	})
}
