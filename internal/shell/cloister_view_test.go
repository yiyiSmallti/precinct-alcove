package shell

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

func TestCloisterMembership(t *testing.T) {
	for _, tc := range []struct {
		server, state string
		joined        bool
	}{
		{"https://org.example.com", "", false},
		{"https://org.example.com", "pending", true},
		{"https://org.example.com", "approved", true},
		{"https://org.example.com", "revoked", false},
		{"javascript:alert(1)", "approved", false},
	} {
		if (cloisterMembership{Server: tc.server, State: tc.state}).joined() != tc.joined {
			t.Errorf("unexpected membership for %+v", tc)
		}
	}
}

func TestCloisterNativeBoard(t *testing.T) {
	s, tt := newShell(t)
	offSettings(s)
	dir := filepath.Join(s.App.Layout.Root, "cloister")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	state := func(value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"server":"https://org.example.com","device_state":"`+value+`"}`), 0600); err != nil {
			t.Fatal(err)
		}
		if err := s.Update(cloisterPluginName, "cloister", []byte("{}")); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	if s.cloisterMember.joined() {
		t.Fatal("unexpected membership before join")
	}
	state("pending")
	if err := tt.Click("连廊"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !slices.Contains(tt.Texts(), "设备待审批") || !slices.Contains(tt.Texts(), "等待组织管理员批准这台设备。获批后会自动显示项目。") {
		t.Fatal(tt.Texts())
	}
	raw, err := os.ReadFile("testdata/project/board.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Register(cloisterPluginName, sidecar.Contribution{ID: cloisterProjectsID, Type: "settings_page", Raw: raw}); err != nil {
		t.Fatal(err)
	}
	state("approved")
	for _, w := range []int{1358, 1280, 960} {
		tt = ui.NewTester(s.View, w, 800)
		tt.Frame()
		texts := tt.Texts()
		for _, label := range []string{"官网改版", "新建 Issue", "刷新"} {
			if !slices.Contains(texts, label) {
				t.Fatalf("missing %s: %v", label, texts)
			}
		}
		if slices.Contains(texts, "在浏览器中打开") {
			t.Fatal("unexpected browser controls")
		}
	}
	var page settingsPage
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatal(err)
	}
	lanes := page.Sections[1].Lanes
	for i := 1; i <= 3; i++ {
		lanes[i].Items = nil
		lanes[i].Count = nil
	}
	raw, err = json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Update(cloisterPluginName, cloisterProjectsID, raw); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	texts := tt.Texts()
	for _, ln := range lanes {
		if !slices.Contains(texts, ln.Title) || slices.Contains(texts, ln.Empty) {
			t.Fatalf("unexpected compact lane %q: %v", ln.Title, texts)
		}
		for _, it := range ln.Items {
			if !slices.Contains(texts, it.Title) {
				t.Errorf("missing card %q", it.Title)
			}
		}
	}
	state("")
	if s.page != PageWaiting || s.cloisterMember.joined() {
		t.Fatal("board stayed open after leave")
	}
}
