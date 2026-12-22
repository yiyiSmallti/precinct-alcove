package shell

import (
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
)

// A shortcut may be a modifier pressed twice on its own. Window input only
// reports which modifiers are held, which makes ⌘C ⌘V look like ⌘ ⌘, so the
// presses come from the system's own key events (shortcuts_keys_*.go), read
// only while a command uses such a shortcut or one is being recorded.

// tapWindow is how long after the first release the second press counts.
const tapWindow = 300 * time.Millisecond

// tapEvent is a key going down or up, or a mouse button going down.
type tapEvent struct {
	mod    ui.Modifiers // the modifier it is about, 0 for anything else
	down   bool
	repeat bool
	alone  bool // no other modifier is held
}

type tapDetector struct {
	mod   ui.Modifiers // the modifier tapped, 0 when none is
	armed time.Time    // when its first press ended, zero while still down
}

// press takes one event and returns the modifier it completes a double tap of.
func (d *tapDetector) press(ev tapEvent, now time.Time) ui.Modifiers {
	last := *d
	*d = tapDetector{}
	switch {
	case ev.mod == 0 || !ev.alone || ev.repeat:
	case !ev.down:
		if last.mod == ev.mod && last.armed.IsZero() {
			*d = tapDetector{mod: ev.mod, armed: now}
		}
	case last.mod == ev.mod && !last.armed.IsZero() && now.Sub(last.armed) <= tapWindow:
		return ev.mod
	default:
		d.mod = ev.mod
	}
	return 0
}

// doubleTap is the chord of mod pressed twice on its own.
func doubleTap(mod ui.Modifiers) chord { return chord{mod, ui.KeyUnknown} }

func (k chord) isDoubleTap() bool { return k.key == ui.KeyUnknown && k.mods != 0 }

type shortcutTaps struct {
	hit  ui.Modifiers // double tapped since the last frame
	stop func()       // ends the watch, nil while there is none
}

// UseSystemKeyboard has the window listen for double taps and check its
// shortcuts against the system's. Call it once the main window is set.
func (s *Shell) UseSystemKeyboard() {
	s.watchTaps, s.takenKeys = watchModifierTaps, systemTakenKeys
}

// syncTaps starts or ends the watch as the shortcuts need it. UI thread only.
func (s *Shell) syncTaps() {
	need := s.keys.recorder != nil
	for _, keys := range s.keys.overrides {
		need = need || slices.ContainsFunc(keys, chord.isDoubleTap)
	}
	switch {
	case need && s.taps.stop == nil && s.watchTaps != nil:
		var d tapDetector
		s.taps.stop = s.watchTaps(func(ev tapEvent) {
			mod := d.press(ev, time.Now())
			if mod == 0 || s.MainWindow != nil && !s.MainWindow.IsFocused() {
				return
			}
			s.post(func() { s.tapped(mod) })
		})
	case !need && s.taps.stop != nil:
		s.taps.stop()
		s.taps = shortcutTaps{}
	}
}

func (s *Shell) tapped(mod ui.Modifiers) {
	if r := s.keys.recorder; r != nil {
		r.key, r.pressed = doubleTap(mod), true
		return
	}
	// A password box keeps the window's other shortcuts away as well.
	if s.vault == nil || s.vault.owner != nil {
		s.taps.hit = mod
	}
}
