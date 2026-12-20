package shell

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/connectors"
)

// Reading files and taking along what was said before are off until the
// user turns them on for a connection, and then they are kept.
func TestConnectorSettingsFilesAndContext(t *testing.T) {
	s, _ := newShell(t)
	st, _ := s.App.Settings()
	st.NetworkProxy.Mode, st.NetworkProxy.URL = "manual", "http://127.0.0.1:1"
	if err := s.App.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	s.App.ChatLinks.Start(t.Context())
	defer s.App.ChatLinks.Close()
	cfg, err := s.App.ChatLinks.Save(connectors.Config{Platform: connectors.Slack, Bot: "index", Owner: "U1", Enabled: true}, connectors.Keys{Token: "xoxb-test-chat-link-credential", Aux: "xapp-test-chat-link-credential"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ReadFiles || cfg.Context != 0 {
		t.Fatalf("on by default: %+v", cfg)
	}
	tt := ui.NewTester(s.View, 1200, 2600)
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v\n%s", label, err, tt.Texts())
		}
		tt.Frame()
	}
	click("通用")
	click("外部聊天")
	click("编辑 Slack 连接")
	if !tt.HasText("需要权限 channels:history，私有频道还要 groups:history。") {
		t.Fatal(tt.Texts())
	}
	click("读消息里的图片和文件")
	click("不带")
	click("前 10 条") // the menu is drawn in the window
	click("保存连接")
	p := &s.prefs.chatLinks
	until(t, tt, s, func() bool { return p.form == nil || !p.form.busy })
	saved, err := s.App.ChatLinks.Load(cfg.ID)
	if err != nil || !saved.ReadFiles || saved.Context != 10 {
		t.Fatalf("%+v %v", saved, err)
	}
}
