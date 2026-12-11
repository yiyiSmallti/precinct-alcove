package agents

import "testing"

func TestCompareVersions(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"0.177.0", "0.177.0", 0},
		{"0.178.0", "0.177.0", 1},
		{"0.9.0", "0.10.0", -1},
		{"1.2", "1.2.0", 0},
		{"v2.0.1", "2.0.0", 1},
		{"1.0.0-beta.1", "1.0.0", -1},
		{"1.0.0", "1.0.0-beta.1", 1},
	} {
		if got := CompareVersions(c.a, c.b); got != c.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestOutdated(t *testing.T) {
	if !(Status{Version: "0.1.0", Latest: "0.2.0"}).Outdated() {
		t.Error("0.1.0 < 0.2.0 not outdated")
	}
	for _, s := range []Status{{Version: "0.2.0", Latest: "0.2.0"}, {Version: "", Latest: "0.2.0"}, {Version: "0.1.0"}} {
		if s.Outdated() {
			t.Errorf("%+v outdated", s)
		}
	}
}
