package stoneface

import "testing"

func TestParse(t *testing.T) {
	for in, want := range map[string]Face{
		"stone:crystal/jade": {"crystal", "jade"},
		"builtin:sky":        {"pebble", "aqua"},
		"mason":              {"block", "granite"},
	} {
		if got, ok := Parse(in); !ok || got != want {
			t.Errorf("Parse(%q) = %v, %v; want %v", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "stone:crystal", "stone:crystal/plaid", "stone:cube/jade", "builtin:nope"} {
		if _, ok := Parse(in); ok {
			t.Errorf("Parse(%q) took it", in)
		}
	}
}

func TestForIDIsStableAndValid(t *testing.T) {
	for _, id := range []string{"news", "daily", "x", "org:code"} {
		f := ForID(id)
		if !f.Valid() || f != ForID(id) {
			t.Errorf("ForID(%q) = %v", id, f)
		}
	}
	if ForID("code") != (Face{"block", "granite"}) || ForID("maker") != (Face{"crystal", "amethyst"}) {
		t.Error("Mason and Loom lost their faces")
	}
}

func TestDrawEveryFace(t *testing.T) {
	for _, s := range Shapes {
		for _, c := range Colours {
			img := Draw(Face{s.ID, c.ID}, 64)
			// The middle is the stone, not the ground.
			if img.RGBAAt(32, 40) == img.RGBAAt(1, 1) {
				t.Errorf("%s/%s: nothing drawn in the middle", s.ID, c.ID)
			}
		}
	}
}
