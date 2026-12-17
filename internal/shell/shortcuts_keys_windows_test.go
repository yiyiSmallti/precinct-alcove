package shell

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestWindowsModifierEvents(t *testing.T) {
	held := func(vks ...uintptr) func(uintptr) bool {
		return func(vk uintptr) bool {
			for _, v := range vks {
				if v == vk {
					return true
				}
			}
			return false
		}
	}
	for _, tc := range []struct {
		vk, info uintptr
		held     []uintptr
		want     tapEvent
	}{
		{0x10, 1, []uintptr{0x10}, tapEvent{mod: ui.Shift, down: true, alone: true}},
		{0x10, 1 | 1<<30, []uintptr{0x10}, tapEvent{mod: ui.Shift, down: true, repeat: true, alone: true}},
		{0x11, 1 | 1<<30 | 1<<31, nil, tapEvent{mod: ui.Ctrl, alone: true}},
		{0x12, 1, []uintptr{0x11}, tapEvent{mod: ui.Alt, down: true}}, // AltGr
		{'C', 1, []uintptr{0x11}, tapEvent{}},
	} {
		if got := keyboardTap(tc.vk, tc.info, held(tc.held...)); got != tc.want {
			t.Errorf("key %x: %+v", tc.vk, got)
		}
	}
	if mods, vk, ok := hotKey(chord{ui.Ctrl | ui.Shift, ui.KeyG}); !ok || mods != 0x4006 || vk != 'G' {
		t.Errorf("%x %x %v", mods, vk, ok)
	}
}
