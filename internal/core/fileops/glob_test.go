package fileops

import "testing"

func TestGlobSplitAndMatch(t *testing.T) {
	got := SplitGlobs(`*.go, src/{a,b}/*.ts, [a,b].txt, foo\,bar.md`)
	want := []string{"*.go", "src/{a,b}/*.ts", "[a,b].txt", `foo\,bar.md`}
	if len(got) != len(want) {
		t.Fatalf("SplitGlobs = %#v, want %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("SplitGlobs[%d] = %q, want %q", i, got[i], want[i])
		}
	}

	cases := []struct {
		pat  string
		path string
		want bool
	}{
		{"*.go", "internal/app/app.go", true},
		{"*.go", "README.md", false},
		{"src/{a,b}/*.ts", "src/b/index.ts", true},
		{"src/{a,b}/*.ts", "src/c/index.ts", false},
		{"./docs/", "docs/SPEC.md", true},
		{"./docs/", "sub/docs/SPEC.md", false},
		{"vendor", "vendor/pkg/a.go", true},
		{"*.min.js, dist/", "dist/bundle.js", true},
		{"*.min.js, dist/", "src/main.js", false},
		{"dist/", "pkg/dist/a.js", true},
		{"src/*.ts", "pkg/src/a.ts", false}, // a slash starts it at the root
		{"**/src/*.ts", "pkg/src/a.ts", true},
		{"[!a]*.ts", "b.ts", true},
		{"[!a]*.ts", "a.ts", false},
		{"*.{ts}", "a.ts", true},
	}
	for _, tc := range cases {
		if got := MatchGlobs(tc.pat, tc.path); got != tc.want {
			t.Errorf("MatchGlobs(%q, %q) = %v, want %v", tc.pat, tc.path, got, tc.want)
		}
	}
}
