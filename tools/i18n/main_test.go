package main

import "testing"

func TestCheckCatalog(t *testing.T) {
	source := catalog{"项目": "%s · %d%%"}
	for _, s := range []string{"", "%s", "%d · %s%%", "%s · %d", "%v · %d%%"} {
		if err := check(source, nil, catalog{"项目": s}, true); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
	if err := check(source, nil, catalog{"项目": "%s · %d%%"}, true); err != nil {
		t.Fatal(err)
	}
	if check(source, nil, catalog{}, true) == nil || check(source, nil, catalog{}, false) != nil || check(source, nil, catalog{"多余": "Extra"}, false) == nil {
		t.Fatal("wrong coverage check")
	}
	said := catalog{"连接断开": "连接断开", "端口 %s": "端口 %s"}
	if err := check(source, said, catalog{"连接断开": "Disconnected", "端口 %s": "Port %s"}, false); err != nil {
		t.Fatal("text translated when shown:", err)
	}
	if check(source, said, catalog{"端口 %s": "Port"}, false) == nil {
		t.Fatal("a lost placeholder was accepted")
	}
}
