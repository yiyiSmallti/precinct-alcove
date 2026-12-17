package shell

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/connectors"
)

func TestConnectorSettings(t *testing.T) {
	s, _ := newShell(t)
	tt := ui.NewTester(s.View, 1200, 2300)
	tt.Frame()
	for _, label := range []string{"通用", "外部聊天", "Slack", "Discord", "飞书", "Webhook", "Telegram"} {
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		tt.Frame()
	}
	f := &s.prefs.chatLink
	if !f.block || f.cfg.Platform != connectors.Telegram || f.allow != "" || !tt.HasText("保存并启用") {
		t.Fatal(tt.Texts())
	}
	s.mu.Lock()
	f.cfg.Owner = "42"
	f.keys.Token = "test-chat-link-credential"
	f.allow = "53， 67"
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("保存并启用"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return !f.busy && f.cfg.Enabled })
	if f.keys.Token != "" || len(f.cfg.Allow) != 2 || f.cfg.AllowSensitive {
		t.Fatal("settings not saved or token retained")
	}
	if err := tt.Click("停用"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return !f.busy && !f.cfg.Enabled })
}
