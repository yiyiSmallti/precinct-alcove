package shell

import (
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// TestProjectScreens draws each settings_page JSON in testdata/project
// (or $ALCOVE_SCREENS_PROJECT) as the cloister projects page, into
// $ALCOVE_SCREENS (PNG, light and dark, a window high and a tall one).
func TestProjectScreens(t *testing.T) {
	src, dir := os.Getenv("ALCOVE_SCREENS_PROJECT"), os.Getenv("ALCOVE_SCREENS")
	if dir == "" {
		t.Skip("set ALCOVE_SCREENS to a folder")
	}
	if src == "" {
		src = filepath.Join("testdata", "project")
	}
	pages, _ := filepath.Glob(filepath.Join(src, "*.json"))
	os.MkdirAll(dir, 0o755)
	for _, dark := range []bool{false, true} {
		for _, file := range pages {
			for _, height := range []int{820, 1700} {
				data, err := os.ReadFile(file)
				if err != nil || !json.Valid(data) {
					t.Fatal(file, err)
				}
				s, tt := newShell(t)
				tt.SetDark(dark)
				tt.SetScale(2)
				tt.SetSize(1280, height)
				tt.SetTitleBar(ui.TitleBar{Height: 52, Left: 74})
				screenBots(t, s, tt)
				s.Register("@precinct/cloister", sidecar.Contribution{ID: "cloister-projects", Type: "settings_page", Raw: json.RawMessage(data)})
				s.mu.Lock()
				s.plugins = []host.Installed{{Name: "@precinct/cloister", Version: "0.1.0", Title: "组织", Sidecar: "bin/cloister", Capabilities: []string{"settings_page"}}}
				s.sidecars = map[string]sidecar.Status{"@precinct/cloister": {State: sidecar.Running}}
				s.page = pageView + "@precinct/cloister#cloister-projects"
				// The sidebar keeps the user's own projects while an
				// organization's page is in front: the screen shows both.
				s.workspaces = append(s.workspaces,
					workspace.Workspace{ID: "w1", Name: "季度报表", Dir: os.TempDir(), Profile: "ws-w1", Owner: "@precinct/cloister"},
					workspace.Workspace{ID: "w2", Name: "precinct-alcove", Dir: os.TempDir(), Profile: "ws-w2"},
				)
				s.view("w1")
				s.view("w2")
				s.mu.Unlock()
				tt.Frame()
				tt.Advance(time.Second)
				tt.Frame()
				suffix := "light"
				if dark {
					suffix = "dark"
				}
				name := strings.TrimSuffix(filepath.Base(file), ".json")
				if height > 820 {
					name += "-tall"
				}
				screenWords(t, "project-"+name, tt)
				f, err := os.Create(filepath.Join(dir, "project-"+name+"-"+suffix+".png"))
				if err != nil {
					t.Fatal(err)
				}
				png.Encode(f, tt.Image())
				f.Close()
				// A page whose changes wait behind the header's ⋯ shows them
				// once, so the shot says what is in there.
				if height == 820 && strings.Contains(string(data), `"place": "menu"`) {
					s.mu.Lock()
					s.flowMenu = true
					s.mu.Unlock()
					tt.Frame()
					tt.Advance(time.Second)
					tt.Frame()
					f, err := os.Create(filepath.Join(dir, "project-"+name+"-more-"+suffix+".png"))
					if err != nil {
						t.Fatal(err)
					}
					png.Encode(f, tt.Image())
					f.Close()
					s.mu.Lock()
					s.flowMenu = false
					s.mu.Unlock()
				}
			}
		}
	}
}
