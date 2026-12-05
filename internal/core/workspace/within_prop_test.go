package workspace

import (
	"path/filepath"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// flipCase changes the case of letters chosen by mask.
func flipCase(s string, mask []bool) string {
	b := []byte(s)
	for i := range b {
		if i < len(mask) && mask[i] {
			switch c := b[i]; {
			case c >= 'a' && c <= 'z':
				b[i] = c - 32
			case c >= 'A' && c <= 'Z':
				b[i] = c + 32
			}
		}
	}
	return string(b)
}

// TestProp_WithinCaseInsensitive: on a file system that ignores case (macOS,
// Windows), whether a folder lies inside Alcove's data directory does not
// depend on how either path is capitalised, and agrees with a lower-cased
// path-prefix oracle. Covers 9ce66dd (a workspace spelled /Users/Me/Alcove/x
// escaped the "not inside the data directory" check of /Users/me/Alcove).
// The flag is forced on, so the property runs on Linux too.
func TestProp_WithinCaseInsensitive(t *testing.T) {
	saved := caseInsensitiveFS
	caseInsensitiveFS = true
	defer func() { caseInsensitiveFS = saved }()
	seg := rapid.SampledFrom([]string{"users", "Me", "alcove", "Data", "proj", "x", "..", "Alcove2"})
	rapid.Check(t, func(t *rapid.T) {
		base := "/" + strings.Join(rapid.SliceOfN(seg, 1, 3).Draw(t, "base"), "/")
		p := base
		if rapid.Bool().Draw(t, "unrelated") {
			p = "/" + strings.Join(rapid.SliceOfN(seg, 1, 4).Draw(t, "p"), "/")
		} else {
			for _, s := range rapid.SliceOfN(seg, 0, 2).Draw(t, "below") {
				p += "/" + s
			}
		}
		base, p = filepath.Clean(base), filepath.Clean(p)
		mask := rapid.SliceOfN(rapid.Bool(), 0, 40).Draw(t, "mask")
		mask2 := rapid.SliceOfN(rapid.Bool(), 0, 40).Draw(t, "mask2")
		// filepath.Clean uses the platform's separator; the oracle reads slashes.
		lp, lb := strings.ToLower(filepath.ToSlash(p)), strings.ToLower(filepath.ToSlash(base))
		want := lp == lb || lb == "/" || strings.HasPrefix(lp, lb+"/")
		if got := within(flipCase(p, mask), flipCase(base, mask2)); got != want {
			t.Fatalf("within(%q, %q) = %v, want %v", flipCase(p, mask), flipCase(base, mask2), got, want)
		}
	})
}
