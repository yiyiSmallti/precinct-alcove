package shell

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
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
		tt.SetTitleBar(ui.TitleBar{Height: 52, Left: 74})
		v := demo(t, s)
		screenBots(t, s, tt)
		suffix := map[bool]string{false: "light", true: "dark"}[dark]
		shot := func(name string) {
			// The pointer leaves the window: a shot shows no hover or
			// tooltip left over from the last click.
			tt.Move(-10, -10)
			tt.Frame()
			tt.Advance(time.Second)
			tt.Frame()
			screenWords(t, name, tt)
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
		if err := openRunSetting(tt, "权限"); err == nil {
			shot("permission-menu")
			tt.Key(0, ui.KeyEscape)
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
		// 等你处理 with a panel task to start and one with a question.
		s.mu.Lock()
		s.panelTasks = func() []app.PanelTask {
			mk := func(id, title, state, detail string, acts ...sidecar.PanelAction) app.PanelTask {
				return app.PanelTask{Plugin: "@precinct/daily", PanelTask: sidecar.PanelTask{ID: id, Title: title, State: state, Detail: detail, Actions: acts, WorkspaceID: v.ws.ID}}
			}
			return []app.PanelTask{
				mk("t1", "整理 Q3 报表并出 docx", "awaiting_start", "", sidecar.PanelAction{ID: "start", Label: "开工", Style: "primary"}, sidecar.PanelAction{ID: "cancel", Label: "不做了"}),
				mk("t2", "迁移旧版登录接口", "waiting", "要保留旧接口吗？", sidecar.PanelAction{ID: "gate-1:keep", Label: "保留旧接口", Style: "primary"}, sidecar.PanelAction{ID: "gate-1:drop", Label: "直接下线"}),
			}
		}
		s.page = PageWaiting
		s.mu.Unlock()
		shot("waiting-panel")
		s.mu.Lock()
		s.panelTasks = nil
		s.mu.Unlock()
	}
}
