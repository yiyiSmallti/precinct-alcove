package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestTapDetector(t *testing.T) {
	const ms = time.Millisecond
	type step struct {
		ev tapEvent
		at time.Duration
	}
	down := func(m ui.Modifiers, at time.Duration) step {
		return step{tapEvent{mod: m, down: true, alone: true}, at}
	}
	up := func(m ui.Modifiers, at time.Duration) step { return step{tapEvent{mod: m, alone: true}, at} }
	other := func(at time.Duration) step { return step{at: at} }
	start := time.Now()
	for name, tc := range map[string]struct {
		steps []step
		want  ui.Modifiers
	}{
		"twice":             {[]step{down(ui.Shift, 0), up(ui.Shift, 50*ms), down(ui.Shift, 200*ms)}, ui.Shift},
		"too slow":          {[]step{down(ui.Shift, 0), up(ui.Shift, 50*ms), down(ui.Shift, 400*ms)}, 0},
		"copy then paste":   {[]step{down(ui.Super, 0), other(20 * ms), up(ui.Super, 50*ms), down(ui.Super, 100*ms)}, 0},
		"a key between":     {[]step{down(ui.Shift, 0), up(ui.Shift, 50*ms), other(60 * ms), down(ui.Shift, 100*ms)}, 0},
		"two modifiers":     {[]step{down(ui.Shift, 0), up(ui.Shift, 50*ms), down(ui.Ctrl, 100*ms)}, 0},
		"a chord":           {[]step{down(ui.Shift, 0), {tapEvent{mod: ui.Ctrl, down: true}, 10 * ms}, up(ui.Shift, 50*ms), down(ui.Shift, 100*ms)}, 0},
		"held":              {[]step{down(ui.Shift, 0), {tapEvent{mod: ui.Shift, down: true, repeat: true, alone: true}, 50 * ms}, up(ui.Shift, 80*ms), down(ui.Shift, 100*ms)}, 0},
		"a stray release":   {[]step{up(ui.Shift, 0), down(ui.Shift, 50*ms)}, 0},
		"slow, then proper": {[]step{down(ui.Alt, 0), up(ui.Alt, 50*ms), down(ui.Alt, 900*ms), up(ui.Alt, 950*ms), down(ui.Alt, 1000*ms)}, ui.Alt},
	} {
		var d tapDetector
		var got ui.Modifiers
		for _, st := range tc.steps {
			got = d.press(st.ev, start.Add(st.at))
		}
		if got != tc.want {
			t.Errorf("%s: got %v, want %v", name, got, tc.want)
		}
	}
}

func TestDoubleTapShortcut(t *testing.T) {
	for _, mod := range []ui.Modifiers{ui.Shift, ui.Alt, ui.Cmd, ui.Ctrl} {
		k := doubleTap(mod)
		if got, err := parseChord(k.format(false)); err != nil || got != k {
			t.Errorf("%s reads back as %v: %v", k.format(false), got, err)
		}
	}
	for _, bad := range []string{"DoubleTap", "DoubleTap+", "DoubleTap+P", "DoubleTap+Shift+P", "Ctrl+"} {
		if _, err := parseChord(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}

	s, tt := newShell(t)
	var tap func(tapEvent)
	watching := 0
	s.watchTaps = func(fn func(tapEvent)) func() {
		watching++
		tap = fn
		return func() { watching-- }
	}
	twice := func(m ui.Modifiers) {
		for range 2 {
			tap(tapEvent{mod: m, down: true, alone: true})
			tap(tapEvent{mod: m, alone: true})
		}
		tt.Frame()
		tt.Frame()
	}
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v %v", label, err, tt.Texts())
		}
		tt.Frame()
	}
	tt.Frame()
	if watching != 0 {
		t.Fatal("listens with no such shortcut")
	}
	click("快捷键")
	click("录制命令面板")
	tt.Frame()
	if watching != 1 {
		t.Fatal("the recorder does not listen")
	}
	twice(ui.Shift)
	if s.keys.recorder != nil || s.shortcutHint("palette") != doubleTap(ui.Shift).format(true) {
		t.Fatalf("not recorded: %q %v", s.shortcutHint("palette"), tt.Texts())
	}
	if b, err := os.ReadFile(filepath.Join(s.App.Layout.Root, "keybindings.json")); err != nil || !strings.Contains(string(b), "DoubleTap+Shift") {
		t.Fatalf("%s %v", b, err)
	}
	twice(ui.Alt)
	if s.palette.open {
		t.Fatal("another modifier opened the palette")
	}
	twice(ui.Shift)
	if !s.palette.open {
		t.Fatal("double tap missed")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	click("重置命令面板")
	tt.Frame()
	if watching != 0 {
		t.Fatal("still listening after the reset")
	}
}

// The file's entry for every system stays as it was: the page writes this
// system's section, and a reset there still means the default.
func TestShortcutsPerSystem(t *testing.T) {
	s, tt := newShell(t)
	path := filepath.Join(s.App.Layout.Root, "keybindings.json")
	if err := os.WriteFile(path, []byte(`{"palette":["Mod+P"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	s.loadShortcuts()
	d, _ := shortcutByID("palette")
	if s.shortcutHint("palette") != keyHint("P", false) {
		t.Fatal("shared entry not used")
	}
	if err := s.keys.save(d, []chord{{ui.Cmd, ui.KeyU}}); err != nil {
		t.Fatal(err)
	}
	s.loadShortcuts()
	if s.shortcutHint("palette") != keyHint("U", false) {
		t.Fatal("this system's entry not used")
	}
	if err := s.keys.save(d, nil); err != nil {
		t.Fatal(err)
	}
	s.loadShortcuts()
	if s.shortcutHint("palette") != keyHint("K", false) {
		t.Fatalf("reset went to %s", s.shortcutHint("palette"))
	}
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), "Mod+P") {
		t.Fatalf("the shared entry was changed: %s", b)
	}
}

func TestSystemShortcutWarning(t *testing.T) {
	s, tt := newShell(t)
	s.takenKeys = func(used []chord) []chord { return []chord{used[0], {ui.Cmd, ui.KeyF9}} }
	tt.Frame()
	if err := tt.Click("快捷键"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return !s.keys.system.busy && len(s.keys.system.taken) == 1 })
	if err := tt.Click("只看有冲突"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("录制命令面板"); !ok || !tt.HasText("占用") {
		t.Fatalf("no warning: %v", tt.Texts())
	}
	if _, ok := tt.Find("录制新任务"); ok {
		t.Error("warns about a free shortcut")
	}
}
