package shell

import (
	"fmt"
	"runtime"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
)

// systemKeys are the shortcuts in use that the system, or on Windows another
// app, takes before the window sees them.
type systemKeys struct {
	taken   []chord
	checked time.Time
	busy    bool
}

// checkSystemKeys looks again while the page shows, so a shortcut freed in
// the system's settings loses its warning on coming back.
func (s *Shell) checkSystemKeys() {
	st := &s.keys
	if s.takenKeys == nil || st.system.busy || time.Since(st.system.checked) < 3*time.Second {
		return
	}
	var used []chord
	for _, d := range windowShortcuts {
		for _, k := range st.bindings(d) {
			if !k.isDoubleTap() {
				used = append(used, k)
			}
		}
	}
	st.system.busy = true
	go func() {
		taken := slices.DeleteFunc(s.takenKeys(used), func(k chord) bool { return !slices.Contains(used, k) })
		for _, k := range used {
			if slices.Contains(reservedKeys[runtime.GOOS], k) && !slices.Contains(taken, k) {
				taken = append(taken, k)
			}
		}
		s.post(func() { s.keys.system = systemKeys{taken: taken, checked: time.Now()} })
	}()
}

// reservedKeys are the system's own that it does not list as settings.
var reservedKeys = map[string][]chord{
	"darwin": {
		{ui.Super, ui.KeyTab}, {ui.Super | ui.Shift, ui.KeyTab},
		{ui.Super | ui.Shift, ui.KeyQ}, {ui.Super | ui.Ctrl, ui.KeyQ},
	},
	"windows": {
		{ui.Alt, ui.KeyTab}, {ui.Alt | ui.Shift, ui.KeyTab}, {ui.Ctrl | ui.Alt, ui.KeyTab},
		{ui.Alt, ui.KeySpace}, {ui.Ctrl | ui.Alt, ui.KeyDelete},
	},
}

// systemConflict says that k may never reach the window, "" when it does.
func (st *shortcutState) systemConflict(k chord) string {
	if !slices.Contains(st.system.taken, k) {
		return ""
	}
	if runtime.GOOS == "darwin" {
		return fmt.Sprintf(tx("%s 已被系统快捷键占用，按下时可能没有反应。可以换一个，或在「系统设置 › 键盘 › 键盘快捷键」里改掉系统的"), k.format(true))
	}
	return fmt.Sprintf(tx("%s 已被系统或其他应用占用，按下时可能没有反应，建议换一个"), k.format(true))
}
