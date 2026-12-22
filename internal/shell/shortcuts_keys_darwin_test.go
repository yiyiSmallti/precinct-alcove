package shell

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestMacModifierEvents(t *testing.T) {
	const shift, cmd, device = 1 << 17, 1 << 20, 0x108
	for _, tc := range []struct {
		code  uint16
		flags uint
		want  tapEvent
	}{
		{56, shift | device, tapEvent{mod: ui.Shift, down: true, alone: true}},
		{60, device, tapEvent{mod: ui.Shift, alone: true}},
		{55, cmd | shift, tapEvent{mod: ui.Super, down: true}},
		{57, 1 << 16, tapEvent{}},
	} {
		if got := modifierTap(tc.code, tc.flags); got != tc.want {
			t.Errorf("key %d flags %x: %+v", tc.code, tc.flags, got)
		}
	}
}

func TestMacSystemShortcuts(t *testing.T) {
	const cmd, shift, ctrl, fn = 1 << 8, 1 << 9, 1 << 12, 1 << 17
	for _, tc := range []struct {
		code, flags uint
		want        chord
		ok          bool
	}{
		{0x15, cmd | shift, chord{ui.Super | ui.Shift, ui.Key4}, true},
		{0x31, cmd, chord{ui.Super, ui.KeySpace}, true},
		{0x7E, ctrl | fn, chord{ui.Ctrl, ui.KeyUp}, true},
		{0x67, fn, chord{0, ui.KeyF11}, true},
		{0x03, ctrl | fn, chord{}, false}, // 🌐⌃F, not ⌃F
		{0xFFFF, 0, chord{}, false},
	} {
		if got, ok := symbolicChord(tc.code, tc.flags); ok != tc.ok || got != tc.want {
			t.Errorf("key %x flags %x: %+v %v", tc.code, tc.flags, got, ok)
		}
	}
}
