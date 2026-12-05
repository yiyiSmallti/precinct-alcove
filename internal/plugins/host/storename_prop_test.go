package host

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// TestProp_StoreNameDistinct: two different archives are never stored under
// the same file name in plugins/packages, whatever their package names and
// versions ("@foo/bar" and "foo__bar", "a-1.0.0"@"0.0.1" and "a"@"1.0.0-0.0.1"
// read the same), and the name is one path element. The archive is identified
// by its content; packages are distinct archives. Covers a7bc009 (the name was
// only "scope__name-version.tgz", so such packages overwrote each other).
func TestProp_StoreNameDistinct(t *testing.T) {
	seg := rapid.SampledFrom([]string{"foo", "bar", "foo__bar", "a", "a-1.0.0"})
	pkgName := rapid.Custom(func(t *rapid.T) string {
		n := seg.Draw(t, "name")
		if rapid.Bool().Draw(t, "scoped") {
			n = "@" + seg.Draw(t, "scope") + "/" + n
		}
		return n
	})
	version := rapid.SampledFrom([]string{"1.0.0", "0.0.1", "1.0.0-0.0.1"})
	rapid.Check(t, func(t *rapid.T) {
		type archive struct{ name, version, sha string }
		var as []archive
		seen := map[string]bool{}
		for i, n := 0, rapid.IntRange(2, 6).Draw(t, "n"); i < n; i++ {
			a := archive{name: pkgName.Draw(t, "pkg"), version: version.Draw(t, "version")}
			// package.json carries name and version, so distinct packages
			// are distinct archives with distinct digests.
			key := a.name + "\x00" + a.version
			if seen[key] {
				continue
			}
			seen[key] = true
			sum := sha256.Sum256([]byte(key + rapid.SampledFrom([]string{"", "\x00extra"}).Draw(t, "body")))
			a.sha = hex.EncodeToString(sum[:])
			as = append(as, a)
		}
		names := map[string]archive{}
		for _, a := range as {
			got := storeName(a.name, a.version, a.sha)
			if strings.ContainsAny(got, `/\`) || got != storeName(a.name, a.version, a.sha) {
				t.Fatalf("storeName(%q, %q) = %q: not one stable path element", a.name, a.version, got)
			}
			if prev, ok := names[got]; ok {
				t.Fatalf("%s@%s and %s@%s are both stored as %q", prev.name, prev.version, a.name, a.version, got)
			}
			names[got] = a
		}
	})
}
