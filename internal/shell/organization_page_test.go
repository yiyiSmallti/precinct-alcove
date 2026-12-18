package shell

import (
	"os"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// The organization page's buttons act on folders and devices by name: each
// stands by what it acts on, with its own words, and one that cannot act does
// not.
func TestOrganizationPage(t *testing.T) {
	page := func(name string) (*Shell, *ui.Tester) {
		s, _ := newShell(t)
		offSettings(s)
		raw, err := os.ReadFile("testdata/organization/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Register(cloisterPluginName, sidecar.Contribution{ID: "cloister", Type: "settings_page", Raw: raw}); err != nil {
			t.Fatal(err)
		}
		s.mu.Lock()
		s.plugins = []host.Installed{{Name: cloisterPluginName, Title: "连廊", Sidecar: "bin/cloister", Capabilities: []string{"settings_page"}}}
		s.page = pageView + cloisterPluginName + "#cloister"
		s.mu.Unlock()
		tt := ui.NewTester(s.View, 1280, 1900)
		tt.Frame()
		tt.Frame()
		return s, tt
	}
	confirm := func(s *Shell) string {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.forms[cloisterPluginName+"#cloister"].confirm
	}

	s, tt := page("approved")
	// Each folder's button is on its folder's line.
	for _, folder := range []struct{ name, id string }{{"发票整理", "mark_apply:a"}, {"读书笔记", "mark_apply:b"}, {"旅行计划", "mark_apply:c"}} {
		r, ok := tt.Find(folder.name)
		if !ok {
			t.Fatalf("no %s: %v", folder.name, tt.Texts())
		}
		tt.ClickAt(r.X+formLabelW+16+260+8+30, r.Y+r.H/2)
		tt.Frame()
		if got := confirm(s); got != folder.id {
			t.Errorf("%s: the button beside it asks for %q", folder.name, got)
		}
	}
	// What the second press does is said before it.
	if !tt.HasText("按上面选的用途转换「旅行计划」。转换后不能改回个人；退出组织或被移出时，会删除这个文件夹本身（/Users/lin/旅行计划）") {
		t.Error("no words on what the change does", tt.Texts())
	}
	if err := tt.Click("取消"); err != nil || confirm(s) != "" {
		t.Error("取消 does not take the question back", err)
	}
	tt.Frame()
	if !tt.HasText("你所有设备都会退出组织，并删除各设备上的组织文件夹；没同步的修改会丢失。本机将删除：「季度报表」（/Users/lin/notes）。") {
		t.Error("退出组织 does not say what it deletes")
	}

	// Waiting for approval, 退出组织 is a word with its meaning, not a bin.
	s, tt = page("pending")
	if !tt.HasText("清除本机的申请记录（组织管理员那边仍会看到这条申请）") {
		t.Error(tt.Texts())
	}
	if err := tt.Click("退出组织"); err != nil || confirm(s) != "leave" {
		t.Fatal(err, confirm(s))
	}
}

// A plugin's button that says it is disabled sends nothing.
func TestSchemaButtonDisabled(t *testing.T) {
	s, _ := newShell(t)
	offSettings(s)
	fake := withPlugin(s, "settings_page")
	raw := []byte(`{"id":"p","type":"settings_page","submit":false,"sections":[{"title":"设备","fields":[
		{"id":"off","type":"button","label":"加入旧电脑","help":"离线","disabled":true},
		{"id":"on","type":"button","label":"加入新电脑","help":"在线"}]}]}`)
	const name = "@precinct/daily"
	if err := s.Register(name, sidecar.Contribution{ID: "p", Type: "settings_page", Raw: raw}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.page = pageView + name + "#p"
	s.mu.Unlock()
	tt := ui.NewTester(s.View, 1280, 800)
	tt.Frame()
	tt.Frame()
	for _, label := range []string{"加入旧电脑", "加入新电脑"} {
		if r, ok := tt.Find(label); !ok {
			t.Fatalf("no %s: %v", label, tt.Texts())
		} else {
			tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
		}
		tt.Frame()
	}
	until(t, tt, s, func() bool { _, actions := fake.got(); return len(actions) > 0 })
	if _, actions := fake.got(); len(actions) != 1 || actions[0] != name+"|p|on|{\"values\":{}}" {
		t.Fatal(actions)
	}
}
