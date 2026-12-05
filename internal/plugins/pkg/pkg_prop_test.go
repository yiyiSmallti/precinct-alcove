package pkg

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Masterminds/semver/v3"
	"pgregory.net/rapid"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/paths"
)

func versionGen() *rapid.Generator[string] {
	return rapid.Custom(func(t *rapid.T) string {
		v := rapid.SampledFrom([]string{"0.2.1", "0.2.2", "0.3.0", "1.0.0", "1.5.0", "2.0.0"}).Draw(t, "base")
		if pre := rapid.SampledFrom([]string{"", "", "rc.1", "rc.5", "rc.7", "alpha", "beta.2"}).Draw(t, "pre"); pre != "" {
			v += "-" + pre
		}
		return v
	})
}

type comparator struct{ op, v string }

// holds is the comparator by semver precedence (the oracle does its own
// operator logic; only the ordering comes from the library).
func (c comparator) holds(v *semver.Version) bool {
	cv := semver.MustParse(c.v)
	d := v.Compare(cv)
	switch c.op {
	case ">=":
		return d >= 0
	case ">":
		return d > 0
	case "<":
		return d < 0
	case "<=":
		return d <= 0
	}
	return d == 0
}

// TestProp_SatisfiesNpmPrerelease: Satisfies follows npm's rule. A release
// satisfies a range when every comparator of some "||" set holds. A
// prerelease does so only through a set that also names a prerelease of the
// same major.minor.patch; a hyphen range of releases admits none. Covers
// 9eb5006 (">=0.2.1-rc.5 <0.3.0" admitted 0.2.2-rc.1, and any range written
// with a '-' admitted every prerelease).
func TestProp_SatisfiesNpmPrerelease(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		nsets := rapid.IntRange(1, 3).Draw(t, "sets")
		var sets [][]comparator
		var texts []string
		for i := 0; i < nsets; i++ {
			var set []comparator
			var parts []string
			if rapid.IntRange(0, 4).Draw(t, "hyphen") == 0 {
				lo := rapid.SampledFrom([]string{"0.2.1", "1.0.0"}).Draw(t, "lo")
				hi := rapid.SampledFrom([]string{"1.5.0", "2.0.0"}).Draw(t, "hi")
				set = []comparator{{">=", lo}, {"<=", hi}}
				parts = []string{lo + " - " + hi}
			} else {
				n := rapid.IntRange(1, 2).Draw(t, "n")
				for j := 0; j < n; j++ {
					c := comparator{rapid.SampledFrom([]string{">=", ">", "<", "<=", "="}).Draw(t, "op"), versionGen().Draw(t, "cv")}
					set = append(set, c)
					parts = append(parts, c.op+c.v)
				}
			}
			sets = append(sets, set)
			texts = append(texts, strings.Join(parts, " "))
		}
		rng := strings.Join(texts, " || ")
		version := versionGen().Draw(t, "version")
		v := semver.MustParse(version)
		want := false
		for _, set := range sets {
			all, eligible := true, v.Prerelease() == ""
			for _, c := range set {
				all = all && c.holds(v)
				cv := semver.MustParse(c.v)
				if cv.Prerelease() != "" && cv.Major() == v.Major() && cv.Minor() == v.Minor() && cv.Patch() == v.Patch() {
					eligible = true
				}
			}
			if all && eligible {
				want = true
			}
		}
		got, err := Satisfies(version, rng)
		if err != nil {
			t.Fatalf("Satisfies(%q, %q): %v", version, rng, err)
		}
		if got != want {
			t.Fatalf("Satisfies(%q, %q) = %v, want %v", version, rng, got, want)
		}
	})
}

// hostEntries are what Alcove itself keeps directly under plugins/.
func hostEntries() []string {
	l := paths.Layout{Root: "/r"}
	return []string{
		filepath.Base(l.PluginInbox()), filepath.Base(l.TaskGrants()), filepath.Base(l.PluginSettings()),
		"installed.json", "preinstalled.json", "packages", "staging",
	}
}

// TestProp_ValidNameSafeAndUnreserved: a name ValidName accepts becomes
// package directories (plugins/<scope>/<name>/<version>) that are ordinary
// on every platform, Windows included (no CON/NUL/COM1/LPT9 alias, no
// trailing dot or space, no "." or ".."), and its top directory is never
// one of the host's own entries under plugins/ in any capitalisation.
// Covers 430f179 (Win32 aliases and trailing dots were accepted) and
// 0035444 (inbox, settings and task-grants.json were not reserved).
func TestProp_ValidNameSafeAndUnreserved(t *testing.T) {
	part := rapid.SampledFrom([]string{"daily", "Cloister", "con", "NUL", "Aux.json", "com1", "lpt9.txt", "COM0", "x.", "a", "inbox", "Settings", "task-grants.json", "installed.json", "staging", "packages.d", "preinstalled.JSON", "my-plugin", "a b"})
	rapid.Check(t, func(t *rapid.T) {
		name := part.Draw(t, "name")
		if rapid.Bool().Draw(t, "scoped") {
			name = "@" + part.Draw(t, "scope") + "/" + name
		}
		if !ValidName(name) {
			return
		}
		for _, seg := range strings.Split(strings.TrimPrefix(name, "@"), "/") {
			base, _, _ := strings.Cut(strings.ToUpper(seg), ".")
			alias := base == "CON" || base == "PRN" || base == "AUX" || base == "NUL" ||
				len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '1' && base[3] <= '9'
			if alias || seg == "." || seg == ".." || strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " ") {
				t.Fatalf("ValidName(%q) accepted segment %q, unusable on Windows", name, seg)
			}
		}
		top := strings.Split(name, "/")[0]
		for _, e := range hostEntries() {
			if strings.EqualFold(top, e) {
				t.Fatalf("ValidName(%q) accepted a name whose directory is the host's %q", name, e)
			}
		}
	})
}
