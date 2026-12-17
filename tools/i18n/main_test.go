package main

import "testing"

func TestCheckCatalog(t *testing.T) {
	source := catalog{"项目": "%s · %d%%"}
	for _, s := range []string{"", "%s", "%d · %s%%", "%s · %d", "%v · %d%%"} {
		if err := check(source, catalog{"项目": s}, true); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
	if err := check(source, catalog{"项目": "%s · %d%%"}, true); err != nil {
		t.Fatal(err)
	}
	if check(source, catalog{}, true) == nil || check(source, catalog{}, false) != nil || check(source, catalog{"多余": "Extra"}, false) == nil {
		t.Fatal("wrong coverage check")
	}
}
