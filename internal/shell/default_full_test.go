package shell

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
)

// TestDefaultFullAccess makes 完全放行 the default for new tasks from
// settings › 权限, as a user does. Ways it can fail, each checked:
//  1. The settings row does not offer 完全放行.
//  2. A click makes it the default with no confirmation.
//  3. 取消 still saves it, or leaves the bar up.
//  4. Confirmed, it is not saved (App.DefaultPermission, what new tasks
//     and plugins' tasks get, stays 工作区内直接做), or saved but the window
//     still treats it as 工作区内直接做 (the old 「never a default」 clamp).
//  5. A new task's draft does not start in 完全放行.
//
// With ALCOVE_UX_SCREENS set, draws the confirmation and the result there.
func TestDefaultFullAccess(t *testing.T) {
	s, tt := newShell(t)
	dir := os.Getenv("ALCOVE_UX_SCREENS")
	shot := func(name string) {
		if dir == "" {
			return
		}
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		os.MkdirAll(dir, 0o755)
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		png.Encode(f, tt.Image())
		f.Close()
	}
	s.mu.Lock()
	s.page, s.prefs.tab = PageSettings, tabOther
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("新任务的默认权限") {
		t.Fatalf("no 新任务的默认权限 row; texts: %v", tt.Texts())
	}

	const ask = "新任务默认「完全放行」？"
	if err := tt.Click(permission.Labels[permission.Full]); err != nil {
		t.Fatalf("1. settings do not offer 完全放行: %v", err)
	}
	tt.Frame()
	if !tt.HasText(ask) || s.App.DefaultPermission() != permission.Workspace {
		t.Fatalf("2. no confirmation before the default changes (default %s)", s.App.DefaultPermission())
	}
	shot("default-full-confirm")

	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText(ask) || s.App.DefaultPermission() != permission.Workspace {
		t.Fatalf("3. 取消 left the bar up or saved it (default %s)", s.App.DefaultPermission())
	}

	tt.Click(permission.Labels[permission.Full])
	tt.Frame()
	if err := tt.Click("确认"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return s.App.DefaultPermission() == permission.Full })
	if tt.HasText(ask) || s.defaultPermission() != permission.Full {
		t.Fatalf("4. confirmed, the window has %s", s.defaultPermission())
	}
	shot("default-full-set")

	s.mu.Lock()
	draft := s.taskPermission(&wsView{}, nil)
	s.mu.Unlock()
	if draft != permission.Full {
		t.Fatalf("5. a new task's draft starts in %s", draft)
	}
}
