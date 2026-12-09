package shell

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// TestUXScreens draws the screens the desktop UX pass changed into
// $ALCOVE_UX_SCREENS (PNG, light and dark), for review: the permission
// picker opened, the 完全放行 confirmation, and settings › 权限.
func TestUXScreens(t *testing.T) {
	dir := os.Getenv("ALCOVE_UX_SCREENS")
	if dir == "" {
		t.Skip("set ALCOVE_UX_SCREENS to a folder")
	}
	os.MkdirAll(dir, 0o755)
	for _, dark := range []bool{false, true} {
		s, tt := newShell(t)
		tt.SetDark(dark)
		tt.SetScale(2)
		tt.SetSize(1280, 800)
		tt.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})
		v := demo(t, s)
		suffix := map[bool]string{false: "light", true: "dark"}[dark]
		shot := func(name string) {
			tt.Frame()
			tt.Advance(time.Second)
			tt.Frame()
			f, err := os.Create(filepath.Join(dir, name+"-"+suffix+".png"))
			if err != nil {
				t.Fatal(err)
			}
			png.Encode(f, tt.Image())
			f.Close()
		}
		s.mu.Lock()
		v.current = "chat-report"
		s.mu.Unlock()
		shot("task")
		if err := tt.Click("权限"); err == nil {
			shot("permission-menu")
			tt.Key(0, ui.KeyEscape)
		}
		s.mu.Lock()
		v.tasks["chat-report"].confirmFull = true
		s.mu.Unlock()
		shot("permission-full-confirm")
		s.mu.Lock()
		v.tasks["chat-report"].confirmFull = false
		s.page, s.prefs.tab = PageSettings, tabOther
		s.mu.Unlock()
		shot("settings-other")
	}
}
